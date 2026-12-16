package discussionstui_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/rivo/tview"

	discussion "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identity "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
	"github.com/dylantranee/manga-hub/internal/tui/discussionstui"
)

const uiWait = 5 * time.Second

var testLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { gin.SetMode(gin.TestMode) }

type placeholderScreen struct {
	name string
	root *tview.Box
}

func (s placeholderScreen) Name() string          { return s.name }
func (s placeholderScreen) Root() tview.Primitive { return s.root }
func (s placeholderScreen) OnShow()               {}

type countingDispatcher struct {
	tui.Dispatcher
	calls atomic.Int64
}

func (d *countingDispatcher) Dispatch(f func()) {
	d.Dispatcher.Dispatch(f)
	d.calls.Add(1)
}

type terminal struct {
	app     *tview.Application
	sim     *capturedScreen
	shell   *tui.Shell
	session *tui.Session
	screen  *discussionstui.Screen
	updates *countingDispatcher
}

// Capture the physical frame after the UI draws, without scheduling an
// additional redraw for every polling assertion.
type capturedScreen struct {
	tcell.SimulationScreen
	frame atomic.Value
}

func (s *capturedScreen) Show() {
	s.SimulationScreen.Show()
	cells, _, _ := s.GetContents()
	var text strings.Builder
	for _, cell := range cells {
		for _, r := range cell.Runes {
			text.WriteRune(r)
		}
	}
	s.frame.Store(text.String())
}

func makeTerminal(t *testing.T, httpURL, wsURL string) *terminal {
	t.Helper()
	return makeTerminalSize(t, httpURL, wsURL, 120, 34)
}

func makeTerminalSize(t *testing.T, httpURL, wsURL string, width, height int) *terminal {
	t.Helper()
	sim := &capturedScreen{SimulationScreen: tcell.NewSimulationScreen("UTF-8")}
	sim.frame.Store("")
	app := tview.NewApplication().SetScreen(sim)
	sim.SetSize(width, height)
	guard := &tui.Guard{}
	session := tui.NewSession()
	session.Guard = guard
	dispatch := &countingDispatcher{Dispatcher: tui.NewGuardedDispatcher(app, guard)}
	focus := func(p tview.Primitive) { app.SetFocus(p) }
	var shell *tui.Shell
	logout := func() {
		session.Logout()
		_ = shell.Show(tui.ScreenLogin)
	}
	shell = tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF2, Screen: tui.ScreenBrowser, Label: "Browser"},
		{Key: tcell.KeyF4, Screen: tui.ScreenDiscussion, Label: "Discussion"},
		{Key: tcell.KeyF10, Action: logout, Label: "Logout"},
	}, focus)
	shell.Allowed = session.LoggedIn
	screen := discussionstui.New(discussionstui.Deps{
		API: api.New(httpURL, session, uiWait), WSURL: wsURL,
		Session: session, Guard: guard, Dispatch: dispatch,
		Log: testLog, Focus: focus, Expired: logout,
	})
	check(t, shell.Register(screen))
	for name, title := range map[string]string{tui.ScreenBrowser: "Manga Browser", tui.ScreenLogin: "Login screen"} {
		check(t, shell.Register(placeholderScreen{name: name, root: tview.NewBox().SetBorder(true).SetTitle(title)}))
	}
	app.SetRoot(shell.Root(), true).SetInputCapture(shell.HandleKey)
	check(t, shell.Show(tui.ScreenLogin))
	done := make(chan error, 1)
	guard.Go(func() { done <- app.Run() })
	t.Cleanup(func() {
		session.Logout()
		screen.Close()
		app.QueueEvent(tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone))
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(uiWait):
			t.Error("TUI event loop did not stop")
		}
	})
	ui := &terminal{app: app, sim: sim, shell: shell, session: session, screen: screen, updates: dispatch}
	ui.see(t, "Login screen")
	return ui
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for event")
		var zero T
		return zero
	}
}

