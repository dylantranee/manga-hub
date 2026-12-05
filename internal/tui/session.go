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

// LoginEvent is passed to OnLogin hooks. Gen identifies this login: pass it
// to SetSyncState so a client from an earlier login cannot overwrite state.
type LoginEvent struct {
	Token string
	User  User
	Gen   uint64
}

// Session is the state screens share: the login token and user, and the TCP
// progress-sync connection (session ID and state). It is safe from any
// goroutine. It implements api.Credentials.
//
// Login and Logout hooks run in call order on a session goroutine, never on
// the caller's, and never while the session lock is held. Use them to start
// and stop network clients (TCP sync, UDP notifications, WebSocket).
type Session struct {
	// Guard, if set, recovers panics in hooks.
	Guard *Guard

	// notifyMu serializes watcher calls so each watcher sees states in
	// order, including the initial one from WatchSync. Not held with mu.
	notifyMu sync.Mutex

	mu        sync.Mutex
	token     string
	user      User
	gen       uint64
	syncState syncclient.State
	watchers  []func(syncclient.State)
	onLogin   []func(LoginEvent)
	onLogout  []func()

	hookMu   sync.Mutex
	hooks    []func()
	draining bool
}

// NewSession returns an empty (logged-out) session.
func NewSession() *Session { return &Session{} }

// OnLogin registers f to run after every Login.
func (s *Session) OnLogin(f func(LoginEvent)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLogin = append(s.onLogin, f)
}

// OnLogout registers f to run after every Logout of a logged-in session.
func (s *Session) OnLogout(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLogout = append(s.onLogout, f)
}

// Login records a successful login, starts a new generation and queues the
// OnLogin hooks. A previous login is replaced (its Logout hooks run first).
func (s *Session) Login(token string, u User) LoginEvent {
	s.Logout()
	s.mu.Lock()
	s.gen++
	s.token, s.user = token, u
	s.syncState = syncclient.State{}
	ev := LoginEvent{Token: token, User: u, Gen: s.gen}
	hooks := slices.Clone(s.onLogin)
	s.mu.Unlock()
	s.queue(func() {
		for _, f := range hooks {
			f(ev)
		}
	})
	return ev
}

// Logout clears the token, user and sync state, starts a new generation (so
// late reports from the old sync client are ignored) and queues the OnLogout
// hooks. It does nothing when already logged out.
func (s *Session) Logout() {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.mu.Lock()
	if s.token == "" {
		s.mu.Unlock()
		return
	}
	s.gen++
	s.token, s.user = "", User{}
	s.syncState = syncclient.State{}
	hooks := slices.Clone(s.onLogout)
	watchers := slices.Clone(s.watchers)
	s.mu.Unlock()
	for _, f := range watchers {
		f(syncclient.State{})
	}
	s.queue(func() {
		for _, f := range hooks {
			f()
		}
	})
}

// Generation identifies the current login; it changes on every Login and
// Logout.
func (s *Session) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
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

// SetSyncState records a sync state change from the client started for
// login gen and tells every watcher. A report from an earlier generation
// (a replaced or logged-out client) is ignored.
func (s *Session) SetSyncState(gen uint64, st syncclient.State) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.mu.Lock()
	if gen != s.gen {
		s.mu.Unlock()
		return
	}
	s.syncState = st
	watchers := slices.Clone(s.watchers)
	s.mu.Unlock()
	for _, f := range watchers {
		f(st)
	}
}

// WatchSync calls f once with the current sync state, then with every later
// change, for example for the Connection Status screen. Later calls run on a
// network goroutine: f must hand widget updates to Dispatcher.Dispatch,
// and must not call SetSyncState, Logout or WatchSync itself.
func (s *Session) WatchSync(f func(syncclient.State)) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.mu.Lock()
	s.watchers = append(s.watchers, f)
	cur := s.syncState
	s.mu.Unlock()
	f(cur)
}

// queue runs f after earlier queued hooks, on a hook goroutine.
func (s *Session) queue(f func()) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.hooks = append(s.hooks, f)
	if !s.draining {
		s.draining = true
		go s.drain()
	}
}

func (s *Session) drain() {
	for {
		s.hookMu.Lock()
		if len(s.hooks) == 0 {
			s.draining = false
			s.hookMu.Unlock()
			return
		}
		f := s.hooks[0]
		s.hooks[0] = nil
		s.hooks = s.hooks[1:]
		s.hookMu.Unlock()
		s.Guard.Run(f)
	}
}
