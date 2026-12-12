// Package notificationstui presents chapter notifications in the TUI.
package notificationstui

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
)

const historyLimit = 100

// loginClient owns the UDP worker for one login generation.
type loginClient struct {
	gen    uint64
	client *notificationclient.Client
	cancel context.CancelFunc
	done   chan struct{}
}

// Screen shows subscription feedback and chapter alerts for the current login.
type Screen struct {
	dispatch tui.Dispatcher
	session  *tui.Session
	addr     string
	log      *slog.Logger
	guard    *tui.Guard

	mu     sync.Mutex
	active *loginClient
	closed bool

	root       *tview.Flex
	status     *tview.TextView
	table      *tview.Table
	displayGen uint64
	history    []received
	// lastStatus and unsubscribed tell a confirmed unsubscribe ("✓
	// Unsubscribed.") apart from never having subscribed. UI goroutine only.
	lastStatus   notificationclient.Status
	unsubscribed bool
	// statusText is the current status sentence (with color tags). While
	// the history is empty it is drawn under the table headers; otherwise
	// on the status line below the rows.
	statusText string
}

// received is a chapter alert with the local time it reached the screen.
type received struct {
	event notificationclient.Event
	at    time.Time
}

// New builds the F5 screen and attaches its worker to the session hooks.
func New(dispatch tui.Dispatcher, session *tui.Session, addr string, log *slog.Logger, guard *tui.Guard) *Screen {
	s := &Screen{
		dispatch: dispatch,
		session:  session,
		addr:     addr,
		log:      log,
		guard:    guard,
		status:   tview.NewTextView().SetDynamicColors(true),
		table:    tview.NewTable().SetFixed(1, 0),
	}
	// No box of its own inside the Notifications frame; the yellow column
	// headers mark the table, as on the Library screen.
	help := tview.NewTextView().SetDynamicColors(true).
		SetText("[yellow]S[-] Subscribe   [yellow]U[-] Unsubscribe   [yellow]↑/↓[-] Move")
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.table, 0, 1, true).
		AddItem(s.status, 1, 0, false).
		AddItem(help, 1, 0, false)
	s.root.SetBorder(true).SetTitle(" Notifications ")
	s.root.SetInputCapture(s.handleKey)
	s.renderHistory()
	session.OnLogin(s.onLogin)
	session.OnLogout(s.stop)
	return s
}

// Name returns the screen's F5 registration name.
func (s *Screen) Name() string { return tui.ScreenNotifications }

// Root returns the screen's layout.
func (s *Screen) Root() tview.Primitive { return s.root }

// OnShow refreshes the screen from the current login and subscription.
func (s *Screen) OnShow() { s.renderState() }

// UDPState returns a snapshot for the current login. It is safe across goroutines.
func (s *Screen) UDPState() notificationclient.State {
	if current := s.current(); current != nil {
		return current.client.State()
	}
	return notificationclient.State{Status: notificationclient.Inactive}
}

// Close stops notifications when the application exits.
func (s *Screen) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
}

func (s *Screen) current() *loginClient {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active == nil || s.active.gen != s.session.Generation() {
		return nil
	}
	return s.active
}

func (s *Screen) onLogin(ev tui.LoginEvent) {
	ctx, cancel := context.WithCancel(context.Background())
	client := notificationclient.New(s.addr, ev.Token)
	run := &loginClient{gen: ev.Gen, client: client, cancel: cancel, done: make(chan struct{})}
	client.OnState = func() { s.dispatchFor(run, s.renderState) }
	client.OnEvent = func(ev notificationclient.Event) {
		s.dispatchFor(run, func() {
			state := client.State()
			if state.Receives() && state.Revision == ev.Revision {
				s.addEvent(ev)
			}
		})
	}

	s.mu.Lock()
	if s.closed || ev.Gen != s.session.Generation() {
		s.mu.Unlock()
		cancel()
		return
	}
	s.active = run
	s.mu.Unlock()
	s.guard.Go(func() {
		defer close(run.done)
		client.Run(ctx, s.guard.Go)
	})
	s.dispatchFor(run, s.renderState)
}

// dispatchFor checks the generation again after the callback reaches the UI.
func (s *Screen) dispatchFor(run *loginClient, f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active != run || run.gen != s.session.Generation() {
		return
	}
	s.dispatch.Dispatch(func() {
		if s.current() == run {
			f()
		}
	})
}

// stop waits briefly for socket cleanup off the UI goroutine.
func (s *Screen) stop() {
	s.mu.Lock()
	run := s.active
	s.mu.Unlock()
	if run == nil {
		return
	}
	run.cancel()
	select {
	case <-run.done:
	case <-time.After(500 * time.Millisecond):
		s.log.Warn("udp notification client still stopping")
	}
	s.mu.Lock()
	if s.active == run {
		s.active = nil
	}
	s.mu.Unlock()
}

