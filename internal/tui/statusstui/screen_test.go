package statusstui_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gorilla/websocket"
	"github.com/rivo/tview"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
	"github.com/dylantranee/manga-hub/internal/tui/discussionstui"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
	"github.com/dylantranee/manga-hub/internal/tui/notificationstui"
	"github.com/dylantranee/manga-hub/internal/tui/statusstui"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

const deadline = 5 * time.Second

// Literal snapshots exercise the public reader inputs separately from the
// socket-driven lifecycle tests below.
type snapshots struct {
	mu    sync.Mutex
	udp   notificationclient.State
	ws    discussionclient.State
	reads atomic.Int64
}

func (s *snapshots) udpState() notificationclient.State {
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.udp
}

func (s *snapshots) wsState() discussionclient.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ws
}

func (s *snapshots) update(udp notificationclient.State, ws discussionclient.State) {
	s.mu.Lock()
	s.udp, s.ws = udp, ws
	s.mu.Unlock()
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(deadline):
		t.Fatal("timed out waiting for asynchronous work")
	}
	var zero T
	return zero
}

func login(session *tui.Session) tui.LoginEvent {
	return session.Login("presentation-token", tui.User{ID: "alice", Username: "alice"})
}

func draw(screen tcell.SimulationScreen, root tview.Primitive, width, height int) string {
	screen.SetSize(width, height)
	screen.Clear()
	root.SetRect(0, 0, width, height)
	root.Draw(screen)
	screen.Show()
	return contents(screen)
}

func contents(screen tcell.SimulationScreen) string {
	cells, width, _ := screen.GetContents()
	var text strings.Builder
	for i, cell := range cells {
		for _, r := range cell.Runes {
			text.WriteRune(r)
		}
		if width > 0 && (i+1)%width == 0 {
			text.WriteByte('\n')
		}
	}
	return text.String()
}

func has(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
}

// columns finds each header's first cell in frame, so the helpers follow the
// layout whatever the Server column's width.
func columns(t *testing.T, frame string) (lines [][]rune, starts map[string]int) {
	t.Helper()
	for _, line := range strings.Split(frame, "\n") {
		lines = append(lines, []rune(line))
	}
	for _, line := range lines {
		text := string(line)
		if !strings.Contains(text, "Protocol") || !strings.Contains(text, "Server") {
			continue
		}
		starts = map[string]int{}
		for _, h := range []string{"Protocol", "Feature", "Server", "Status"} {
			index := strings.Index(text, h)
			if index < 0 {
				t.Fatalf("missing header %q in\n%s", h, frame)
			}
			starts[h] = len([]rune(text[:index]))
		}
		return lines, starts
	}
	t.Fatalf("missing header row in\n%s", frame)
	return nil, nil
}

// cell returns the trimmed text of the protocol's row in the column that
// starts at header and ends where next starts ("" for the frame edge).
func cell(t *testing.T, frame, protocol, header, next string) string {
	t.Helper()
	lines, starts := columns(t, frame)
	for _, line := range lines {
		if len(line) > starts["Feature"] && strings.TrimSpace(string(line[starts["Protocol"]:starts["Feature"]])) == protocol {
			end := len(line)
			if next != "" {
				end = starts[next]
			}
			return strings.Trim(string(line[starts[header]:end]), " ║│")
		}
	}
	t.Fatalf("missing protocol row %q in\n%s", protocol, frame)
	return ""
}

func hasStatus(t *testing.T, frame, protocol, want string) {
	t.Helper()
	if got := cell(t, frame, protocol, "Status", ""); got != want {
		t.Fatalf("%s status=%q, want %q in\n%s", protocol, got, want, frame)
	}
}