func (ui *terminal) key(key tcell.Key) {
	ui.app.QueueEvent(tcell.NewEventKey(key, 0, tcell.ModNone))
}

func (ui *terminal) typeText(text string) {
	for _, ch := range text {
		ui.app.QueueEvent(tcell.NewEventKey(tcell.KeyRune, ch, tcell.ModNone))
	}
}

func (ui *terminal) do(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	ui.updates.Dispatcher.Dispatch(func() {
		f()
		close(done)
	})
	waitValue(t, done)
}

// connected waits until F4 is connected and has drawn that state: the status
// line is empty while the connection is healthy.
func (ui *terminal) connected(t *testing.T) {
	t.Helper()
	until(t, "WebSocket connected", func() bool {
		return ui.screen.WSState().Connection == discussionclient.Connected
	})
	ui.do(t, func() {})
	if strings.Contains(ui.visible(), "WS:") {
		t.Fatalf("status line shown while connected: %s", ui.visible())
	}
}

func (ui *terminal) visible() string {
	return ui.sim.frame.Load().(string)
}

// green reports whether the first on-screen occurrence of text in the room
// list (the left third of the screen) is drawn in green, as text or, on the
// selected row, as background.
func (ui *terminal) green(t *testing.T, text string) bool {
	t.Helper()
	var found, green bool
	ui.do(t, func() {
		cells, width, _ := ui.sim.GetContents()
		want := []rune(text)
		for y := 0; y*width < len(cells) && !found; y++ {
			row := cells[y*width : (y+1)*width]
			for x := 0; x+len(want) <= width/3 && !found; x++ {
				match := true
				for i, r := range want {
					if len(row[x+i].Runes) == 0 || row[x+i].Runes[0] != r {
						match = false
						break
					}
				}
				if match {
					// A selected row is drawn reversed: green turns into the background.
					fg, bg, _ := row[x].Style.Decompose()
					found, green = true, fg == tcell.ColorGreen || bg == tcell.ColorGreen
				}
			}
		}
	})
	if !found {
		t.Fatalf("%q not on screen: %s", text, ui.visible())
	}
	return green
}

func until(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(uiWait)
	defer deadline.Stop()
	checkAgain := time.NewTicker(10 * time.Millisecond)
	defer checkAgain.Stop()
	for !ready() {
		select {
		case <-checkAgain.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func (ui *terminal) see(t *testing.T, text string) string {
	t.Helper()
	var found string
	until(t, fmt.Sprintf("screen text %q", text), func() bool {
		found = ui.visible()
		return strings.Contains(found, text)
	})
	return found
}

func (ui *terminal) login(t *testing.T, tokens *identityinfra.TokenService, username string) {
	t.Helper()
	jwt := issue(t, tokens, username)
	ui.do(t, func() {
		ui.session.Login(jwt, tui.User{ID: username, Username: username})
		_ = ui.shell.Show(tui.ScreenBrowser)
	})
	ui.see(t, "Manga Browser")
}

func issue(t *testing.T, tokens *identityinfra.TokenService, user string) string {
	t.Helper()
	jwt, err := tokens.Issue(identity.Claims{UserID: user, Username: user})
	check(t, err)
	return jwt
}

func fixture(t *testing.T, catalog gin.HandlerFunc) (string, string, *identityinfra.TokenService) {
	t.Helper()
	tokens := identityinfra.NewTokenService([]byte("discussion-terminal-tests"), time.Hour)
	ws := discussion.NewServer(testLog, nil)
	app := gin.New()
	require := identitytransport.RequireUser(tokens)
	ws.RegisterRoutes(app, require)
	app.GET("/api/manga", require, catalog)
	server := httptest.NewServer(app)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), uiWait)
		defer cancel()
		if err := ws.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		server.Close()
	})
	return server.URL, "ws" + strings.TrimPrefix(server.URL, "http") + "/ws", tokens
}

