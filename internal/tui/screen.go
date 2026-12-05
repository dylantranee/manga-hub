package tui

import "github.com/rivo/tview"

// Screen is one page of the TUI. Every screen implements it and is registered
// with the shell, which shows Root() and calls OnShow() when navigated to.
type Screen interface {
	// Name is the unique page name used for navigation.
	Name() string
	// Root is the primitive the shell displays for this screen.
	Root() tview.Primitive
	// OnShow runs on the UI goroutine each time the screen becomes visible.
	OnShow()
}
