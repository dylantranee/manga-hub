package tui

import (
	"log/slog"

	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

// Screen is one page of the TUI. Every screen registers with the Shell.
type Screen interface {
	// Name is the unique page name and the label shown in the menu.
	Name() string
	// Root is the primitive the shell displays for this screen.
	Root() tview.Primitive
	// OnShow runs on the UI goroutine each time the screen becomes visible.
	OnShow()
}

// SessionAware screens are told when a user logs in or out, for example to
// open or close their WebSocket or UDP connection. Both methods run on the UI
// goroutine: start network goroutines there, never block.
type SessionAware interface {
	OnLogin(s Session)
	OnLogout()
}

// Session is the logged-in user as returned by POST /api/auth/login.
type Session struct {
	Token    string
	UserID   string
	Username string
	IsAdmin  bool
}

// Env is what the shell gives every screen.
type Env struct {
	App    *tview.Application
	Config config.Client
	Log    *slog.Logger

	// Session returns the current user, if logged in. UI goroutine only.
	Session func() (Session, bool)
	// Navigate shows the named screen. UI goroutine only.
	Navigate func(name string)
	// Login and Logout change the session and notify SessionAware screens.
	// UI goroutine only.
	Login  func(s Session)
	Logout func()
	// Notify shows a message in the status bar. Safe from any goroutine.
	Notify func(format string, args ...any)
	// Post runs f on the UI goroutine and redraws. Use it from network
	// goroutines to touch widgets. Never call it from the UI goroutine
	// (an input handler, OnShow, OnLogin): it waits for the UI loop, which
	// would then wait on itself and deadlock.
	Post func(f func())
}