func TestF6ServerColumnShowsEachAddress(t *testing.T) {
	session := tui.NewSession()
	login(session)
	feed := &snapshots{}
	screen := statusstui.New(statusstui.Deps{
		Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()),
		UDPState: feed.udpState, WSState: feed.wsState,
		TCPAddr: "localhost:9090", UDPAddr: "localhost:9091", WSURL: "ws://localhost:8080/ws",
	})
	defer screen.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	check(t, sim.Init())
	defer sim.Fini()
	screen.OnShow()
	frame := draw(sim, screen.Root(), 120, 18)
	for protocol, want := range map[string]string{"TCP": "localhost:9090", "UDP": "localhost:9091", "WebSocket": "localhost:8080/ws"} {
		if got := cell(t, frame, protocol, "Server", "Status"); got != want {
			t.Fatalf("%s server=%q, want %q in\n%s", protocol, got, want, frame)
		}
	}
	// Three cells separate the columns, as in the Library table.
	lines, starts := columns(t, frame)
	for _, line := range lines {
		if strings.Contains(string(line), "Protocol") {
			for _, h := range []string{"Feature", "Server", "Status"} {
				if gap := string(line[starts[h]-3 : starts[h]]); gap != "   " {
					t.Fatalf("less than three cells before %s in %q", h, string(line))
				}
			}
		}
	}
}

func TestF6StatePresentation(t *testing.T) {
	session := tui.NewSession()
	ev := login(session)
	feed := &snapshots{}
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()), UDPState: feed.udpState, WSState: feed.wsState})
	defer screen.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	check(t, sim.Init())
	defer sim.Fini()
	show := func() string { screen.OnShow(); return draw(sim, screen.Root(), 120, 18) }

	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Disconnected, SessionID: "s_hidden", Err: "dial: dial tcp [::1]:9090: connect: connection refused"})
	feed.update(notificationclient.State{Status: notificationclient.Unconfirmed, Err: "No UDP acknowledgement. Press S or U to try again."},
		discussionclient.State{Connection: discussionclient.Connected, Membership: discussionclient.Joined, Room: "general"})
	frame := show()
	has(t, frame, "Connection Status", "Protocol", "Feature", "Server", "Status",
		"Progress sync", "Notifications", "Discussion")
	for _, gone := range []string{"Details", "s_hidden", "dial", "acknowledgement", "General", "—", " - ", "does not guarantee", "Status updates automatically", "may not have arrived"} {
		if strings.Contains(frame, gone) {
			t.Fatalf("%q shown in\n%s", gone, frame)
		}
	}

	for status, label := range map[syncclient.Status]string{
		syncclient.Connecting: "Connecting", syncclient.Connected: "Connected",
		syncclient.AuthFailed: "Authentication failed", syncclient.Disconnected: "Disconnected",
	} {
		session.SetSyncState(ev.Gen, syncclient.State{Status: status, Err: "read: EOF"})
		hasStatus(t, show(), "TCP", label)
	}
	for status, label := range map[notificationclient.Status]string{
		notificationclient.Inactive: "Inactive", notificationclient.Unsubscribed: "Unsubscribed",
		notificationclient.Subscribing: "Subscribing", notificationclient.Subscribed: "Subscribed",
		notificationclient.Unsubscribing: "Unsubscribing", notificationclient.Unconfirmed: "Unconfirmed",
		notificationclient.Unavailable: "Unavailable",
	} {
		feed.update(notificationclient.State{Status: status, Err: "UDP unavailable. Press S to try again."}, discussionclient.State{Connection: discussionclient.Inactive})
		hasStatus(t, show(), "UDP", label)
	}
	for connection, label := range map[discussionclient.Connection]string{
		discussionclient.Inactive: "Inactive", discussionclient.Connecting: "Connecting",
		discussionclient.Connected: "Connected", discussionclient.Disconnected: "Disconnected",
		discussionclient.AuthFailed: "Authentication failed",
	} {
		feed.update(notificationclient.State{}, discussionclient.State{Connection: connection, Err: "Can't reach the server.", Retry: true})
		hasStatus(t, show(), "WebSocket", label)
	}
}