func peer(t *testing.T, url, jwt string) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: uiWait}
	conn, res, err := dialer.DialContext(t.Context(), url, http.Header{"Authorization": []string{"Bearer " + jwt}})
	if res != nil {
		res.Body.Close()
	}
	check(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

func transmit(t *testing.T, conn *websocket.Conn, kind, room, text string) {
	t.Helper()
	check(t, conn.SetWriteDeadline(time.Now().Add(uiWait)))
	check(t, conn.WriteJSON(map[string]string{"type": kind, "room": room, "text": text}))
}

// read returns the next event other than members, which every join and
// leave sends to the whole room.
func read(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	for {
		if msg := readRaw(t, conn); msg["type"] != "members" {
			return msg
		}
	}
}

func readRaw(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	check(t, conn.SetReadDeadline(time.Now().Add(uiWait)))
	var msg map[string]any
	check(t, conn.ReadJSON(&msg))
	return msg
}

// enter joins room as a raw peer and reads through the joined event, any
// history and the members event that ends the join replay.
func enter(t *testing.T, conn *websocket.Conn, room string) {
	t.Helper()
	transmit(t, conn, "join", room, "")
	for readRaw(t, conn)["type"] != "members" {
	}
}

func TestF4CatalogSearchAndGeneralDuringFailure(t *testing.T) {
	queries := make(chan string, 4)
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		q := c.Query("q")
		queries <- q
		if q == "" {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{
			{ID: "one-piece", Title: "One Piece"},
			{ID: "general", Title: "Reserved collision"},
			{ID: "outside ", Title: "Invalid ID"},
		}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	if q := waitValue(t, queries); q != "" {
		t.Fatalf("initial search: %q", q)
	}
	ui.see(t, "Catalog unavailable")
	ui.connected(t)
	ui.key(tcell.KeyEnter)
	ui.see(t, "# General")
	ui.key(tcell.KeyTab)
	ui.typeText("piece")
	ui.key(tcell.KeyEnter)
	if q := waitValue(t, queries); q != "piece" {
		t.Fatalf("search query = %q", q)
	}
	page := ui.see(t, "One Piece")
	if strings.Contains(page, "Reserved collision") || strings.Contains(page, "Invalid ID") || ui.screen.WSState().Room != "general" {
		t.Fatal("catalog collision, invalid ID or search changed the current room")
	}
	// Results move focus from the search box to the room list, with the bar
	// on the first match, so Enter joins it without moving off General first.
	ui.key(tcell.KeyEnter)
	ui.see(t, "# One Piece")
	if ui.screen.WSState().Room != "one-piece" {
		t.Fatal("selected room was not the catalog ID")
	}
}

func TestF4ChatWhileTypingNavigationAndDraftIsolation(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{{ID: "one-piece", Title: "One Piece"}}})
	})
	bob := peer(t, wsURL, issue(t, tokens, "bob"))
	enter(t, bob, "general")
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.key(tcell.KeyEnter)
	ui.see(t, "# General")
	read(t, bob)
	ui.typeText("partial draft")
	ui.see(t, "partial draft")
	transmit(t, bob, "chat", "general", "Incoming [red] Café Việt")
	read(t, bob)
	got := ui.see(t, "bob: Incoming [red] Café Việt")
	if !strings.Contains(got, "partial draft") {
		t.Fatal("incoming chat erased draft")
	}
	ui.key(tcell.KeyF2)
	ui.see(t, "Manga Browser")
	transmit(t, bob, "chat", "general", "while hidden")
	read(t, bob)
	ui.key(tcell.KeyF4)
	got = ui.see(t, "bob: while hidden")
	if !strings.Contains(got, "partial draft") || !strings.Contains(got, "bob: Incoming") {
		t.Fatal("navigation discarded draft or events")
	}
	ui.key(tcell.KeyEnter)
	if msg := read(t, bob); msg["text"] != "partial draft" {
		t.Fatalf("focus or draft was lost: %+v", msg)
	}
	got = ui.see(t, "alice: partial draft")
	if count := strings.Count(got, "alice: partial draft"); count != 1 {
		t.Fatalf("chat copies = %d", count)
	}
	ui.typeText("   ")
	ui.key(tcell.KeyEnter)
	ui.see(t, "Type a message first.")
	ui.typeText("kept after rejection")
	ui.key(tcell.KeyEnter)
	if msg := read(t, bob); msg["text"] != "   kept after rejection" {
		t.Fatalf("rejected send discarded the draft: %+v", msg)
	}
	ui.typeText("old room draft")
	ui.see(t, "old room draft")
	ui.key(tcell.KeyCtrlL)
	ui.see(t, "Choose a room and press Enter")
	if got = ui.visible(); strings.Contains(got, "old room draft") || strings.Contains(got, "alice: partial draft") {
		t.Fatal("leave retained a draft or room history")
	}
	// Leaving moves focus back to the room list.
	ui.key(tcell.KeyEnter)
	// Rejoining replays the room's history from the server.
	got = ui.see(t, "bob is here")
	if !strings.Contains(got, "bob: while hidden") {
		t.Fatalf("rejoining did not replay earlier chat: %s", got)
	}
	ui.key(tcell.KeyF10)
	ui.see(t, "Login screen")
	if state := ui.screen.WSState(); state.Connection != discussionclient.Inactive || state.Room != "" {
		t.Fatalf("state after logout: %+v", state)
	}
}

