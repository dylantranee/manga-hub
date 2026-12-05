package tui

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

const homePage = "home"

// Shell owns the tview application: the menu, the pages and the status bar.
type Shell struct {
	app     *tview.Application
	pages   *tview.Pages
	menu    *tview.List
	header  *tview.TextView
	status  *tview.TextView
	env     *Env
	screens []Screen
	byName  map[string]Screen
	session *Session
}

// NewShell builds an empty shell. Register screens, then call Run.
func NewShell(cfg config.Client, log *slog.Logger) *Shell {
	s := &Shell{
		app:    tview.NewApplication(),
		pages:  tview.NewPages(),
		menu:   tview.NewList(),
		header: tview.NewTextView().SetDynamicColors(true),
		status: tview.NewTextView().SetDynamicColors(true),
		byName: map[string]Screen{},
	}
	s.env = &Env{
		App:      s.app,
		Config:   cfg,
		Log:      log,
		Session:  s.currentSession,
		Navigate: s.navigate,
		Login:    s.login,
		Logout:   s.logout,
		Notify:   s.notify,
		Post:     func(f func()) { s.app.QueueUpdateDraw(f) },
	}

	s.menu.ShowSecondaryText(false).SetBorder(true).SetTitle(" MangaHub ")
	s.pages.AddPage(homePage, s.menu, true, true)
	s.refreshHeader()
	return s
}

// Env returns the environment passed to screens.
func (s *Shell) Env() *Env { return s.env }

// Register adds a screen. The first nine screens get F1 to F9.
func (s *Shell) Register(sc Screen) {
	name := sc.Name()
	if _, dup := s.byName[name]; dup || name == homePage {
		panic(fmt.Sprintf("tui: duplicate screen name %q", name))
	}
	s.byName[name] = sc
	s.screens = append(s.screens, sc)
	s.pages.AddPage(name, sc.Root(), true, false)

	var shortcut rune
	if n := len(s.screens); n <= 9 {
		shortcut = rune('0' + n)
	}
	s.menu.AddItem(name, "", shortcut, func() { s.navigate(name) })
	s.refreshHeader()
}

// Run starts the event loop and blocks until the user quits.
func (s *Shell) Run() error {
	s.menu.AddItem("Quit", "", 'q', s.app.Stop)

	layout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.header, 1, 0, false).
		AddItem(s.pages, 0, 1, true).
		AddItem(s.status, 1, 0, false)

	s.app.SetInputCapture(s.globalKeys)
	return s.app.SetRoot(layout, true).EnableMouse(true).Run()
}

func (s *Shell) globalKeys(ev *tcell.EventKey) *tcell.EventKey {
	switch k := ev.Key(); {
	case k == tcell.KeyEscape:
		s.navigate(homePage)
		return nil
	case k >= tcell.KeyF1 && k <= tcell.KeyF9:
		if i := int(k - tcell.KeyF1); i < len(s.screens) {
			s.navigate(s.screens[i].Name())
			return nil
		}
	}
	return ev
}

func (s *Shell) navigate(name string) {
	if name == homePage {
		s.pages.SwitchToPage(homePage)
		s.app.SetFocus(s.menu)
		return
	}
	sc, ok := s.byName[name]
	if !ok {
		s.notify("[red]unknown screen %q", name)
		return
	}
	s.pages.SwitchToPage(name)
	s.app.SetFocus(sc.Root())
	sc.OnShow()
}

func (s *Shell) currentSession() (Session, bool) {
	if s.session == nil {
		return Session{}, false
	}
	return *s.session, true
}

func (s *Shell) login(sess Session) {
	if s.session != nil {
		s.logout()
	}
	s.session = &sess
	for _, sc := range s.screens {
		if sa, ok := sc.(SessionAware); ok {
			sa.OnLogin(sess)
		}
	}
	s.refreshHeader()
	s.setStatus(fmt.Sprintf("[green]logged in as %s", tview.Escape(sess.Username)))
}

func (s *Shell) logout() {
	if s.session == nil {
		return
	}
	s.session = nil
	for _, sc := range s.screens {
		if sa, ok := sc.(SessionAware); ok {
			sa.OnLogout()
		}
	}
	s.refreshHeader()
	s.setStatus("logged out")
}

// notify is safe from any goroutine: it queues the update without waiting,
// so calling it from the UI goroutine cannot deadlock.
func (s *Shell) notify(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	go s.app.QueueUpdateDraw(func() { s.setStatus(msg) })
}

func (s *Shell) setStatus(msg string) { s.status.SetText(" " + msg) }

func (s *Shell) refreshHeader() {
	var keys []string
	for i, sc := range s.screens {
		if i < 9 {
			keys = append(keys, fmt.Sprintf("F%d %s", i+1, sc.Name()))
		}
	}
	user := "[yellow]not logged in"
	if s.session != nil {
		user = "[green]" + tview.Escape(s.session.Username)
	}
	s.header.SetText(fmt.Sprintf(" %s[-]  |  Esc menu  %s", user, strings.Join(keys, "  ")))
}