func TestF6ColorsOnlyTheStatusColumn(t *testing.T) {
	session := tui.NewSession()
	ev := login(session)
	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Disconnected})
	feed := &snapshots{
		udp: notificationclient.State{Status: notificationclient.Subscribed},
		ws:  discussionclient.State{Connection: discussionclient.Connected, Membership: discussionclient.Joined, Room: "general"},
	}
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()), UDPState: feed.udpState, WSState: feed.wsState, TCPAddr: "localhost:9090"})
	defer screen.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	check(t, sim.Init())
	defer sim.Fini()
	screen.OnShow()
	draw(sim, screen.Root(), 120, 18)
	for _, tc := range []struct {
		text  string
		color tcell.Color
	}{
		{"Protocol", tcell.ColorYellow}, {"Server", tcell.ColorYellow},
		{"Disconnected", tcell.ColorRed}, {"Subscribed", tcell.ColorGreen}, {"Connected", tcell.ColorGreen},
		{"localhost:9090", tview.Styles.PrimaryTextColor},
		{"Progress sync", tview.Styles.PrimaryTextColor}, {"WebSocket", tview.Styles.PrimaryTextColor},
	} {
		if got := cellColor(t, sim, tc.text); got != tc.color {
			t.Fatalf("%s color=%v, want %v", tc.text, got, tc.color)
		}
	}
}

// cellColor returns the foreground color of the first cell of the first
// occurrence of text on the simulated screen.
func cellColor(t *testing.T, sim tcell.SimulationScreen, text string) tcell.Color {
	t.Helper()
	cells, width, height := sim.GetContents()
	for y := 0; y < height; y++ {
		var line []rune
		for _, cell := range cells[y*width : (y+1)*width] {
			r := ' '
			if len(cell.Runes) > 0 {
				r = cell.Runes[0]
			}
			line = append(line, r)
		}
		if index := strings.Index(string(line), text); index >= 0 {
			x := len([]rune(string(line)[:index]))
			foreground, _, _ := cells[y*width+x].Style.Decompose()
			return foreground
		}
	}
	t.Fatalf("missing %q", text)
	return tcell.ColorDefault
}

func TestF6LayoutAndSafeText(t *testing.T) {
	session := tui.NewSession()
	ev := login(session)
	feed := &snapshots{}
	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected})
	screen := statusstui.New(statusstui.Deps{
		Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()), UDPState: feed.udpState, WSState: feed.wsState,
		TCPAddr: "[red]漫画-host\x1b\nname:9090",
	})
	defer screen.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	check(t, sim.Init())
	defer sim.Fini()
	screen.OnShow()
	if rows, columns := screen.Root().(*tview.Flex).GetItem(0).(*tview.Table).GetSelectable(); rows || columns {
		t.Fatal("status table is selectable")
	}
	for _, size := range [][2]int{{120, 34}, {100, 18}, {80, 24}, {60, 18}, {32, 10}, {10, 4}} {
		text := draw(sim, screen.Root(), size[0], size[1])
		if size[0] >= 80 {
			has(t, text, "Connection Status", "Protocol", "Feature", "Server", "Status", "Connected")
		}
		if strings.ContainsRune(text, '\x1b') {
			t.Fatal("terminal escape retained")
		}
	}
	has(t, draw(sim, screen.Root(), 120, 24), "[red]漫画-host name:9090")
}

func udp(status notificationclient.Status) notificationclient.State {
	return notificationclient.State{Status: status}
}

type captured struct {
	tcell.SimulationScreen
	frame  atomic.Value
	frames chan struct{}
}

func (s *captured) Show() {
	s.SimulationScreen.Show()
	s.frame.Store(contents(s.SimulationScreen))
	select {
	case s.frames <- struct{}{}:
	default:
	}
}

// observed forwards to the real Dispatcher, with an optional queue gate for
// testing callbacks that remain pending across navigation or shutdown.
type observed struct {
	tui.Dispatcher
	calls          atomic.Int64
	hold           atomic.Bool
	queue          chan func()
	beforeDispatch func()
}

