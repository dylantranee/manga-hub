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

func hasStatus(t *testing.T, frame, protocol, want string) {
	t.Helper()
	// At the normal widths used by these assertions the protocol column is
	// 24 cells, followed by a gap and the 21-cell status column.
	for _, line := range strings.Split(frame, "\n") {
		cells := []rune(line)
		if len(cells) >= 47 && strings.TrimSpace(string(cells[1:25])) == protocol {
			if got := strings.TrimSpace(string(cells[26:47])); got != want {
				t.Fatalf("%s status=%q, want %q in\n%s", protocol, got, want, frame)
			}
			return
		}
	}
	t.Fatalf("missing protocol row %q in\n%s", protocol, frame)
}

func TestF6StatePresentation(t *testing.T) {
	session := tui.NewSession()
	ev := login(session)
	feed := &snapshots{}
	app := tview.NewApplication()
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: tui.NewDispatcher(app), UDPState: feed.udpState, WSState: feed.wsState})
	defer screen.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	check(t, sim.Init())
	defer sim.Fini()
	tcpCases := []struct {
		state syncclient.Status
		label string
	}{
		{syncclient.Disconnected, "Disconnected"}, {syncclient.Connecting, "Connecting"},
		{syncclient.Connected, "Connected"}, {syncclient.AuthFailed, "Authentication failed"},
	}
	for _, tc := range tcpCases {
		session.SetSyncState(ev.Gen, syncclient.State{Status: tc.state, SessionID: "s_current", Err: "TCP test failure"})
		screen.OnShow()
		text := draw(sim, screen.Root(), 120, 18)
		hasStatus(t, text, "TCP - Progress Sync", tc.label)
		has(t, text, "TCP test failure")
		if strings.Contains(text, "s_current") != (tc.state == syncclient.Connected) {
			t.Fatal("session ID shown outside Connected")
		}
	}
	for _, tc := range []struct {
		state     syncclient.Status
		err, want string
	}{
		{syncclient.Disconnected, "read: EOF", "Lost connection to the server."},
		{syncclient.Disconnected, "connection closed", "Lost connection to the server."},
		{syncclient.Disconnected, "read: read tcp 127.0.0.1:1234->127.0.0.1:5678: wsarecv: An existing connection was forcibly closed by the remote host.", "Lost connection to the server."},
		{syncclient.Disconnected, "read: read tcp 127.0.0.1:1234->127.0.0.1:5678: read: connection reset by peer", "Lost connection to the server."},
		{syncclient.Disconnected, "read: read tcp 127.0.0.1:1234->127.0.0.1:5678: i/o timeout", "read: read tcp 127.0.0.1:1234->127.0.0.1:5678: i/o timeout"},
		{syncclient.Disconnected, "read: bufio.Scanner: token too long", "read: bufio.Scanner: token too long"},
		{syncclient.Disconnected, "dial: server lookup failed", "dial: server lookup failed"},
		{syncclient.Disconnected, "auth reply: unexpected type", "auth reply: unexpected type"},
		{syncclient.AuthFailed, "progress sync: token rejected", "progress sync: token rejected"},
		{syncclient.Connected, "read: EOF", "read: EOF"},
	} {
		session.SetSyncState(ev.Gen, syncclient.State{Status: tc.state, Err: tc.err})
		screen.OnShow()
		text := draw(sim, screen.Root(), 160, 18)
		has(t, text, tc.want)
		if tc.err != tc.want && strings.Contains(text, tc.err) {
			t.Fatal("raw socket diagnostic shown beside concise feedback")
		}
	}
	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.AuthFailed, Err: "TCP test failure"})
	udpCases := []struct {
		state         notificationclient.Status
		label, detail string
	}{
		{notificationclient.Inactive, "Inactive", "No notification session."},
		{notificationclient.Unsubscribed, "Unsubscribed", "Notifications are off."},
		{notificationclient.Subscribing, "Subscribing", "Waiting for subscription acknowledgement."},
		{notificationclient.Subscribed, "Subscribed", "Subscription acknowledged."},
		{notificationclient.Unsubscribing, "Unsubscribing", "Waiting for unsubscribe acknowledgement."},
		{notificationclient.Unconfirmed, "Unconfirmed", "Subscription uncertain. Alerts may arrive."},
		{notificationclient.Unavailable, "Unavailable", "UDP unavailable."},
	}
	for _, tc := range udpCases {
		feed.update(notificationclient.State{Status: tc.state, Err: "UDP unavailable. Press S to try again."}, discussionclient.State{Connection: discussionclient.Inactive})
		screen.OnShow()
		text := draw(sim, screen.Root(), 140, 18)
		hasStatus(t, text, "UDP - Notifications", tc.label)
		has(t, text, tc.detail, "Open F5 to retry.", "UDP subscription does not guarantee server availability.")
		if strings.Count(text, "UDP unavailable.") != 1 {
			t.Fatal("UDP error repeated")
		}
	}
	feed.update(notificationclient.State{
		Status: notificationclient.Unconfirmed,
		Err:    "No UDP acknowledgement. Press S or U to try again.",
	}, discussionclient.State{
		Connection: discussionclient.Disconnected, Retry: true,
		Err: "Lost connection to the server.",
	})
	screen.OnShow()
	text := draw(sim, screen.Root(), 120, 18)
	has(t, text, "Unconfirmed", "Alerts may arrive.", "No UDP acknowledgement.", "Open F5 to retry.", "Retrying.")
	if strings.Count(text, "No UDP acknowledgement.") != 1 || strings.Count(text, "Lost connection to the server.") != 1 {
		t.Fatal("timeout or connection error repeated")
	}
	_, _, style, _ := sim.GetContent(1, 6)
	foreground, _, _ := style.Decompose()
	if foreground != tcell.ColorYellow {
		t.Fatalf("acknowledgement uncertainty color=%v, want yellow", foreground)
	}
	for _, connection := range []discussionclient.Connection{
		discussionclient.Inactive, discussionclient.Connecting, discussionclient.Connected,
		discussionclient.Disconnected, discussionclient.AuthFailed,
	} {
		feed.update(notificationclient.State{}, discussionclient.State{
			Connection: connection, Membership: discussionclient.NoRoom,
			Retry: connection == discussionclient.Disconnected, DeliveryUncertain: true,
		})
		screen.OnShow()
		text := draw(sim, screen.Root(), 120, 18)
		hasStatus(t, text, "WebSocket - Discussion", string(connection))
		has(t, text, "Recent messages may not have arrived.")
		if connection == discussionclient.Disconnected {
			has(t, text, "Retrying.")
		}
	}
	for _, tc := range []struct {
		member discussionclient.Membership
		detail string
	}{
		{discussionclient.NoRoom, "No room."}, {discussionclient.Joining, "Joining one-piece"},
		{discussionclient.Joined, "Joined General"}, {discussionclient.Leaving, "Leaving General. Next one-piece"},
	} {
		feed.update(notificationclient.State{}, discussionclient.State{Connection: discussionclient.Connected, Membership: tc.member, Room: "general", Target: "one-piece"})
		screen.OnShow()
		has(t, draw(sim, screen.Root(), 120, 18), tc.detail)
	}
}