func (s *Screen) handleKey(ev *tcell.EventKey) *tcell.EventKey {
	if ev.Key() != tcell.KeyRune {
		return ev
	}
	switch ev.Rune() {
	case 's', 'S':
		if run := s.current(); run != nil {
			run.client.Subscribe()
		}
	case 'u', 'U':
		if run := s.current(); run != nil {
			run.client.Unsubscribe()
		}
	default:
		return ev
	}
	s.renderState()
	return nil
}

// syncGeneration clears history as soon as a new login becomes visible.
func (s *Screen) syncGeneration() {
	gen := s.session.Generation()
	if gen != s.displayGen {
		s.displayGen = gen
		s.history = nil
		s.lastStatus, s.unsubscribed = notificationclient.Unsubscribed, false
		s.renderHistory()
	}
}

func (s *Screen) renderState() {
	s.syncGeneration()
	state := s.UDPState()
	if state.Err != "" {
		s.statusText = "[red]" + tview.Escape(state.Err) + "[-]"
		s.renderHistory()
		return
	}
	// A redraw can skip the brief Unsubscribing state, so leaving Subscribed
	// for Unsubscribed also counts as a confirmed unsubscribe.
	switch {
	case state.Status != notificationclient.Unsubscribed:
		s.unsubscribed = false
	case s.lastStatus == notificationclient.Unsubscribing || s.lastStatus == notificationclient.Subscribed:
		s.unsubscribed = true
	}
	s.lastStatus = state.Status
	var text string
	switch state.Status {
	case notificationclient.Unsubscribed:
		text = "Not subscribed. Press S to subscribe."
		if s.unsubscribed {
			text = "[green]✓ Unsubscribed.[-]"
		}
	case notificationclient.Subscribing:
		text = "Subscribing… waiting for UDP acknowledgement."
	case notificationclient.Subscribed:
		// Green with a check, like other confirmed changes in the TUI.
		text = "[green]✓ Subscription acknowledged.[-]"
	case notificationclient.Unsubscribing:
		text = "Unsubscribing… waiting for UDP acknowledgement."
	default:
		text = "UDP inactive."
		if s.session.LoggedIn() {
			text = "Preparing UDP session…"
		}
	}
	s.statusText = text
	s.renderHistory()
}

func (s *Screen) addEvent(ev notificationclient.Event) {
	s.syncGeneration()
	if len(s.history) == historyLimit {
		copy(s.history, s.history[1:])
		s.history = s.history[:historyLimit-1]
	}
	s.history = append(s.history, received{event: ev, at: time.Now()})
	s.renderHistory()
}

// historyColumns are the table's columns. Chapter and Received have fixed
// widths so the headers stay put; Title takes the spare width.
var historyColumns = []struct {
	header string
	width  int
	right  bool // right-aligned, header included
}{
	{"Title", 0, false},
	{"Chapter", 7, true},
	{"Received", 8, false},
}

// historyCell formats text for column c: padded to the column's width and
// preceded by a gap, except for Title.
func historyCell(c int, text string) *tview.TableCell {
	col := historyColumns[c]
	switch {
	case c == 0:
		return tview.NewTableCell(text).SetExpansion(1)
	case col.right:
		return tview.NewTableCell(fmt.Sprintf("  %*s", col.width, text))
	default:
		return tview.NewTableCell(fmt.Sprintf("  %-*s", col.width, text))
	}
}

// renderHistory lists alerts newest first.
func (s *Screen) renderHistory() {
	row, _ := s.table.GetSelection()
	s.table.Clear()
	for c, col := range historyColumns {
		s.table.SetCell(0, c, historyCell(c, col.header).SetTextColor(tcell.ColorYellow).SetSelectable(false))
	}
	if len(s.history) == 0 {
		// An empty list shows the status under its headers, then, once
		// subscribed, that nothing has arrived yet. The status line below
		// stays hidden so the sentence appears once.
		s.status.SetText("")
		s.root.ResizeItem(s.status, 0, 0)
		s.table.SetCell(2, 0, tview.NewTableCell(s.statusText).SetSelectable(false))
		if s.lastStatus == notificationclient.Subscribed {
			s.table.SetCell(3, 0, tview.NewTableCell("No new chapters yet.").SetSelectable(false))
		}
		// tview loops forever moving the selection when no row is
		// selectable, so an empty table is not selectable at all.
		s.table.SetSelectable(false, false)
		return
	}
	for i := len(s.history) - 1; i >= 0; i-- {
		r := len(s.history) - i
		item := s.history[i]
		title := strings.TrimSpace(item.event.Title)
		if title == "" {
			title = item.event.MangaID
		}
		title = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(title)
		values := []string{tview.Escape(title), strconv.Itoa(item.event.Chapter), item.at.Format("15:04:05")}
		for c, v := range values {
			s.table.SetCell(r, c, historyCell(c, v))
		}
	}
	s.table.SetSelectable(true, false)
	s.table.Select(min(max(row, 1), len(s.history)), 0)
	s.status.SetText(s.statusText)
	s.root.ResizeItem(s.status, 1, 0)
}