func (d *observed) Dispatch(f func()) {
	if d.beforeDispatch != nil {
		d.beforeDispatch()
	}
	d.calls.Add(1)
	if d.hold.Load() {
		d.queue <- f
		return
	}
	d.Dispatcher.Dispatch(f)
}

type placeholder struct {
	name string
	root tview.Primitive
}

func (p placeholder) Name() string          { return p.name }
func (p placeholder) Root() tview.Primitive { return p.root }
func (p placeholder) OnShow()               {}

type terminal struct {
	app      *tview.Application
	sim      *captured
	shell    *tui.Shell
	session  *tui.Session
	screen   *statusstui.Screen
	dispatch *observed
	done     chan error
	stopped  bool
}

func newTerminal(t *testing.T, feed *snapshots) *terminal {
	t.Helper()
	sim := &captured{SimulationScreen: tcell.NewSimulationScreen("UTF-8"), frames: make(chan struct{}, 1)}
	sim.frame.Store("")
	sim.SetSize(120, 24)
	app := tview.NewApplication().SetScreen(sim)
	session := tui.NewSession()
	d := &observed{Dispatcher: tui.NewGuardedDispatcher(app, nil), queue: make(chan func(), 16)}
	shell := tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF6, Label: "Status", Screen: tui.ScreenStatus},
		{Key: tcell.KeyF2, Label: "Browser", Screen: tui.ScreenBrowser},
		{Key: tcell.KeyF10, Label: "Logout", Action: func() { session.Logout() }},
	}, func(p tview.Primitive) { app.SetFocus(p) })
	shell.Allowed = session.LoggedIn
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: d, UDPState: feed.udpState, WSState: feed.wsState})
	check(t, shell.Register(screen))
	check(t, shell.Register(placeholder{tui.ScreenBrowser, tview.NewBox().SetTitle("Other screen").SetBorder(true)}))
	check(t, shell.Register(placeholder{tui.ScreenLogin, tview.NewBox().SetTitle("Login").SetBorder(true)}))
	check(t, shell.Show(tui.ScreenLogin))
	app.SetRoot(shell.Root(), true).SetInputCapture(shell.HandleKey)
	ui := &terminal{app: app, sim: sim, shell: shell, session: session, screen: screen, dispatch: d, done: make(chan error, 1)}
	go func() { ui.done <- app.Run() }()
	t.Cleanup(func() { screen.Close(); ui.stop(t) })
	ui.see(t, "Login")
	return ui
}

func (ui *terminal) stop(t *testing.T) {
	if ui.stopped {
		return
	}
	ui.app.Stop()
	check(t, await(t, ui.done))
	ui.stopped = true
}

func (ui *terminal) do(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	ui.dispatch.Dispatcher.Dispatch(func() { f(); close(done) })
	await(t, done)
}

func (ui *terminal) see(t *testing.T, want string) string {
	t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		text := ui.sim.frame.Load().(string)
		if strings.Contains(text, want) {
			return text
		}
		select {
		case <-ui.sim.frames:
		case <-timer.C:
			t.Fatalf("never saw %q in\n%s", want, text)
		}
	}
}

// seeStatus waits until a drawn frame shows want as the protocol's status.
func (ui *terminal) seeStatus(t *testing.T, protocol, want string) {
	t.Helper()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		text := ui.sim.frame.Load().(string)
		if strings.Contains(text, "Server") && strings.Contains(text, protocol) {
			if got, ok := statusIn(text, protocol); ok && got == want {
				return
			}
		}
		select {
		case <-ui.sim.frames:
		case <-timer.C:
			t.Fatalf("never saw %s %q in\n%s", protocol, want, text)
		}
	}
}

