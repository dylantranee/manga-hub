// Package statusstui presents local connection and subscription state on F6.
//
// Owner: Khoi Nguyen.
package statusstui

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
)

// Deps supplies the existing session and thread-safe local snapshot readers.
// Session, Dispatch and both readers are required. The readers must return
// promptly. Guard may be nil, following the shared Guard convention.
// TCPAddr, UDPAddr and WSURL are the backend addresses from config, shown in
// the Server column.
type Deps struct {
	Session  *tui.Session
	Dispatch tui.Dispatcher
	Guard    *tui.Guard
	UDPState func() notificationclient.State
	WSState  func() discussionclient.State
	TCPAddr  string
	UDPAddr  string
	WSURL    string
}

// Screen displays the current login's protocol state and owns one refresh worker.
type Screen struct {
	deps   Deps
	cancel context.CancelFunc
	done   chan struct{}

	// mu also serializes Close with widget updates. Snapshot readers and
	// Dispatch run outside it, and the worker never waits for a UI callback.
	mu      sync.Mutex
	visible bool
	closed  bool
	pending bool
	shown   display

	// Widgets and layout state belong to the UI goroutine.
	root    *tview.Flex
	table   *tview.Table
	servers [3]string
	widths  [4]int // Protocol, Feature, Server, Status; Details takes the rest
}

// New builds the screen and starts its guarded 500 ms local refresh worker.
func New(deps Deps) *Screen {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Screen{deps: deps, cancel: cancel, done: make(chan struct{})}
	ws := strings.TrimPrefix(strings.TrimPrefix(deps.WSURL, "ws://"), "wss://")
	s.servers = [3]string{deps.TCPAddr, deps.UDPAddr, ws}
	// The Server column fits the longest address, fixed for this run.
	s.widths = [4]int{9, 13, len("Server"), len("Authentication failed")}
	for _, server := range s.servers {
		s.widths[2] = max(s.widths[2], utf8.RuneCountInString(server))
	}
	s.build()
	deps.Guard.Go(func() {
		defer close(s.done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.refresh()
			}
		}
	})
	return s
}

// Name identifies the screen to the shell's existing F6 shortcut.
func (s *Screen) Name() string { return tui.ScreenStatus }

// Root returns the frame that retains focus while F6 is visible.
func (s *Screen) Root() tview.Primitive { return s.root }

// OnShow renders a fresh snapshot immediately on the UI goroutine. A read
// that crosses a login change is retried, so a live session is not shown as
// logged out. Only when the login keeps changing does it fall back to the
// logged-out state, which never mixes values from two logins.
func (s *Screen) OnShow() {
	var next display
	ok := false
	for range 3 {
		if next, ok = s.snapshot(); ok {
			break
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if !ok || next.gen != s.deps.Session.Generation() {
		next = displayState(s.deps.Session.Generation(), false, sources{})
	}
	s.render(next)
}

// Close stops the worker, including after the UI loop has stopped. Repeated
// calls wait for the same cleanup and queued callbacks become harmless.
func (s *Screen) Close() {
	s.mu.Lock()
	s.closed, s.visible, s.pending = true, false, false
	s.mu.Unlock()
	s.cancel()
	<-s.done
}

func (s *Screen) snapshot() (display, bool) {
	gen := s.deps.Session.Generation()
	loggedIn := s.deps.Session.LoggedIn()
	var state sources
	if loggedIn {
		state.tcp = s.deps.Session.SyncState()
		state.udp = s.deps.UDPState()
		state.ws = s.deps.WSState()
	}
	return displayState(gen, loggedIn, state), gen == s.deps.Session.Generation()
}

func (s *Screen) refresh() {
	s.mu.Lock()
	ready := s.visible && !s.closed && !s.pending
	s.mu.Unlock()
	if !ready {
		return
	}
	next, ok := s.snapshot()
	s.mu.Lock()
	if !ok || s.closed || !s.visible || s.pending || next == s.shown {
		s.mu.Unlock()
		return
	}
	s.pending = true
	s.mu.Unlock()
	s.deps.Dispatch.Dispatch(s.applyRefresh)
}

func (s *Screen) applyRefresh() {
	defer func() {
		s.mu.Lock()
		s.pending = false
		s.mu.Unlock()
	}()
	// Read again on the UI goroutine so a queued callback carries no state
	// from an earlier login or from an earlier visit to F6.
	s.mu.Lock()
	ready := s.visible && !s.closed
	s.mu.Unlock()
	if !ready {
		return
	}
	next, ok := s.snapshot()
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok && !s.closed && s.visible && next.gen == s.deps.Session.Generation() && next != s.shown {
		s.render(next)
	}
}
