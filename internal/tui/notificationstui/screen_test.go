package notificationstui_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/notification/transport"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
	"github.com/dylantranee/manga-hub/internal/tui/notificationstui"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

const (
	wait    = 4 * time.Second
	testKey = "notifications-screen-test-key"
)

// observedDispatcher forwards callbacks to the real UI and exposes enqueue timing.
type observedDispatcher struct {
	tui.Dispatcher
	enqueued chan struct{}
}

func (d *observedDispatcher) Dispatch(f func()) {
	d.Dispatcher.Dispatch(f)
	select {
	case d.enqueued <- struct{}{}:
	default:
	}
}

// terminal drives the shell with a real event loop on a simulated terminal.
type terminal struct {
	app     *tview.Application
	sim     tcell.SimulationScreen
	session *tui.Session
	screen  *notificationstui.Screen
	updates *observedDispatcher
	tokens  *identityinfra.TokenService
}

func startTerminal(t *testing.T, addr string) *terminal {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	app := tview.NewApplication().SetScreen(sim)
	guard := &tui.Guard{}
	updates := &observedDispatcher{Dispatcher: tui.NewGuardedDispatcher(app, guard), enqueued: make(chan struct{}, 32)}
	session := tui.NewSession()
	session.Guard = guard
	focus := func(p tview.Primitive) { app.SetFocus(p) }
	shell := tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF2, Label: "Browser", Screen: tui.ScreenBrowser},
		{Key: tcell.KeyF5, Label: "Notifications", Screen: tui.ScreenNotifications},
	}, focus)
	notifications := notificationstui.New(updates, session, addr, slog.New(slog.NewTextHandler(io.Discard, nil)), guard)
	if err := shell.Register(notifications); err != nil {
		t.Fatal(err)
	}
	// The Browser lists the catalog when first shown; an empty catalog keeps
	// this terminal independent of a real backend.
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"manga":[]}`)
	}))
	t.Cleanup(catalog.Close)
	browserDeps := screens.Deps{
		API: api.New(catalog.URL, session, 5*time.Second), Dispatch: updates, Guard: guard, Focus: focus,
	}
	if err := shell.Register(screens.NewBrowser(browserDeps, nil)); err != nil {
		t.Fatal(err)
	}
	app.SetRoot(shell.Root(), true).SetInputCapture(shell.HandleKey)
	if err := shell.Show(tui.ScreenBrowser); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	guard.Go(func() { done <- app.Run() })
	t.Cleanup(func() {
		session.Logout()
		notifications.Close()
		guard.Go(app.Stop)
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(wait):
			t.Error("TUI event loop did not stop")
		}
	})
	ui := &terminal{
		app: app, sim: sim, session: session, screen: notifications, updates: updates,
		tokens: identityinfra.NewTokenService([]byte(testKey), time.Hour),
	}
	ui.expectText(t, "Manga Browser")
	return ui
}

func (ui *terminal) login(t *testing.T, name string) string {
	t.Helper()
	token, err := ui.tokens.Issue(identitydomain.Claims{UserID: name, Username: name})
	if err != nil {
		t.Fatal(err)
	}
	ui.session.Login(token, tui.User{ID: name, Username: name})
	return token
}

func (ui *terminal) key(key tcell.Key, r rune) {
	ui.app.QueueEvent(tcell.NewEventKey(key, r, tcell.ModNone))
}

func (ui *terminal) rendered(t *testing.T) string {
	t.Helper()
	drawn := make(chan string, 1)
	ui.updates.Dispatcher.Dispatch(func() {
		cells, _, _ := ui.sim.GetContents()
		var text strings.Builder
		for _, cell := range cells {
			for _, r := range cell.Runes {
				text.WriteRune(r)
			}
		}
		drawn <- text.String()
	})
	select {
	case text := <-drawn:
		return text
	case <-time.After(wait):
		t.Fatal("TUI did not redraw")
		return ""
	}
}

func (ui *terminal) expectText(t *testing.T, want string) string {
	t.Helper()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	draw := time.NewTicker(10 * time.Millisecond)
	defer draw.Stop()
	for {
		select {
		case <-draw.C:
			if got := ui.rendered(t); strings.Contains(got, want) {
				return got
			}
		case <-deadline.C:
			t.Fatalf("TUI never displayed %q", want)
			return ""
		}
	}
}

// lineOf returns the screen row where text first appears, or -1.
func (ui *terminal) lineOf(t *testing.T, text string) int {
	t.Helper()
	found := make(chan int, 1)
	ui.updates.Dispatcher.Dispatch(func() {
		cells, width, _ := ui.sim.GetContents()
		for y := 0; (y+1)*width <= len(cells); y++ {
			var line strings.Builder
			for _, cell := range cells[y*width : (y+1)*width] {
				if len(cell.Runes) > 0 {
					line.WriteRune(cell.Runes[0])
				}
			}
			if strings.Contains(line.String(), text) {
				found <- y
				return
			}
		}
		found <- -1
	})
	select {
	case y := <-found:
		return y
	case <-time.After(wait):
		t.Fatal("TUI did not redraw")
		return -1
	}
}

// rowPattern matches a history row: title, chapter and an HH:MM:SS receive time.
func rowPattern(title string, chapter int) *regexp.Regexp {
	return regexp.MustCompile(regexp.QuoteMeta(title) + ` +` + strconv.Itoa(chapter) + ` +\d\d:\d\d:\d\d`)
}

// expectRow waits until the history table shows title at chapter.
func (ui *terminal) expectRow(t *testing.T, title string, chapter int) string {
	t.Helper()
	row := rowPattern(title, chapter)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	draw := time.NewTicker(10 * time.Millisecond)
	defer draw.Stop()
	for {
		select {
		case <-draw.C:
			if got := ui.rendered(t); row.MatchString(got) {
				return got
			}
		case <-deadline.C:
			t.Fatalf("TUI never displayed a row for %s chapter %d", title, chapter)
			return ""
		}
	}
}

func (ui *terminal) expectState(t *testing.T, want notificationclient.Status) {
	t.Helper()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	check := time.NewTicker(10 * time.Millisecond)
	defer check.Stop()
	for {
		if ui.screen.UDPState().Status == want {
			return
		}
		select {
		case <-check.C:
		case <-deadline.C:
			t.Fatalf("UDP status = %v, want %v", ui.screen.UDPState().Status, want)
		}
	}
}

func loopback(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func expectRequest(t *testing.T, peer *net.UDPConn, action, token string) *net.UDPAddr {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	var data [2048]byte
	n, from, err := peer.ReadFromUDP(data[:])
	if err != nil {
		t.Fatalf("read %s: %v", action, err)
	}
	var body map[string]string
	if json.Unmarshal(data[:n], &body) != nil || body["type"] != action || body["token"] != token {
		t.Fatalf("unexpected %s datagram", action)
	}
	return from
}

func send(t *testing.T, peer *net.UDPConn, to *net.UDPAddr, body string) {
	t.Helper()
	if err := peer.SetWriteDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.WriteToUDP([]byte(body), to); err != nil {
		t.Fatal(err)
	}
}

func TestF5SubscriptionFeedbackAndAlertsWhileHidden(t *testing.T) {
	peer := loopback(t)
	ui := startTerminal(t, peer.LocalAddr().String())
	token := ui.login(t, "alice")
	ui.key(tcell.KeyF5, 0)
	ui.expectText(t, "Not subscribed. Press S to subscribe.")
	// With nothing received, the status sits under the headers, not by the
	// help line.
	if header, status, help := ui.lineOf(t, "Received"), ui.lineOf(t, "Not subscribed"), ui.lineOf(t, "S Subscribe"); status != header+1 || help-status < 2 {
		t.Fatalf("header row %d, status row %d, help row %d", header, status, help)
	}
	ui.key(tcell.KeyRune, 's')
	from := expectRequest(t, peer, "subscribe", token)
	ui.expectText(t, "Subscribing… waiting for UDP acknowledgement.")
	send(t, peer, from, `{"type":"subscribed"}`)
	if got := ui.expectText(t, "Subscription acknowledged."); !strings.Contains(got, "No new chapters yet.") {
		t.Fatalf("subscribed with no alerts but no empty-table line: %s", got)
	}
	// The confirmation sits above the help line; the empty list speaks
	// under its headers.
	if header, empty, status, help := ui.lineOf(t, "Received"), ui.lineOf(t, "No new chapters yet."), ui.lineOf(t, "Subscription acknowledged"), ui.lineOf(t, "S Subscribe"); empty != header+1 || status != help-1 {
		t.Fatalf("header %d, empty %d, status %d, help %d", header, empty, status, help)
	}

	ui.key(tcell.KeyF2, 0)
	ui.expectText(t, "Manga Browser")
	send(t, peer, from, `{"type":"new_chapter","manga_id":"one-piece","title":"One Piece","chapter":1101}`)
	ui.key(tcell.KeyF5, 0)
	got := ui.expectRow(t, "One Piece", 1101)
	// With rows, the status moves to its line just above the help line.
	if status, help := ui.lineOf(t, "Subscription acknowledged"), ui.lineOf(t, "S Subscribe"); status != help-1 {
		t.Fatalf("status row %d, help row %d", status, help)
	}
	if strings.Contains(got, "[green]") {
		t.Fatal("color tags drawn as text")
	}
	if !regexp.MustCompile(`Title +Chapter +Received`).MatchString(got) || strings.Contains(got, "New chapters") {
		t.Fatal("history is not a single-frame table with Title, Chapter and Received columns")
	}
	ui.key(tcell.KeyRune, 'u')
	if to := expectRequest(t, peer, "unsubscribe", token); to.AddrPort() != from.AddrPort() {
		t.Fatal("unsubscribe used a different source address")
	}
	ui.expectText(t, "Unsubscribing… waiting for UDP acknowledgement.")
	send(t, peer, from, `{"type":"unsubscribed"}`)
	ui.expectText(t, "✓ Unsubscribed.")
	if status, help := ui.lineOf(t, "✓ Unsubscribed."), ui.lineOf(t, "S Subscribe"); status != help-1 {
		t.Fatalf("unsubscribe confirmation at row %d, help at row %d", status, help)
	}
}

// holdUI keeps dispatcher callbacks queued while allowing explicit key actions.
func (ui *terminal) holdUI(t *testing.T) (chan<- rune, func()) {
	t.Helper()
	for len(ui.updates.enqueued) > 0 {
		<-ui.updates.enqueued
	}
	blocked := make(chan struct{})
	keys := make(chan rune, 2)
	unblock := sync.OnceFunc(func() { close(keys) })
	t.Cleanup(unblock)
	ui.updates.Dispatcher.Dispatch(func() {
		close(blocked)
		for key := range keys {
			focus := func(p tview.Primitive) { ui.app.SetFocus(p) }
			ui.screen.Root().InputHandler()(tcell.NewEventKey(tcell.KeyRune, key, tcell.ModNone), focus)
		}
	})
	select {
	case <-blocked:
	case <-time.After(wait):
		t.Fatal("UI did not reach the barrier")
	}
	return keys, unblock
}

func (ui *terminal) expectQueuedUpdate(t *testing.T) {
	t.Helper()
	select {
	case <-ui.updates.enqueued:
	case <-time.After(wait):
		t.Fatal("old chapter update did not reach the UI queue")
	}
}

// TestF5DiscardsQueuedAlertOnRelogin holds the real UI while an old alert queues.
func TestF5DiscardsQueuedAlertOnRelogin(t *testing.T) {
	peer := loopback(t)
	ui := startTerminal(t, peer.LocalAddr().String())
	oldToken := ui.login(t, "alice")
	ui.key(tcell.KeyF5, 0)
	ui.expectText(t, "Not subscribed.")
	ui.key(tcell.KeyRune, 's')
	oldAddr := expectRequest(t, peer, "subscribe", oldToken)
	send(t, peer, oldAddr, `{"type":"subscribed"}`)
	ui.expectText(t, "Subscription acknowledged.")

	_, unblock := ui.holdUI(t)
	send(t, peer, oldAddr, `{"type":"new_chapter","manga_id":"old","title":"Old Login Alert","chapter":7}`)
	ui.expectQueuedUpdate(t)

	ui.session.Logout()
	if ui.screen.UDPState().Status != notificationclient.Inactive {
		t.Fatal("logged out session still exposes old UDP state")
	}
	newToken := ui.login(t, "bob")
	if to := expectRequest(t, peer, "unsubscribe", oldToken); to.AddrPort() != oldAddr.AddrPort() {
		t.Fatal("logout cleanup used a different source address")
	}
	unblock()
	ui.expectText(t, "Not subscribed.")
	ui.key(tcell.KeyRune, 's')
	newAddr := expectRequest(t, peer, "subscribe", newToken)
	send(t, peer, newAddr, `{"type":"subscribed"}`)
	ui.expectText(t, "Subscription acknowledged.")
	send(t, peer, newAddr, `{"type":"new_chapter","manga_id":"new","title":"New Login Alert","chapter":8}`)
	got := ui.expectRow(t, "New Login Alert", 8)
	if strings.Contains(got, "Old Login Alert") {
		t.Fatal("queued alert from the old login was displayed")
	}
}

// TestF5DiscardsQueuedAlertOnResubscribe verifies the gate within a single login.
func TestF5DiscardsQueuedAlertOnResubscribe(t *testing.T) {
	peer := loopback(t)
	ui := startTerminal(t, peer.LocalAddr().String())
	token := ui.login(t, "alice")
	ui.key(tcell.KeyF5, 0)
	ui.expectText(t, "Not subscribed.")
	ui.key(tcell.KeyRune, 's')
	addr := expectRequest(t, peer, "subscribe", token)
	send(t, peer, addr, `{"type":"subscribed"}`)
	ui.expectText(t, "Subscription acknowledged.")

	keys, unblock := ui.holdUI(t)
	send(t, peer, addr, `{"type":"new_chapter","manga_id":"old","title":"Old Subscription Alert","chapter":7}`)
	ui.expectQueuedUpdate(t)
	keys <- 'u'
	unsubAddr := expectRequest(t, peer, "unsubscribe", token)
	send(t, peer, unsubAddr, `{"type":"unsubscribed"}`)
	ui.expectState(t, notificationclient.Unsubscribed)
	keys <- 's'
	subAddr := expectRequest(t, peer, "subscribe", token)
	send(t, peer, subAddr, `{"type":"subscribed"}`)
	ui.expectState(t, notificationclient.Subscribed)
	unblock()

	send(t, peer, subAddr, `{"type":"new_chapter","manga_id":"new","title":"New Subscription Alert","chapter":8}`)
	got := ui.expectRow(t, "New Subscription Alert", 8)
	if strings.Contains(got, "Old Subscription Alert") {
		t.Fatal("queued alert from the old subscription was displayed")
	}
}

func TestF5ShowsUDPTokenRejection(t *testing.T) {
	peer := loopback(t)
	ui := startTerminal(t, peer.LocalAddr().String())
	token := ui.login(t, "alice")
	ui.key(tcell.KeyF5, 0)
	ui.expectText(t, "Not subscribed.")
	ui.key(tcell.KeyRune, 's')
	from := expectRequest(t, peer, "subscribe", token)
	send(t, peer, from, `{"type":"error","message":"invalid token"}`)
	ui.expectText(t, "UDP token rejected. Log in again.")
}

// listenerLog captures the real server's ephemeral address for the UI tests.
type listenerLog chan string

func (l listenerLog) Write(data []byte) (int, error) {
	var event struct {
		Message string `json:"msg"`
		Addr    string `json:"addr"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return 0, err
	}
	if event.Message == "udp notifications listening" {
		l <- event.Addr
	}
	return len(data), nil
}