func TestF6LayoutAndSafeText(t *testing.T) {
	session := tui.NewSession()
	ev := login(session)
	feed := &snapshots{ws: discussionclient.State{Connection: discussionclient.Connected, Membership: discussionclient.Joined, Room: "[red]漫画-room-with-a-long-identifier-123456789"}}
	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_abcdefghijklmnopqrstuvwxyz0123456789", Err: "[green]unsafe\x1b\nline\t文字"})
	screen := statusstui.New(statusstui.Deps{Session: session, Dispatch: tui.NewDispatcher(tview.NewApplication()), UDPState: feed.udpState, WSState: feed.wsState})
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
		if size[0] >= 60 {
			has(t, text, "Connection Status", "Protocol", "Status", "Details", "Connected")
		}
		if strings.ContainsRune(text, '\x1b') {
			t.Fatal("terminal escape retained")
		}
	}
	text := draw(sim, screen.Root(), 160, 24)
	has(t, text, "s_abcdefghijklmnopqrstuvwxyz0123456789", "[red]漫画-room-with-a-long-identifier-123456789", "[green]unsafe line 文字")
	if strings.Count(text, "unsafe") != 1 || strings.Contains(text, "F6 Status") {
		t.Fatal("duplicate error or footer")
	}
	// Check actual cell colors, including a markup-like room name.
	cells, width, _ := sim.GetContents()
	for _, tc := range []struct {
		text  string
		color tcell.Color
	}{{"Protocol", tcell.ColorYellow}, {"Connected", tcell.ColorGreen}, {"[red]", tcell.ColorGreen}, {"[green]", tcell.ColorRed}} {
		found := false
		for y := 0; y < 24; y++ {
			var line strings.Builder
			for _, cell := range cells[y*width : (y+1)*width] {
				for _, r := range cell.Runes {
					line.WriteRune(r)
				}
			}
			if index := strings.Index(line.String(), tc.text); index >= 0 {
				foreground, _, _ := cells[y*width+index].Style.Decompose()
				if foreground != tc.color {
					t.Fatalf("%s color=%v want %v", tc.text, foreground, tc.color)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing colored text %s", tc.text)
		}
	}
	// Six inner rows fit the table and two feedback lines, leaving no room
	// for the explanatory notes. Both problems must remain visible.
	session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Disconnected, Err: "Progress sync failed."})
	feed.update(notificationclient.State{Status: notificationclient.Unsubscribed}, discussionclient.State{
		Connection: discussionclient.Disconnected, DeliveryUncertain: true,
	})
	screen.OnShow()
	short := draw(sim, screen.Root(), 120, 8)
	hasStatus(t, short, "TCP - Progress Sync", "Disconnected")
	hasStatus(t, short, "WebSocket - Discussion", "Disconnected")
	has(t, short, "Progress sync failed.", "Recent messages may not have arrived.")
	if strings.Contains(short, "UDP subscription does not guarantee") || strings.Contains(short, "Status updates automatically.") {
		t.Fatal("notes displaced constrained-height feedback")
	}
	has(t, draw(sim, screen.Root(), 120, 18), "Progress sync failed.", "Recent messages may not have arrived.",
		"UDP subscription does not guarantee server availability.", "Status updates automatically.")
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
	ev := login(ui.session)
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_immediate"})
	ui.do(t, func() {
		ui.shell.HandleKey(tcell.NewEventKey(tcell.KeyF6, 0, tcell.ModNone))
		if ui.app.GetFocus() != ui.screen.Root() {
			t.Error("F6 root did not retain focus")
		}
	})
	ui.see(t, "s_immediate")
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
	ev := login(ui.session)
	ui.enter(t)
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_automatic"})
	ui.see(t, "s_automatic")
	calls := ui.dispatch.calls.Load()
	<-time.NewTimer(1100 * time.Millisecond).C
	if ui.dispatch.calls.Load() != calls {
		t.Fatal("unchanged display dispatched redraws")
	}
	feed.update(notificationclient.State{Status: notificationclient.Subscribed}, discussionclient.State{Connection: discussionclient.Connected, Membership: discussionclient.Joined, Room: "general"})
	has(t, ui.see(t, "Joined General"), "Subscribed")
}

