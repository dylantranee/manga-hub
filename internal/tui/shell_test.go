package tui_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
)

// page is a minimal Screen, like a partner screen plugging into the shell.
type page struct {
	name  string
	shows int
}

func (p *page) Name() string          { return p.name }
func (p *page) Root() tview.Primitive { return tview.NewBox() }
func (p *page) OnShow()               { p.shows++ }

func register(t *testing.T, sh *tui.Shell, names ...string) map[string]*page {
	t.Helper()
	pages := map[string]*page{}
	for _, n := range names {
		p := &page{name: n}
		if err := sh.Register(p); err != nil {
			t.Fatalf("Register(%s): %v", n, err)
		}
		pages[n] = p
	}
	return pages
}

func TestShowSwitchesScreenAndRunsOnShowEachTime(t *testing.T) {
	sh := tui.NewShell(nil, nil)
	p := register(t, sh, "login", "browser")

	if err := sh.Show("browser"); err != nil {
		t.Fatalf("Show: %v", err)
	}
	if err := sh.Show("browser"); err != nil {
		t.Fatalf("Show again: %v", err)
	}

	if got := sh.Current(); got != "browser" {
		t.Fatalf("Current = %q, want browser", got)
	}
	if p["browser"].shows != 2 || p["login"].shows != 0 {
		t.Fatalf("OnShow counts: browser %d, login %d; want 2 and 0", p["browser"].shows, p["login"].shows)
	}
}

func TestShowUnknownScreenKeepsCurrent(t *testing.T) {
	sh := tui.NewShell(nil, nil)
	register(t, sh, "login")
	if err := sh.Show("login"); err != nil {
		t.Fatalf("Show: %v", err)
	}

	err := sh.Show("discussion")

	if !errors.Is(err, tui.ErrUnknownScreen) {
		t.Fatalf("err = %v, want ErrUnknownScreen", err)
	}
	if got := sh.Current(); got != "login" {
		t.Fatalf("Current = %q, want login", got)
	}
}

func TestRegisterRejectsDuplicateName(t *testing.T) {
	sh := tui.NewShell(nil, nil)
	register(t, sh, "library")

	if err := sh.Register(&page{name: "library"}); err == nil {
		t.Fatal("second Register of library: want error, got nil")
	}
}

func TestActionShortcutRunsItsActionOnlyWhenAllowed(t *testing.T) {
	allowed, loggedOut := false, 0
	sh := tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF10, Label: "Logout", Action: func() { loggedOut++ }},
	}, nil)
	sh.Allowed = func() bool { return allowed }

	sh.HandleKey(tcell.NewEventKey(tcell.KeyF10, 0, tcell.ModNone))
	allowed = true
	ev := sh.HandleKey(tcell.NewEventKey(tcell.KeyF10, 0, tcell.ModNone))

	if ev != nil {
		t.Errorf("F10 not consumed")
	}
	if loggedOut != 1 {
		t.Fatalf("action ran %d times, want 1 (only when allowed)", loggedOut)
	}
}

func TestShortcutKeysNavigateOnlyWhenAllowed(t *testing.T) {
	allowed := false
	sh := tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF2, Label: "Browser", Screen: "browser"},
		{Key: tcell.KeyF5, Label: "Notifications", Screen: "notifications"},
	}, nil)
	sh.Allowed = func() bool { return allowed }
	register(t, sh, "login", "browser")
	if err := sh.Show("login"); err != nil {
		t.Fatalf("Show: %v", err)
	}

	sh.HandleKey(tcell.NewEventKey(tcell.KeyF2, 0, tcell.ModNone))
	if got := sh.Current(); got != "login" {
		t.Fatalf("before login, F2 moved to %q; want login", got)
	}

	allowed = true
	if ev := sh.HandleKey(tcell.NewEventKey(tcell.KeyF2, 0, tcell.ModNone)); ev != nil {
		t.Errorf("F2 not consumed")
	}
	if got := sh.Current(); got != "browser" {
		t.Fatalf("after login, F2 gave %q; want browser", got)
	}

	// A shortcut for a screen nobody registered yet is consumed and keeps
	// the current screen.
	if ev := sh.HandleKey(tcell.NewEventKey(tcell.KeyF5, 0, tcell.ModNone)); ev != nil {
		t.Errorf("F5 not consumed")
	}
	if got := sh.Current(); got != "browser" {
		t.Fatalf("F5 with no notifications screen gave %q; want browser", got)
	}

	// Other keys pass through to the focused widget.
	if ev := sh.HandleKey(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone)); ev == nil {
		t.Errorf("rune key was swallowed")
	}
}

func TestFooterShowsOnlyAfterLogin(t *testing.T) {
	allowed := false
	sh := tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF2, Label: "Browser", Screen: "browser"},
		{Key: tcell.KeyF10, Label: "Logout", Action: func() {}},
	}, nil)
	sh.Allowed = func() bool { return allowed }
	register(t, sh, "login", "browser")
	footer := func() string {
		screen := tcell.NewSimulationScreen("UTF-8")
		if err := screen.Init(); err != nil {
			t.Fatal(err)
		}
		defer screen.Fini()
		screen.SetSize(80, 10)
		sh.Root().SetRect(0, 0, 80, 10)
		sh.Root().Draw(screen)
		screen.Show()
		cells, width, _ := screen.GetContents()
		var line []rune
		for _, c := range cells[len(cells)-width:] {
			if len(c.Runes) > 0 {
				line = append(line, c.Runes[0])
			}
		}
		return string(line)
	}

	if err := sh.Show("login"); err != nil {
		t.Fatal(err)
	}
	if got := footer(); strings.Contains(got, "Ctrl+C") || strings.Contains(got, "F2") || strings.Contains(got, "Logout") {
		t.Fatalf("login footer = %q, want no footer (Login's help line names Ctrl+C)", got)
	}
	// Pressing an F-key before login does nothing and says nothing.
	sh.HandleKey(tcell.NewEventKey(tcell.KeyF2, 0, tcell.ModNone))
	if got := strings.TrimSpace(footer()); got != "" {
		t.Fatalf("bottom line after F2 before login = %q, want nothing", got)
	}
	allowed = true
	if err := sh.Show("browser"); err != nil {
		t.Fatal(err)
	}
	if got := footer(); !strings.Contains(got, "F2 Browser") || !strings.Contains(got, "F10 Logout") {
		t.Fatalf("logged-in footer = %q, want every shortcut", got)
	}
	allowed = false
	if err := sh.Show("login"); err != nil {
		t.Fatal(err)
	}
	if got := footer(); strings.Contains(got, "F2") {
		t.Fatalf("footer after logout = %q, want no footer", got)
	}
}
