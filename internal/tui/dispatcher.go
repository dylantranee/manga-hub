package tui

import (
	"sync"

	"github.com/rivo/tview"
)

// Dispatcher hands work to the UI goroutine. Network goroutines (TCP sync,
// UDP notifications, WebSocket discussion) must never touch tview widgets
// directly; they call Dispatch with a func that updates the widgets.
type Dispatcher interface {
	// Dispatch schedules f to run on the UI goroutine, followed by a redraw.
	// It never blocks, so it is safe from any goroutine, including the UI
	// goroutine itself (key handlers, OnShow). Funcs run in Dispatch order.
	Dispatch(f func())
}

// NewDispatcher returns a Dispatcher for app.
func NewDispatcher(app *tview.Application) Dispatcher {
	return &appDispatcher{app: app}
}

// NewGuardedDispatcher is NewDispatcher with dispatched funcs run under
// guard, so a panic in one is reported to guard.OnPanic instead of crashing
// the UI loop.
func NewGuardedDispatcher(app *tview.Application, guard *Guard) Dispatcher {
	return &appDispatcher{app: app, guard: guard}
}

// appDispatcher queues funcs and forwards them one at a time from a single
// drainer goroutine. tview's QueueUpdateDraw blocks until the UI loop has run
// f, so calling it directly from the UI goroutine would deadlock; the drainer
// keeps Dispatch non-blocking and preserves order.
type appDispatcher struct {
	app      *tview.Application
	guard    *Guard
	mu       sync.Mutex
	queue    []func()
	draining bool
}

func (d *appDispatcher) Dispatch(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = append(d.queue, f)
	if !d.draining {
		d.draining = true
		go d.guard.Run(d.drain)
	}
}

func (d *appDispatcher) drain() {
	for {
		d.mu.Lock()
		if len(d.queue) == 0 {
			d.draining = false
			d.mu.Unlock()
			return
		}
		f := d.queue[0]
		d.queue[0] = nil
		d.queue = d.queue[1:]
		d.mu.Unlock()
		d.app.QueueUpdateDraw(func() { d.guard.Run(f) })
	}
}
