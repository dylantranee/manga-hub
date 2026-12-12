// Package screens holds Van Tran's TUI screens: Login, Browser, Details and
// Library. Each implements tui.Screen. Backend calls run on their own
// goroutine and apply results through tui.Dispatcher, so the UI never blocks
// on the network.
package screens

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// Deps are what every screen needs.
type Deps struct {
	API      *api.Client
	Session  *tui.Session
	Dispatch tui.Dispatcher
	Nav      tui.Navigator
	// Focus moves keyboard focus (app.SetFocus).
	Focus func(tview.Primitive)
	Log   *slog.Logger
	// Guard recovers panics in backend-call goroutines.
	Guard *tui.Guard
	// Expired ends the session when an authenticated call gets 401; it runs
	// on the UI goroutine.
	Expired func()
}

// async runs call off the UI goroutine and then done on the UI goroutine.
// The API client's timeout bounds call.
func async[T any](d Deps, call func(context.Context) (T, error), done func(T, error)) {
	d.Guard.Go(func() {
		v, err := call(context.Background())
		d.Dispatch.Dispatch(func() { done(v, err) })
	})
}

// fail shows err in v, except that a 401 on an authenticated call ends the
// session (expired or revoked token) through Expired.
func (d Deps) fail(v *tview.TextView, err error) {
	var apiErr *api.Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized && d.Expired != nil {
		d.Expired()
		return
	}
	showError(v, err)
}

// errorText turns an API error into a message for the user.
// friendlyErrors replaces backend error codes the TUI can trigger with
// sentences. The backend's own wording is part of the HTTP contract and stays.
var friendlyErrors = map[string]string{
	"invalid_credentials": "Wrong username or password.",
	"username_taken":      "That username is taken.",
	"catalog_unavailable": "The catalog is unavailable. Try again.",
	"already_in_library":  "Already in your library.",
	"entry_not_found":     "This manga is not in your library.",
	"manga_not_found":     "Manga not found.",
}

// apiErrorText is a sentence for a backend error: a known code's wording,
// otherwise the backend message with a capital letter and a period.
func apiErrorText(e *api.Error) string {
	if text, ok := friendlyErrors[e.Code]; ok {
		return text
	}
	if e.Code == "invalid_input" {
		if strings.Contains(e.Message, "characters") {
			return "Username: 1 to 32 characters. Password: at least 8 characters."
		}
		return "Enter a username and password."
	}
	return asSentence(e.Message)
}

func asSentence(text string) string {
	if text == "" {
		return text
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}

func errorText(err error) string {
	var apiErr *api.Error
	switch {
	case errors.As(err, &apiErr):
		return apiErrorText(apiErr)
	case errors.Is(err, api.ErrUnavailable):
		return "Can't reach the server. Try again."
	default:
		return err.Error()
	}
}

// showError writes err in red to v.
func showError(v *tview.TextView, err error) {
	v.SetText("[red]" + tview.Escape(errorText(err)) + "[-]")
}

// showInfo writes msg to v.
func showInfo(v *tview.TextView, msg string) {
	v.SetText(tview.Escape(msg))
}

// showSuccess writes msg to v in green with a check mark, so a finished
// change stands out as clearly as an error does in red.
func showSuccess(v *tview.TextView, msg string) {
	v.SetText("[green]✓ " + tview.Escape(msg) + "[-]")
}

// titleOr returns title, or id when the backend sent no title.
func titleOr(title, id string) string {
	if title == "" {
		return id
	}
	return title
}

// helpLine shows key/label pairs with the keys in yellow, like the shell's
// shortcut bar: helpLine("a", "Add", "Esc", "Back").
func helpLine(pairs ...string) *tview.TextView {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteString("   ")
		}
		b.WriteString("[yellow]" + tview.Escape(pairs[i]) + "[-] " + tview.Escape(pairs[i+1]))
	}
	return tview.NewTextView().SetDynamicColors(true).SetText(b.String())
}

func message() *tview.TextView {
	return tview.NewTextView().SetDynamicColors(true)
}

// unfocusedSelection draws a table's selected row like any other row; set it
// on blur, and tcell.StyleDefault (reversed bar) on focus.
func unfocusedSelection(t *tview.Table) tcell.Style {
	return tcell.StyleDefault.Foreground(tview.Styles.PrimaryTextColor).Background(t.GetBackgroundColor())
}

// collapsingFlex is a Flex that gives msg no row while it is empty, so an
// empty message line leaves no gap. It resizes while drawing, on the UI
// goroutine.
type collapsingFlex struct {
	*tview.Flex
	msg *tview.TextView
}

func (f collapsingFlex) Draw(screen tcell.Screen) {
	height := 0
	if f.msg.GetText(true) != "" {
		height = 1
	}
	f.ResizeItem(f.msg, height, 0)
	f.Flex.Draw(screen)
}