func TestF4RedrawCoalescingTimestampAndStaleLogin(t *testing.T) {
	creds := identityinfra.NewTokenService([]byte("discussion-ui-burst"), time.Hour)
	upgraded := make(chan *websocket.Conn, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			_ = json.NewEncoder(w).Encode(map[string][]api.Manga{"manga": {}})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			upgraded <- conn
		}
	}))
	t.Cleanup(server.Close)
	ui := makeTerminal(t, server.URL, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws")
	ui.login(t, creds, "alice")
	p := waitValue(t, upgraded)
	t.Cleanup(func() { p.Close() })
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.key(tcell.KeyEnter)
	read(t, p)
	write := func(event any) {
		check(t, p.SetWriteDeadline(time.Now().Add(uiWait)))
		check(t, p.WriteJSON(event))
	}
	write(map[string]any{"type": "joined", "room": "general", "user": "alice"})
	ui.see(t, "# General")

	freeze, unfreeze := make(chan struct{}), make(chan struct{})
	ui.updates.Dispatcher.Dispatch(func() {
		close(freeze)
		<-unfreeze
	})
	waitValue(t, freeze)
	t.Cleanup(func() {
		select {
		case <-unfreeze:
		default:
			close(unfreeze)
		}
	})
	calls := ui.updates.calls.Load()
	now := time.Now()
	stamp := time.Date(now.Year(), now.Month(), now.Day(), 20, 15, 0, 0, time.Local).Unix()
	for i := range 20 {
		write(map[string]any{
			"type": "chat", "room": "general", "user": "b[red]ob", "ts": stamp,
			"text": fmt.Sprintf("burst %02d\ncontrolled\x1b", i),
		})
	}
	until(t, "pending redraw", func() bool { return ui.updates.calls.Load() > calls })
	if n := ui.updates.calls.Load() - calls; n != 1 {
		t.Fatalf("pending redraws = %d, want 1", n)
	}
	close(unfreeze)
	ui.see(t, "[20:15] b[red]ob: burst 19 controlled")
	// Messages from an earlier day also show their date.
	write(map[string]any{
		"type": "chat", "room": "general", "user": "bob", "text": "from the past",
		"ts": time.Date(2025, 3, 4, 9, 5, 0, 0, time.Local).Unix(),
	})
	ui.see(t, "[Mar 4 09:05] bob: from the past")
	ui.key(tcell.KeyPgUp)
	ui.key(tcell.KeyEnd)

	oldPending := make(chan struct{})
	releaseOld := make(chan struct{})
	ui.updates.Dispatcher.Dispatch(func() {
		close(oldPending)
		<-releaseOld
	})
	waitValue(t, oldPending)
	t.Cleanup(func() {
		select {
		case <-releaseOld:
		default:
			close(releaseOld)
		}
	})
	calls = ui.updates.calls.Load()
	write(map[string]any{"type": "chat", "room": "general", "user": "bob", "ts": stamp, "text": "old-login-marker"})
	until(t, "queued callback for old login", func() bool { return ui.updates.calls.Load() > calls })
	ui.session.Logout()
	ui.session.Login(issue(t, creds, "charlie"), tui.User{ID: "charlie", Username: "charlie"})
	newSocket := waitValue(t, upgraded)
	t.Cleanup(func() { newSocket.Close() })
	close(releaseOld)
	ui.see(t, "Choose a room and press Enter")
	if screen := ui.visible(); strings.Contains(screen, "old-login-marker") || strings.Contains(screen, "burst 19") {
		t.Fatal("new login repopulated old discussion data")
	}
}

