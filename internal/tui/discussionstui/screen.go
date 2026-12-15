// Package discussionstui provides the F4 live discussion screen.
package discussionstui

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
)

// Deps contains the existing TUI services used by the Discussion screen.
type Deps struct {
	API      *api.Client
	Session  *tui.Session
	Dispatch tui.Dispatcher
	Guard    *tui.Guard
	Log      *slog.Logger
	Focus    func(tview.Primitive)
	Expired  func()
	WSURL    string
}

type loginRun struct {
	gen    uint64
	ctx    context.Context
	cancel context.CancelFunc
	client *discussionclient.Client
	redraw atomic.Bool
}

// Screen is the keyboard-driven room picker and live discussion view.
type Screen struct {
	deps Deps

	// mu protects worker admission and the login currently visible to State
	// callers. Close stops admission before it waits for the workers.
	mu      sync.Mutex
	closed  bool
	active  *loginRun
	workers sync.WaitGroup

	// Everything below is owned by the UI goroutine.
	root      *tview.Flex
	rooms     *tview.Table
	query     *tview.InputField
	catalog   *tview.TextView
	room      *tview.TextView
	history   *tview.TextView
	draft     *tview.InputField
	chat      *tview.Flex
	feedback  *tview.TextView
	focusable []tview.Primitive

	rows         map[int]roomChoice
	titles       map[string]string
	querySeq     uint64
	cancelSearch context.CancelFunc
	loaded       bool
	resetting    bool

	viewRun   *loginRun
	roomGen   uint64
	follow    bool
	localErr  string
	rendered  string
	focusLast tview.Primitive
	// joined is the room marked in the list; joinFocus is the RoomGen whose
	// confirmed join already moved focus to the message box.
	joined    string
	joinFocus uint64
	// listFocused is true while the room list has the cursor.
	listFocused bool
}

// New creates the widgets and connects their worker lifetime to login hooks.
func New(deps Deps) *Screen {
	s := &Screen{deps: deps, follow: true}
	s.build()
	s.resetView(nil)
	deps.Session.OnLogin(s.onLogin)
	deps.Session.OnLogout(s.onLogout)
	return s
}

// Name identifies Discussion to the existing application shell.
func (s *Screen) Name() string { return tui.ScreenDiscussion }

// Root is the two-panel layout registered with the shell.
func (s *Screen) Root() tview.Primitive { return s.root }

// OnShow restores keyboard focus and starts the first catalog search.
func (s *Screen) OnShow() {
	run := s.current()
	s.showRun(run)
	s.loadCatalog(run)
	s.focus(s.focusLast)
}

// WSState reports the current login's connection status from any goroutine.
// The result is a value copy and is safe for the future Connection Status view.
func (s *Screen) WSState() discussionclient.State {
	if run := s.current(); run != nil {
		return run.client.State()
	}
	return discussionclient.State{Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom}
}

// Close cancels the active login and waits for workers. Workers never wait
// for a dispatched redraw, so this also works after the TUI loop has stopped.
func (s *Screen) Close() {
	s.mu.Lock()
	s.closed = true
	run := s.active
	s.active = nil
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
	s.workers.Wait()
}

func (s *Screen) onLogin(ev tui.LoginEvent) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &loginRun{gen: ev.Gen, ctx: ctx, cancel: cancel}
	run.client = discussionclient.New(s.deps.WSURL, ev.Token, ev.User.Username)
	run.client.OnChange = func() { s.schedule(run) }

	s.mu.Lock()
	if s.closed || ev.Gen != s.deps.Session.Generation() {
		s.mu.Unlock()
		cancel()
		return
	}
	previous := s.active
	s.active = run
	s.workers.Add(1)
	s.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	s.deps.Guard.Go(func() {
		defer s.workers.Done()
		run.client.Run(ctx, s.deps.Guard.Go)
	})
}

func (s *Screen) onLogout() {
	s.mu.Lock()
	run := s.active
	s.active = nil
	closed := s.closed
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
	if !closed {
		s.deps.Dispatch.Dispatch(func() {
			if s.current() == nil {
				s.showRun(nil)
			}
		})
	}
}

