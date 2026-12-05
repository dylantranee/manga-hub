package tui

import (
	"slices"
	"sync"

	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

// User is the logged-in account.
type User struct {
	ID       string
	Username string
	IsAdmin  bool
}

// Session is the state screens share: the login token and user, and the TCP
// progress-sync connection (session ID and state). It is safe from any
// goroutine. It implements api.Credentials.
type Session struct {
	mu        sync.Mutex
	token     string
	user      User
	syncState syncclient.State
	listeners []func(syncclient.State)
}

// NewSession returns an empty (logged-out) session.
func NewSession() *Session { return &Session{} }

// SetLogin records a successful login.
func (s *Session) SetLogin(token string, u User) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token, s.user = token, u
}

// LoggedIn reports whether a token is held.
func (s *Session) LoggedIn() bool { return s.Token() != "" }

// Token returns the JWT, or "" when logged out. Partner clients (UDP,
// WebSocket) authenticate with it.
func (s *Session) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// User returns the logged-in user.
func (s *Session) User() User {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.user
}

// SessionID returns the TCP progress-sync session ID while connected, else
// "". The API client sends it as X-Session-ID.
func (s *Session) SessionID() string { return s.SyncState().SessionID }

// SyncState returns the TCP progress-sync connection state.
func (s *Session) SyncState() syncclient.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncState
}

// SetSyncState records a sync state change and tells every watcher.
func (s *Session) SetSyncState(st syncclient.State) {
	s.mu.Lock()
	s.syncState = st
	ls := slices.Clone(s.listeners)
	s.mu.Unlock()
	for _, f := range ls {
		f(st)
	}
}

// WatchSync registers f to receive every later sync state change, for
// example for the Connection Status screen. f runs on a network goroutine:
// it must hand widget updates to Dispatcher.Dispatch.
func (s *Session) WatchSync(f func(syncclient.State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, f)
}