func TestF4LogoutCancelsCatalogSearch(t *testing.T) {
	entered := make(chan struct{})
	canceled := make(chan struct{})
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		close(entered)
		<-c.Request.Context().Done()
		close(canceled)
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	waitValue(t, entered)
	ui.key(tcell.KeyF10)
	ui.see(t, "Login screen")
	waitValue(t, canceled)
	if st := ui.screen.WSState(); st.Connection != discussionclient.Inactive || st.Room != "" {
		t.Fatalf("discussion still active after logout: %+v", st)
	}
}

func TestF4ReconnectClearsDraftAndRequiresJoin(t *testing.T) {
	tokens := identityinfra.NewTokenService([]byte("discussion-ui-reconnect"), time.Hour)
	upgraded := make(chan *websocket.Conn, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			_ = json.NewEncoder(w).Encode(map[string][]api.Manga{"manga": {}})
			return
		}
		if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
			upgraded <- conn
		}
	}))
	t.Cleanup(server.Close)
	ui := makeTerminal(t, server.URL, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws")
	ui.login(t, tokens, "alice")
	first := waitValue(t, upgraded)
	t.Cleanup(func() { first.Close() })
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.key(tcell.KeyEnter)
	if msg := read(t, first); msg["type"] != "join" {
		t.Fatalf("initial command = %+v", msg)
	}
	check(t, first.WriteJSON(map[string]any{"type": "joined", "room": "general", "user": "alice"}))
	ui.see(t, "# General")
	ui.typeText("old socket draft")
	ui.see(t, "old socket draft")
	check(t, first.Close())
	second := waitValue(t, upgraded)
	t.Cleanup(func() { second.Close() })
	ui.connected(t)
	got := ui.see(t, "Choose a room and press Enter")
	if strings.Contains(got, "old socket draft") || strings.Contains(got, "alice joined") {
		t.Fatal("replacement socket kept the old draft or membership events")
	}
	ui.key(tcell.KeyEnter)
	if msg := read(t, second); msg["type"] != "join" || msg["room"] != "general" {
		t.Fatalf("new socket did not start with explicit join: %+v", msg)
	}
}