// TestF5MultipleTerminalsReceiveOnlyWhileSubscribed uses the K01 UDP listener.
func TestF5MultipleTerminalsReceiveOnlyWhileSubscribed(t *testing.T) {
	ready := make(listenerLog, 1)
	tokens := identityinfra.NewTokenService([]byte(testKey), time.Hour)
	server := transport.NewUDPServer("127.0.0.1:0", tokens, slog.New(slog.NewJSONHandler(ready, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(wait):
			t.Error("UDP server did not stop")
		}
	})
	var addr string
	select {
	case addr = <-ready:
	case <-time.After(wait):
		t.Fatal("UDP server never reported its bound address")
	}
	a, b, c := startTerminal(t, addr), startTerminal(t, addr), startTerminal(t, addr)
	for i, ui := range []*terminal{a, b, c} {
		ui.login(t, "alice")
		ui.key(tcell.KeyF5, 0)
		ui.expectText(t, "Not subscribed.")
		if i < 2 {
			ui.key(tcell.KeyRune, 's')
			ui.expectText(t, "Subscription acknowledged.")
		}
	}
	release := catalogdomain.ChapterReleased{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}
	if err := server.NotifyChapterReleased(t.Context(), release); err != nil {
		t.Fatal(err)
	}
	a.expectRow(t, "One Piece", 1101)
	b.expectRow(t, "One Piece", 1101)
	// C never subscribed: only the status line speaks, the table is empty.
	if got := c.expectText(t, "Not subscribed. Press S to subscribe."); strings.Contains(got, "One Piece") || strings.Contains(got, "No new chapters yet.") {
		t.Fatalf("unsubscribed terminal shows a row or the empty-table line: %s", got)
	}

	a.key(tcell.KeyRune, 'u')
	a.expectText(t, "✓ Unsubscribed.")
	release.TotalChapters = 1102
	if err := server.NotifyChapterReleased(t.Context(), release); err != nil {
		t.Fatal(err)
	}
	b.expectRow(t, "One Piece", 1102)
	deadline := time.NewTimer(150 * time.Millisecond)
	defer deadline.Stop()
	check := time.NewTicker(10 * time.Millisecond)
	defer check.Stop()
	for {
		select {
		case <-check.C:
			if rowPattern("One Piece", 1102).MatchString(a.rendered(t)) || regexp.MustCompile(`One Piece +110`).MatchString(c.rendered(t)) {
				t.Fatal("an unsubscribed terminal displayed a release")
			}
		case <-deadline.C:
			return
		}
	}
}