// statusIn is cell without failing the test, for polling.
func statusIn(frame, protocol string) (string, bool) {
	var header []rune
	for _, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, "Protocol") && strings.Contains(line, "Server") {
			header = []rune(line)
		}
	}
	h := string(header)
	if h == "" || !strings.Contains(h, "Feature") || !strings.Contains(h, "Status") {
		return "", false
	}
	feature := len([]rune(h[:strings.Index(h, "Feature")]))
	status := len([]rune(h[:strings.Index(h, "Status")]))
	for _, line := range strings.Split(frame, "\n") {
		cells := []rune(line)
		if len(cells) > status && strings.TrimSpace(string(cells[1:feature])) == protocol {
			return strings.Trim(string(cells[status:]), " ║│"), true
		}
	}
	return "", false
}

func (ui *terminal) enter(t *testing.T) {
	ui.do(t, func() { _ = ui.shell.Show(tui.ScreenStatus) })
	ui.see(t, "Connection Status")
}

func TestF6NavigationAndImmediateRefresh(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ui.do(t, func() {
		ui.shell.HandleKey(tcell.NewEventKey(tcell.KeyF6, 0, tcell.ModNone))
		if ui.shell.Current() != tui.ScreenLogin {
			t.Error("F6 allowed before login")
		}
	})
	login(ui.session)
	feed.update(udp(notificationclient.Subscribed), discussionclient.State{})
	ui.do(t, func() {
		ui.shell.HandleKey(tcell.NewEventKey(tcell.KeyF6, 0, tcell.ModNone))
		if ui.app.GetFocus() != ui.screen.Root() {
			t.Error("F6 root did not retain focus")
		}
	})
	ui.see(t, "Subscribed")
	for range 8 {
		ui.do(t, func() { _ = ui.shell.Show(tui.ScreenBrowser) })
		ui.enter(t)
	}
	// Repeated navigation must leave one 500 ms worker, not one per visit.
	// Wait for two samples, then bound the count by the time actually spent,
	// so a slow scheduler cannot fail the check.
	reads, start := feed.reads.Load(), time.Now()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for feed.reads.Load()-reads < 2 {
		select {
		case <-poll.C:
		case <-timer.C:
			t.Fatal("F6 stopped sampling after repeated navigation")
		}
	}
	if delta, limit := feed.reads.Load()-reads, int64(time.Since(start)/(500*time.Millisecond))+1; delta > limit {
		t.Fatalf("refresh reads after repeated navigation=%d, want at most %d", delta, limit)
	}
	ui.do(t, func() { _ = ui.shell.Show(tui.ScreenBrowser) })
	ui.see(t, "Other screen")
	reads = feed.reads.Load()
	// Allow an already-running read to finish. There is no subsequent sampling.
	<-time.NewTimer(1100 * time.Millisecond).C
	if feed.reads.Load()-reads > 1 {
		t.Fatal("sampling continued while hidden")
	}
	ui.do(t, func() {
		if ui.app.GetFocus() == ui.screen.Root() {
			t.Error("focus stolen")
		}
	})
}

func TestF6AutomaticRefresh(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	login(ui.session)
	ui.enter(t)
	feed.update(udp(notificationclient.Subscribing), discussionclient.State{})
	ui.see(t, "Subscribing")
	calls := ui.dispatch.calls.Load()
	<-time.NewTimer(1100 * time.Millisecond).C
	if ui.dispatch.calls.Load() != calls {
		t.Fatal("unchanged display dispatched redraws")
	}
	feed.update(notificationclient.State{Status: notificationclient.Subscribed}, discussionclient.State{Connection: discussionclient.Connected, Membership: discussionclient.Joined, Room: "general"})
	hasStatus(t, ui.see(t, "Subscribed"), "WebSocket", "Connected")
}