func TestF4HandshakeRejectionEndsLogin(t *testing.T) {
	httpURL, wsURL, _ := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.do(t, func() {
		ui.session.Login("not-a-valid-jwt", tui.User{ID: "alice", Username: "alice"})
		_ = ui.shell.Show(tui.ScreenBrowser)
	})
	deadline := time.Now().Add(uiWait)
	for ui.session.LoggedIn() {
		if time.Now().After(deadline) {
			t.Fatal("WebSocket 401 left the session logged in")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ui.see(t, "Login screen")
}

func TestF4JoinShowsEarlierChatAndWhoIsHere(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.key(tcell.KeyEnter)
	ui.see(t, "No one else is here")
	ui.key(tcell.KeyCtrlL)
	ui.see(t, "Choose a room and press Enter")

	bob := peer(t, wsURL, issue(t, tokens, "bob"))
	enter(t, bob, "general")
	transmit(t, bob, "chat", "general", "said before alice")
	read(t, bob)
	ui.key(tcell.KeyEnter)
	got := ui.see(t, "bob is here")
	if !strings.Contains(got, "bob: said before alice") {
		t.Fatalf("earlier chat missing after join: %s", got)
	}
}

func TestF4KeyboardFlowPresenceLinesAndJoinedRoom(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{{ID: "one-piece", Title: "One Piece"}}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.see(t, "One Piece")
	if strings.Contains(ui.visible(), "Message:") {
		t.Fatal("message box shown before joining a room")
	}
	// Tab from the chat skips the hidden message box and wraps to Search.
	ui.key(tcell.KeyTab) // rooms -> chat
	ui.key(tcell.KeyTab) // chat -> (message hidden) -> search
	ui.typeText("q")
	ui.see(t, "Search: q")
	ui.key(tcell.KeyBackspace2)
	ui.key(tcell.KeyTab) // search -> rooms
	ui.see(t, "Search: ")
	if search, community := ui.rowOf(t, "Search:"), ui.rowOf(t, "COMMUNITY"); community != search+2 {
		t.Fatalf("Search at row %d, COMMUNITY at row %d, want one blank row between", search, community)
	}
	if got := ui.see(t, "Enter Join/Send   Tab Next box   ↑/↓ Move/Scroll   Ctrl+L Leave"); strings.Contains(got, "PgUp") {
		t.Fatal("help still lists PgUp/PgDn")
	}

	// Arrows stay inside a box and wrap: Up on General selects the last
	// room, Down from there returns to General.
	ui.key(tcell.KeyUp)
	ui.typeText("zz")
	if strings.Contains(ui.visible(), "Search: zz") {
		t.Fatal("Up on the first room moved to the search box")
	}
	until(t, "selection wrapped to One Piece", func() bool {
		return ui.background(t, "One Piece") != ui.background(t, "MANGA")
	})
	ui.key(tcell.KeyDown)
	until(t, "selection wrapped back to General", func() bool {
		return ui.background(t, "General") != ui.background(t, "MANGA")
	})
	// Shift+Tab reaches Search; Enter there hands focus back to the
	// results with the first match selected, so Enter joins it.
	ui.key(tcell.KeyBacktab)
	ui.typeText("piece")
	ui.see(t, "Search: piece")
	ui.key(tcell.KeyEnter)
	until(t, "search finished", func() bool {
		ui.do(t, func() {})
		return !strings.Contains(ui.visible(), "Searching the catalog")
	})
	ui.key(tcell.KeyEnter)
	ui.see(t, "# One Piece")
	if !ui.green(t, "One Piece") || ui.green(t, "General") {
		t.Fatal("joined room is not the one shown in green")
	}

	// The confirmed join showed the message box and put focus in it.
	ui.typeText("typed after join")
	ui.see(t, "Message: typed after join")
	ui.key(tcell.KeyEnter)
	ui.see(t, "alice: typed after join")

	// Tab from the message box wraps to the search box; Down there stays
	// put, Tab reaches the list and Up on One Piece moves to General.
	ui.key(tcell.KeyTab)
	ui.typeText("x")
	ui.see(t, "Search: piecex")
	ui.key(tcell.KeyDown)
	ui.typeText("y")
	ui.see(t, "Search: piecexy")
	ui.key(tcell.KeyTab)
	ui.key(tcell.KeyUp)
	ui.key(tcell.KeyEnter)
	got := ui.see(t, "# General")
	if !ui.green(t, "General") || ui.green(t, "One Piece") {
		t.Fatal("old room still green after switching")
	}
	// Own joins are not listed; the chat says who else is here instead.
	if strings.Contains(got, "alice joined") {
		t.Fatal("own join listed in the chat")
	}

	ui.see(t, "No one else is here")
	bob := peer(t, wsURL, issue(t, tokens, "bob"))
	enter(t, bob, "general")
	ui.see(t, "bob joined the room")
	transmit(t, bob, "leave", "general", "")
	read(t, bob)
	got = ui.see(t, "bob left the room")
	// The presence line is written once, on joining, not again on leaves.
	if left := strings.Index(got, "bob left the room"); strings.Contains(got[left:], "No one else is here") {
		t.Fatalf("presence repeated after a leave: %s", got)
	}

	// Leaving moves focus to the list, so Enter rejoins at once.
	ui.key(tcell.KeyCtrlL)
	ui.see(t, "Choose a room and press Enter")
	if ui.green(t, "General") {
		t.Fatal("General still green after leaving")
	}
	ui.key(tcell.KeyEnter)
	ui.see(t, "# General")
	until(t, "General green after rejoin", func() bool { return ui.green(t, "General") })
}

// rowOf returns the screen row where text first appears, or -1.
func (ui *terminal) rowOf(t *testing.T, text string) int {
	t.Helper()
	row := -1
	ui.do(t, func() {
		cells, width, _ := ui.sim.GetContents()
		for y := 0; (y+1)*width <= len(cells) && row < 0; y++ {
			var line strings.Builder
			for _, cell := range cells[y*width : (y+1)*width] {
				if len(cell.Runes) > 0 {
					line.WriteRune(cell.Runes[0])
				}
			}
			if strings.Contains(line.String(), text) {
				row = y
			}
		}
	})
	return row
}

func TestF4ConnectionProblemShowsOnceAboveMessage(t *testing.T) {
	httpURL, _, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{}})
	})
	// Nothing listens on port 1, so this terminal keeps retrying.
	down := makeTerminal(t, httpURL, "ws://127.0.0.1:1/ws")
	down.login(t, tokens, "bob")
	down.key(tcell.KeyF4)
	got := down.see(t, "Can't reach the server. Retrying.")
	if n := strings.Count(got, "reach the server"); n != 1 {
		t.Fatalf("connection problem shown %d times: %s", n, got)
	}
	if strings.Contains(got, "WS: ") {
		t.Fatalf("status still uses the WS label: %s", got)
	}
	// Not in a room, so the message box is hidden and the status is the
	// chat panel's last line, just above its bottom border and the help line.
	if strings.Contains(got, "Message:") {
		t.Fatal("message box shown before joining a room")
	}
	if status, help := down.rowOf(t, "Can't reach the server"), down.rowOf(t, "Enter Join/Send"); status < 0 || status != help-2 {
		t.Fatalf("status at row %d, help at row %d, want the status as the chat panel's last line", status, help)
	}
}