func TestF5UnsubscribeWithEmptyListKeepsTheHint(t *testing.T) {
	peer := loopback(t)
	ui := startTerminal(t, peer.LocalAddr().String())
	token := ui.login(t, "alice")
	ui.key(tcell.KeyF5, 0)
	ui.expectText(t, "Not subscribed. Press S to subscribe.")
	ui.key(tcell.KeyRune, 's')
	from := expectRequest(t, peer, "subscribe", token)
	send(t, peer, from, `{"type":"subscribed"}`)
	ui.expectText(t, "Subscription acknowledged.")
	ui.key(tcell.KeyRune, 'u')
	expectRequest(t, peer, "unsubscribe", token)
	send(t, peer, from, `{"type":"unsubscribed"}`)
	got := ui.expectText(t, "✓ Unsubscribed.")
	if !strings.Contains(got, "Not subscribed. Press S to subscribe.") {
		t.Fatalf("empty list says nothing after unsubscribing: %s", got)
	}
	if header, hint, status, help := ui.lineOf(t, "Received"), ui.lineOf(t, "Not subscribed"), ui.lineOf(t, "✓ Unsubscribed."), ui.lineOf(t, "S Subscribe"); hint != header+1 || status != help-1 {
		t.Fatalf("header %d, hint %d, status %d, help %d", header, hint, status, help)
	}
}
