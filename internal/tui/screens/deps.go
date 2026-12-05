// Package screens holds Van Tran's TUI screens: Login, Browser, Details and
// Library. Each implements tui.Screen. Backend calls run on their own
// goroutine and apply results through tui.Dispatcher, so the UI never blocks
// on the network.
package screens

import (
	"context"
	"errors"
	"log/slog"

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
}

// async runs call off the UI goroutine and then done on the UI goroutine.
// The API client's timeout bounds call.
func async[T any](d tui.Dispatcher, call func(context.Context) (T, error), done func(T, error)) {
	go func() {
		v, err := call(context.Background())
		d.Dispatch(func() { done(v, err) })
	}()
}

// errorText turns an API error into a message for the user.
func errorText(err error) string {
	var apiErr *api.Error
	switch {
	case errors.As(err, &apiErr):
		return apiErr.Message
	case errors.Is(err, api.ErrUnavailable):
		return "Backend unreachable or not responding; try again"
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

func message() *tview.TextView {
	return tview.NewTextView().SetDynamicColors(true)
}