// foreground returns the text color where text first appears on screen.
func (ui *terminal) foreground(t *testing.T, text string) tcell.Color {
	t.Helper()
	color, found := tcell.ColorDefault, false
	ui.do(t, func() {
		cells, width, _ := ui.sim.GetContents()
		want := []rune(text)
		for y := 0; (y+1)*width <= len(cells) && !found; y++ {
			row := cells[y*width : (y+1)*width]
			for x := 0; x+len(want) <= width && !found; x++ {
				match := true
				for i, r := range want {
					if len(row[x+i].Runes) == 0 || row[x+i].Runes[0] != r {
						match = false
						break
					}
				}
				if match {
					color, _, _ = row[x].Style.Decompose()
					found = true
				}
			}
		}
	})
	if !found {
		t.Fatalf("%q not on screen: %s", text, ui.visible())
	}
	return color
}

func TestF4ConnectionStatusIsRed(t *testing.T) {
	httpURL, _, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{}})
	})
	retrying := makeTerminal(t, httpURL, "ws://127.0.0.1:1/ws")
	retrying.login(t, tokens, "alice")
	retrying.key(tcell.KeyF4)
	retrying.see(t, "Can't reach the server. Retrying.")
	if c := retrying.foreground(t, "Can't reach the server"); c != tcell.ColorRed {
		t.Fatalf("retrying status color = %v, want red", c)
	}

	// An address that is not ws:// or wss:// is never retried.
	stopped := makeTerminal(t, httpURL, "http://127.0.0.1:1/ws")
	stopped.login(t, tokens, "bob")
	stopped.key(tcell.KeyF4)
	got := stopped.see(t, "Invalid WebSocket address.")
	if strings.Contains(got, "Retrying") {
		t.Fatalf("stopped status says it retries: %s", got)
	}
	if c := stopped.foreground(t, "Invalid WebSocket address"); c != tcell.ColorRed {
		t.Fatalf("stopped status color = %v, want red", c)
	}
}

