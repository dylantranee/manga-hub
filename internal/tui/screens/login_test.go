package screens_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestLoginResetClearsUsernameAndPassword(t *testing.T) {
	var focused tview.Primitive
	login := screens.NewLogin(screens.Deps{Focus: func(p tview.Primitive) { focused = p }})
	login.OnShow()
	focused.Focus(func(p tview.Primitive) { focused = p })

	typeText(focused, "alice")
	press(focused, tcell.KeyTab)
	typeText(focused, "secret")
	before := draw(t, login.Root())
	if !strings.Contains(before, "alice") || !strings.Contains(before, "******") {
		t.Fatalf("typed credentials not shown; screen:\n%s", before)
	}

	login.Reset()

	after := draw(t, login.Root())
	if strings.Contains(after, "alice") || strings.Contains(after, "*") {
		t.Errorf("credentials still shown after Reset; screen:\n%s", after)
	}
}

func TestRegisterMovesFocusToLoginSoEnterLogsIn(t *testing.T) {
	var logins atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/register":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"user":{"id":"u1","username":"alice"}}`)
		case "/api/auth/login":
			logins.Add(1)
			_, _ = io.WriteString(w, `{"token":"t","user":{"id":"u1","username":"alice"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	session := tui.NewSession()
	login := screens.NewLogin(screens.Deps{
		API: api.New(srv.URL, session, 5*time.Second), Session: session, Dispatch: ui,
		Nav: navFunc(func(string) error { return nil }), Focus: func(p tview.Primitive) { focused = p },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Guard: &tui.Guard{},
	})
	login.OnShow()
	focused.Focus(func(p tview.Primitive) { focused = p })
	typeText(focused, "alice")
	press(focused, tcell.KeyTab)
	typeText(focused, "password1")
	press(focused, tcell.KeyTab) // Login button
	press(focused, tcell.KeyTab) // Register button
	press(focused, tcell.KeyEnter)
	ui.next(t)
	if text := draw(t, login.Root()); !strings.Contains(text, "Account alice created.") {
		t.Fatalf("register not confirmed; screen:\n%s", text)
	}
	focused.Focus(func(p tview.Primitive) { focused = p }) // as app.SetFocus does
	press(focused, tcell.KeyEnter)
	ui.next(t)
	if logins.Load() != 1 || !session.LoggedIn() {
		t.Fatalf("Enter after Register did not log in (logins=%d)", logins.Load())
	}
}

type navFunc func(string) error

func (f navFunc) Show(name string) error { return f(name) }