func TestF6VisibilityAndCoalescing(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ev := login(ui.session)
	ui.enter(t)
	ui.dispatch.hold.Store(true)
	feed.update(udp(notificationclient.Unconfirmed), discussionclient.State{})
	callback := await(t, ui.dispatch.queue)
	calls := ui.dispatch.calls.Load()
	feed.update(udp(notificationclient.Unsubscribing), discussionclient.State{})
	<-time.NewTimer(1100 * time.Millisecond).C
	if ui.dispatch.calls.Load() != calls {
		t.Fatal("more than one pending callback")
	}
	ui.do(t, func() {
		_ = ui.shell.Show(tui.ScreenBrowser)
		callback()
		if ui.app.GetFocus() == ui.screen.Root() {
			t.Error("pending refresh stole focus")
		}
	})
	ui.see(t, "Other screen")
	ui.dispatch.hold.Store(false)
	ui.enter(t)
	ui.see(t, "Unsubscribing")
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.AuthFailed})
	ui.see(t, "Authentication failed")
}

func TestF6LoginIsolation(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	old := login(ui.session)
	ui.enter(t)
	ui.dispatch.hold.Store(true)
	ui.session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connecting})
	callback := await(t, ui.dispatch.queue)
	ui.do(t, func() {
		ui.session.Logout()
		_ = ui.shell.Show(tui.ScreenLogin)
		fresh := login(ui.session)
		ui.session.SetSyncState(fresh.Gen, syncclient.State{Status: syncclient.AuthFailed})
		ui.session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected})
		_ = ui.shell.Show(tui.ScreenStatus)
		callback()
	})
	text := ui.see(t, "Authentication failed")
	if hasStatus(t, text, "TCP", "Authentication failed"); strings.Contains(text, "Connecting") || strings.Contains(text, "Connected") {
		t.Fatal("stale login rendered")
	}
	ui.dispatch.hold.Store(false)
}

func TestF6CloseWithPendingRefresh(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ev := login(ui.session)
	ui.enter(t)
	ui.dispatch.hold.Store(true)
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.AuthFailed})
	callback := await(t, ui.dispatch.queue)
	closed := make(chan struct{})
	go func() { ui.screen.Close(); close(closed) }()
	await(t, closed)
	ui.do(t, callback)
	ui.do(t, func() { ui.screen.OnShow() })
	if strings.Contains(ui.sim.frame.Load().(string), "Authentication failed") {
		t.Fatal("callback mutated closed widgets")
	}
	ui.stop(t)
	ui.screen.Close()
	// The real Dispatcher remains nonblocking after Run ends. Close still
	// completes even when a callback can no longer reach that event loop.
}

func TestF6CloseBeforeUIStarts(t *testing.T) {
	session := tui.NewSession()
	feed := &snapshots{}
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()), UDPState: feed.udpState, WSState: feed.wsState})
	screen.Close()
	screen.Close()
}

func TestF6CloseAfterUIStops(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ev := login(ui.session)
	ui.enter(t)
	ui.stop(t)
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "after_stop"})
	// Observe a real dispatch after the event loop ends. The dispatcher may
	// have a drainer waiting for the loop, but F6's worker must still exit.
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for ui.dispatch.calls.Load() == 0 {
		select {
		case <-poll.C:
		case <-timer.C:
			t.Fatal("no refresh dispatched after stopping UI")
		}
	}
	done := make(chan struct{})
	go func() { ui.screen.Close(); close(done) }()
	await(t, done)
	ui.screen.Close()
}