// background returns the background color where text first appears in the
// room list (the left third of the screen).
func (ui *terminal) background(t *testing.T, text string) tcell.Color {
	t.Helper()
	color, found := tcell.ColorDefault, false
	ui.do(t, func() {
		cells, width, _ := ui.sim.GetContents()
		want := []rune(text)
		for y := 0; (y+1)*width <= len(cells) && !found; y++ {
			row := cells[y*width : (y+1)*width]
			for x := 0; x+len(want) <= width/3 && !found; x++ {
				match := true
				for i, r := range want {
					if len(row[x+i].Runes) == 0 || row[x+i].Runes[0] != r {
						match = false
						break
					}
				}
				if match {
					_, color, _ = row[x].Style.Decompose()
					found = true
				}
			}
		}
	})
	if !found {
		t.Fatalf("%q not on screen: %s", text, ui.visible())
	}
	return color
}

func TestF4SelectionBarOnlyWhileListHasCursor(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{{ID: "one-piece", Title: "One Piece"}}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.see(t, "One Piece")
	plain := ui.background(t, "One Piece")
	if ui.background(t, "General") == plain {
		t.Fatal("selected General has no bar while the list has the cursor")
	}
	ui.key(tcell.KeyBacktab) // into the search box
	ui.typeText("x")
	ui.see(t, "Search: x")
	if ui.background(t, "General") != plain {
		t.Fatalf("selection bar shown while the cursor is in the search box: general=%v plain=%v", ui.background(t, "General"), plain)
	}
	ui.key(tcell.KeyTab) // back to the list
	until(t, "bar back on General", func() bool { return ui.background(t, "General") != plain })
}

func TestF4SelectionBarSpansTheRoomList(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{{ID: "one-piece", Title: "One Piece"}}})
	})
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.connected(t)
	ui.see(t, "One Piece")
	bar := ui.background(t, "General")
	if bar == ui.background(t, "One Piece") {
		t.Fatal("selected General has no bar while the list has the cursor")
	}
	// The cell just inside the list's right border is the end of the line.
	var after tcell.Color
	ui.do(t, func() {
		cells, width, _ := ui.sim.GetContents()
		want := []rune("General")
		for y := 0; (y+1)*width <= len(cells); y++ {
			row := cells[y*width : (y+1)*width]
			for x := 0; x+len(want) <= width/3; x++ {
				match := true
				for i, r := range want {
					if len(row[x+i].Runes) == 0 || row[x+i].Runes[0] != r {
						match = false
						break
					}
				}
				if !match {
					continue
				}
				for end := x + len(want); end < width; end++ {
					if len(row[end].Runes) > 0 && row[end].Runes[0] == '║' {
						_, after, _ = row[end-1].Style.Decompose()
						return
					}
				}
			}
		}
	})
	if after != bar {
		t.Fatalf("selection bar stops at the room name: after=%v bar=%v", after, bar)
	}
}
