package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Screen names. Partner screens register under the last three so the global
// shortcuts reach them.
const (
	ScreenLogin         = "login"
	ScreenBrowser       = "browser"
	ScreenDetails       = "details"
	ScreenLibrary       = "library"
	ScreenDiscussion    = "discussion"
	ScreenNotifications = "notifications"
	ScreenStatus        = "status"
)

// ErrUnknownScreen is returned by Show for a name nobody registered.
var ErrUnknownScreen = errors.New("unknown screen")

// Navigator switches screens. Screens take it to move to another screen.
type Navigator interface {
	Show(name string) error
}

// Shortcut is a global key that opens Screen, or runs Action when set (for
// example Logout).
type Shortcut struct {
	Key    tcell.Key
	Label  string
	Screen string
	Action func()
}

// Shell is the page registry: it shows one registered Screen at a time, runs
// its OnShow, and routes global shortcut keys. A status line and a footer
// listing the shortcuts that work now sit under the screens. Use it only on the UI
// goroutine.
type Shell struct {
	// Allowed gates the shortcuts, for example until the user has logged
	// in. Nil allows them always.
	Allowed func() bool

	pages     *tview.Pages
	status    *tview.TextView
	footer    *tview.TextView
	root      *tview.Flex
	screens   map[string]Screen
	current   string
	shortcuts []Shortcut
	focus     func(tview.Primitive)
}

// NewShell returns a shell with the given shortcuts. focus, normally
// app.SetFocus, moves keyboard focus to a screen when it is shown; it may be
// nil.
func NewShell(shortcuts []Shortcut, focus func(tview.Primitive)) *Shell {
	s := &Shell{
		pages:     tview.NewPages(),
		status:    tview.NewTextView().SetDynamicColors(true),
		screens:   map[string]Screen{},
		shortcuts: shortcuts,
		focus:     focus,
	}
	s.footer = tview.NewTextView().SetDynamicColors(true)
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.pages, 0, 1, true).
		AddItem(s.status, 1, 0, false).
		AddItem(s.footer, 1, 0, false)
	s.SetStatus("")
	s.renderFooter()
	return s
}

// renderFooter lists the shortcuts once Allowed reports true (after login).
// Before that none of them work, so the footer takes no row; the Login
// screen's own help line names Ctrl+C.
func (s *Shell) renderFooter() {
	if s.Allowed != nil && !s.Allowed() {
		s.footer.SetText("")
		s.root.ResizeItem(s.footer, 0, 0)
		return
	}
	var help []string
	for _, sc := range s.shortcuts {
		help = append(help, fmt.Sprintf("[yellow]%s[-] %s", tcell.KeyNames[sc.Key], sc.Label))
	}
	help = append(help, "[yellow]Ctrl+C[-] Quit")
	s.footer.SetText(strings.Join(help, "  "))
	s.root.ResizeItem(s.footer, 1, 0)
}

// Root is the shell's primitive; set it as the application root.
func (s *Shell) Root() tview.Primitive { return s.root }

// Register adds a screen. Names must be unique.
func (s *Shell) Register(sc Screen) error {
	name := sc.Name()
	if _, ok := s.screens[name]; ok {
		return fmt.Errorf("screen %q already registered", name)
	}
	s.screens[name] = sc
	s.pages.AddPage(name, sc.Root(), true, false)
	return nil
}

// Show switches to the named screen and runs its OnShow. An unknown name
// returns ErrUnknownScreen and keeps the current screen.
func (s *Shell) Show(name string) error {
	sc, ok := s.screens[name]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownScreen, name)
	}
	s.current = name
	s.SetStatus("")
	s.renderFooter()
	s.pages.SwitchToPage(name)
	if s.focus != nil {
		s.focus(sc.Root())
	}
	sc.OnShow()
	return nil
}

// Current returns the shown screen's name, or "" before the first Show.
func (s *Shell) Current() string { return s.current }

// SetStatus shows msg in the status line under the screens. An empty msg
// hides the line so it leaves no blank row.
func (s *Shell) SetStatus(msg string) {
	s.status.SetText(msg)
	height := 0
	if msg != "" {
		height = 1
	}
	s.root.ResizeItem(s.status, height, 0)
}

// HandleKey handles global shortcuts; pass it to app.SetInputCapture. It
// consumes a shortcut key (returns nil) and passes every other key through.
func (s *Shell) HandleKey(ev *tcell.EventKey) *tcell.EventKey {
	for _, sc := range s.shortcuts {
		if ev.Key() != sc.Key {
			continue
		}
		// Before login the shortcuts are not listed, so pressing one does
		// nothing and says nothing.
		if s.Allowed != nil && !s.Allowed() {
			return nil
		}
		if sc.Action != nil {
			sc.Action()
			return nil
		}
		if err := s.Show(sc.Screen); errors.Is(err, ErrUnknownScreen) {
			s.SetStatus(sc.Label + ": not available yet.")
		}
		return nil
	}
	return ev
}