func TestF6DiscardsReadAcrossNavigationAndLogin(t *testing.T) {
	for _, scenario := range []string{"navigation away", "login generation"} {
		t.Run(scenario, func(t *testing.T) {
			session := tui.NewSession()
			old := login(session)
			session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected})
			entered, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			var reads atomic.Int64
			readAtDispatch := make(chan int64, 4)
			dispatch := &observed{
				Dispatcher: tui.NewDispatcher(tview.NewApplication()), queue: make(chan func(), 4),
				beforeDispatch: func() { readAtDispatch <- reads.Load() },
			}
			dispatch.hold.Store(true)
			screen := statusstui.New(statusstui.Deps{
				Session: session, Dispatch: dispatch,
				UDPState: func() notificationclient.State {
					if reads.Add(1) == 2 {
						close(entered)
						<-release
					}
					return notificationclient.State{Status: notificationclient.Unsubscribed}
				},
				WSState: func() discussionclient.State {
					if reads.Load() == 2 {
						completed <- struct{}{}
					}
					return discussionclient.State{Connection: discussionclient.Inactive}
				},
			})
			t.Cleanup(screen.Close)
			t.Cleanup(unblock)
			sim := tcell.NewSimulationScreen("UTF-8")
			check(t, sim.Init())
			t.Cleanup(sim.Fini)
			screen.OnShow()
			hasStatus(t, draw(sim, screen.Root(), 120, 18), "TCP", "Connected")
			// The worker captures a different TCP value before blocking in UDP.
			session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.AuthFailed})
			screen.Root().Focus(func(tview.Primitive) {})
			await(t, entered)
			if scenario == "navigation away" {
				screen.Root().Blur()
			} else {
				// Keep F6 focused to exercise generation rejection independently
				// of visibility. The screen stays open throughout the assertions.
				session.Logout()
				fresh := login(session)
				session.SetSyncState(fresh.Gen, syncclient.State{Status: syncclient.Connecting})
			}
			unblock()
			await(t, completed)
			if scenario == "navigation away" {
				timer := time.NewTimer(1100 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-readAtDispatch:
					t.Fatal("hidden changed snapshot was dispatched")
				case <-timer.C:
				}
				hasStatus(t, draw(sim, screen.Root(), 120, 18), "TCP", "Connected")
				if reads.Load() != 2 {
					t.Fatal("sampling continued after navigation away")
				}
			} else {
				// A third read proves the blocked, crossed-generation sample
				// finished and was rejected before the next refresh was queued.
				if read := await(t, readAtDispatch); read != 3 {
					t.Fatalf("refresh dispatched on read %d, want fresh read 3", read)
				}
				callback := await(t, dispatch.queue)
				callback()
				frame := draw(sim, screen.Root(), 120, 18)
				hasStatus(t, frame, "TCP", "Connecting")
				if strings.Contains(frame, "Authentication failed") {
					t.Fatal("crossed-generation sample reached the display")
				}
			}
		})
	}
}

func TestF6ConcurrentStateChanges(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ev := login(ui.session)
	ui.enter(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			feed.update(notificationclient.State{Status: notificationclient.Subscribed, Revision: uint64(i)}, discussionclient.State{
				Connection: discussionclient.Connected, Membership: discussionclient.Joined,
				Room: "general", RoomGen: uint64(i),
			})
			ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "concurrent"})
		}
	}()
	for range 10 {
		ui.do(t, func() { _ = ui.shell.Show(tui.ScreenBrowser); _ = ui.shell.Show(tui.ScreenStatus) })
	}
	await(t, done)
	ui.seeStatus(t, "TCP", "Connected")
	ui.seeStatus(t, "UDP", "Subscribed")
	ui.seeStatus(t, "WebSocket", "Connected")
}

