// PLACEHOLDER: replace with the real Discussion screen (owner Khoi Nguyen).
// Keep New(env) and the screen name; see docs/CONTRACTS.md, "TUI".

// Package discussion is the Discussion screen: WebSocket room chat (F05).
package discussion

import (
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
)

// Name is the page name registered with the shell.
const Name = "Discussion"

type screen struct {
	root *tview.TextView
}

// New builds the screen.
func New(_ *tui.Env) tui.Screen {
	tv := tview.NewTextView().SetText("Discussion: not implemented yet.\n\nPress Esc for the menu.")
	tv.SetBorder(true).SetTitle(" Discussion ")
	return &screen{root: tv}
}

func (s *screen) Name() string          { return Name }
func (s *screen) Root() tview.Primitive { return s.root }
func (s *screen) OnShow()               {}
