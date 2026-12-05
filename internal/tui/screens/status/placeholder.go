// PLACEHOLDER: replace with the real Connection Status screen (owner Khoi Nguyen).
// Keep New(env) and the screen name; see docs/CONTRACTS.md, "TUI".

// Package status is the Connection Status screen: connection state and help.
package status

import (
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
)

// Name is the page name registered with the shell.
const Name = "Connection Status"

type screen struct {
	root *tview.TextView
}

// New builds the screen.
func New(_ *tui.Env) tui.Screen {
	tv := tview.NewTextView().SetText("Connection Status: not implemented yet.\n\nPress Esc for the menu.")
	tv.SetBorder(true).SetTitle(" Connection Status ")
	return &screen{root: tv}
}

func (s *screen) Name() string          { return Name }
func (s *screen) Root() tview.Primitive { return s.root }
func (s *screen) OnShow()               {}