func TestF6RealReadersAndSessionExpiry(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	peer, err := net.ListenPacket("udp", "127.0.0.1:0")
	check(t, err)
	defer peer.Close()
	var httpCalls, wsCalls atomic.Int64
	sockets := make(chan *websocket.Conn, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			httpCalls.Add(1)
			io.WriteString(w, `{"manga":[]}`)
			return
		}
		wsCalls.Add(1)
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			sockets <- conn
		}
	}))
	defer server.Close()
	var notifications *notificationstui.Screen
	var discussion *discussionstui.Screen
	var status *statusstui.Screen
	ui.do(t, func() {
		notifications = notificationstui.New(ui.dispatch.Dispatcher, ui.session, peer.LocalAddr().String(), log, nil)
		discussion = discussionstui.New(discussionstui.Deps{
			Session: ui.session, Dispatch: ui.dispatch.Dispatcher,
			API:   api.New(server.URL, ui.session, deadline),
			WSURL: "ws" + strings.TrimPrefix(server.URL, "http") + "/ws", Log: log,
			Focus: func(p tview.Primitive) { ui.app.SetFocus(p) },
			Expired: func() {
				ui.session.Logout()
				_ = ui.shell.Show(tui.ScreenLogin)
			},
		})
		// This second screen tests the actual accessor method values and owns
		// its own worker, independently of the presentation fixture's screen.
		status = statusstui.New(statusstui.Deps{Session: ui.session, Dispatch: ui.dispatch.Dispatcher, UDPState: notifications.UDPState, WSState: discussion.WSState})
		ui.app.SetRoot(status.Root(), true)
		ui.app.SetFocus(status.Root())
	})
	defer notifications.Close()
	defer discussion.Close()
	defer status.Close()
	tokens := identityinfra.NewTokenService([]byte("status-test-secret"), time.Hour)
	token, err := tokens.Issue(identitydomain.Claims{UserID: "alice", Username: "alice"})
	check(t, err)
	ui.session.Login(token, tui.User{ID: "alice", Username: "alice"})
	conn := await(t, sockets)
	defer conn.Close()
	ui.do(t, status.OnShow)
	ui.see(t, "Unsubscribed")
	ui.see(t, "Connected")
	// Subscribe using F5's public input handler, then release its real ACK
	// after F6 is already visible.
	ui.do(t, func() {
		notifications.Root().InputHandler()(tcell.NewEventKey(tcell.KeyRune, 's', 0), func(tview.Primitive) {})
	})
	check(t, peer.SetReadDeadline(time.Now().Add(deadline)))
	data := make([]byte, 2048)
	n, addr, err := peer.ReadFrom(data)
	check(t, err)
	var request map[string]string
	check(t, json.Unmarshal(data[:n], &request))
	if request["type"] != "subscribe" {
		t.Fatalf("unexpected UDP request %s", data[:n])
	}
	ui.see(t, "Subscribing")
	_, err = peer.WriteTo([]byte(`{"type":"subscribed"}`), addr)
	check(t, err)
	ui.see(t, "Subscribed")
	// A heartbeat is allowed and handled by the existing WS reader. F6
	// must add no application request, connection, or UDP subscription.
	check(t, conn.WriteControl(websocket.PingMessage, []byte("status-test"), time.Now().Add(deadline)))
	check(t, conn.SetReadDeadline(time.Now().Add(1200*time.Millisecond)))
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatal("F6 sent an unexpected WS application message")
	}
	if wsCalls.Load() != 1 || httpCalls.Load() != 0 {
		t.Fatalf("unexpected network activity WS=%d HTTP=%d", wsCalls.Load(), httpCalls.Load())
	}
	check(t, peer.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	if _, _, err = peer.ReadFrom(data); err == nil {
		t.Fatal("F6 sent an extra UDP request")
	}
	// Force the real next handshake through 401. F4's existing expiration
	// callback must clear the login immediately, without a status delay.
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer refused.Close()
	ui.do(t, func() { discussion.Close() })
	expired := make(chan struct{}, 1)
	var rejecting *discussionstui.Screen
	ui.do(t, func() {
		rejecting = discussionstui.New(discussionstui.Deps{
			Session: ui.session, Dispatch: ui.dispatch.Dispatcher,
			WSURL: "ws" + strings.TrimPrefix(refused.URL, "http"), Log: log,
			Expired: func() {
				ui.session.Logout()
				_ = ui.shell.Show(tui.ScreenLogin)
				expired <- struct{}{}
			},
		})
	})
	defer rejecting.Close()
	ui.session.Logout()
	ui.session.Login(token, tui.User{ID: "alice", Username: "alice"})
	await(t, expired)
	if ui.session.LoggedIn() {
		t.Fatal("401 did not end the real login")
	}
	// Restore the shell after the direct-root integration fixture.
	ui.do(t, func() { ui.app.SetRoot(ui.shell.Root(), true); _ = ui.shell.Show(tui.ScreenLogin) })
	ui.see(t, "Login")
}