func (s *Screen) current() *loginRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active == nil || s.active.gen != s.deps.Session.Generation() {
		return nil
	}
	return s.active
}

// schedule clears the flag before reading a snapshot. A concurrent event is
// then either in that snapshot or schedules a later redraw. The callback
// checks the login again because it may have waited while the user logged out.
func (s *Screen) schedule(run *loginRun) {
	if s.current() != run || !run.redraw.CompareAndSwap(false, true) {
		return
	}
	s.deps.Dispatch.Dispatch(func() {
		run.redraw.Store(false)
		if s.current() == run {
			// A 401 at the handshake ends the login like any other
			// authenticated call (CONTRACTS.md).
			if run.client.State().Connection == discussionclient.AuthFailed && s.deps.Expired != nil {
				s.deps.Expired()
				return
			}
			s.showRun(run)
			if s.root.HasFocus() {
				s.loadCatalog(run)
			}
		}
	})
}

func (s *Screen) showRun(run *loginRun) {
	if s.viewRun != run {
		s.resetView(run)
	}
	snap := discussionclient.Snapshot{State: discussionclient.State{
		Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom,
	}}
	if run != nil {
		snap = run.client.Snapshot()
	}
	if s.roomGen != snap.State.RoomGen {
		s.roomGen = snap.State.RoomGen
		s.draft.SetText("")
		s.localErr = ""
		s.follow = true
	}
	s.render(snap)
}

func (s *Screen) resetView(run *loginRun) {
	s.cancelCatalogSearch()
	s.viewRun = run
	s.roomGen = 0
	s.joined, s.joinFocus = "", 0
	s.loaded = false
	s.localErr = ""
	s.follow = true
	s.focusLast = s.rooms
	s.resetting = true
	s.query.SetText("")
	s.resetting = false
	s.draft.SetText("")
	s.catalog.SetText("")
	s.titles = make(map[string]string)
	s.renderRooms(nil, false)
	s.render(discussionclient.Snapshot{State: discussionclient.State{
		Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom,
	}})
}

func (s *Screen) focus(p tview.Primitive) {
	s.focusLast = p
	s.deps.Focus(p)
}

func (s *Screen) perform(operation func(*discussionclient.Client) error, clearDraft bool) {
	run := s.current()
	if run == nil {
		return
	}
	// Synchronize the view before acting if the worker has already changed
	// rooms or disconnected but its delayed redraw has not run yet.
	s.showRun(run)
	err := operation(run.client)
	if err == nil && clearDraft {
		s.draft.SetText("")
	}
	s.showRun(run)
	if err != nil {
		s.localErr = err.Error()
	} else {
		s.localErr = ""
	}
	s.renderFeedback(run.client.State())
}

func (s *Screen) handleKey(ev *tcell.EventKey) *tcell.EventKey {
	switch ev.Key() {
	case tcell.KeyTab, tcell.KeyBacktab:
		delta := 1
		if ev.Key() == tcell.KeyBacktab {
			delta = -1
		}
		for i, widget := range s.focusable {
			if widget.HasFocus() {
				n := len(s.focusable)
				next := s.focusable[(i+delta+n)%n]
				// The hidden message box is skipped until a room is joined.
				if next == s.draft && s.joined == "" {
					next = s.focusable[(i+2*delta+2*n)%n]
				}
				s.focus(next)
				return nil
			}
		}
		s.focus(s.rooms)
		return nil
	case tcell.KeyCtrlL:
		s.perform((*discussionclient.Client).Leave, false)
		return nil
	case tcell.KeyPgUp, tcell.KeyPgDn:
		s.follow = false
		s.history.InputHandler()(ev, s.deps.Focus)
		return nil
	case tcell.KeyUp, tcell.KeyHome, tcell.KeyCtrlB, tcell.KeyCtrlF:
		if s.history.HasFocus() {
			s.follow = false
		}
	case tcell.KeyEnd:
		if s.history.HasFocus() {
			s.follow = true
			s.history.ScrollToEnd()
			return nil
		}
	case tcell.KeyRune:
		if s.history.HasFocus() {
			switch ev.Rune() {
			case 'g', 'k':
				s.follow = false
			case 'G':
				s.follow = true
			}
		}
	}
	return ev
}