func TestF6VisibilityAndCoalescing(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	ev := login(ui.session)
	ui.enter(t)
	ui.dispatch.hold.Store(true)
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_pending"})
	callback := await(t, ui.dispatch.queue)
	calls := ui.dispatch.calls.Load()
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_latest"})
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
	ui.see(t, "s_latest")
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Disconnected, Err: "slot released"})
	ui.see(t, "slot released")
}

func TestF6LoginIsolation(t *testing.T) {
	feed := &snapshots{}
	ui := newTerminal(t, feed)
	old := login(ui.session)
	ui.enter(t)
	ui.dispatch.hold.Store(true)
	ui.session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "old_login"})
	callback := await(t, ui.dispatch.queue)
	ui.do(t, func() {
		ui.session.Logout()
		_ = ui.shell.Show(tui.ScreenLogin)
		fresh := login(ui.session)
		ui.session.SetSyncState(fresh.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "fresh_login"})
		ui.session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "obsolete"})
		_ = ui.shell.Show(tui.ScreenStatus)
		callback()
	})
	text := ui.see(t, "fresh_login")
	if strings.Contains(text, "old_login") || strings.Contains(text, "obsolete") {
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
	ui.session.SetSyncState(ev.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "closed_value"})
	callback := await(t, ui.dispatch.queue)
	closed := make(chan struct{})
	go func() { ui.screen.Close(); close(closed) }()
	await(t, closed)
	ui.do(t, callback)
	ui.do(t, func() { ui.screen.OnShow() })
	if strings.Contains(ui.sim.frame.Load().(string), "closed_value") {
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
			session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "old_session"})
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
			has(t, draw(sim, screen.Root(), 120, 18), "old_session")
			// The worker captures a different TCP value before blocking in UDP.
			session.SetSyncState(old.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "pending_session"})
			screen.Root().Focus(func(tview.Primitive) {})
			await(t, entered)
			if scenario == "navigation away" {
				screen.Root().Blur()
			} else {
				// Keep F6 focused to exercise generation rejection independently
				// of visibility. The screen stays open throughout the assertions.
				session.Logout()
				fresh := login(session)
				session.SetSyncState(fresh.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "new_session"})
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
				has(t, draw(sim, screen.Root(), 120, 18), "old_session")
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
				has(t, frame, "new_session")
				if strings.Contains(frame, "pending_session") || strings.Contains(frame, "old_session") {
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
	has(t, ui.see(t, "concurrent"), "Joined General")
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
