package tui_test

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
)

func runApp(t *testing.T) *tview.Application {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	app := tview.NewApplication().SetScreen(screen).SetRoot(tview.NewBox(), true)
	stopped := make(chan struct{})
	go func() { app.Run(); close(stopped) }()
	t.Cleanup(func() {
		// Stop needs the UI loop; if a test deadlocked it, don't hang the suite.
		go app.Stop()
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Log("UI loop did not stop (deadlocked)")
		}
	})
	return app
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	// Generous: the race detector and a loaded CI runner slow the UI loop a lot.
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestDispatchFromNetworkGoroutineRunsOnUILoop(t *testing.T) {
	app := runApp(t)
	d := tui.NewDispatcher(app)

	ran := make(chan struct{})
	go d.Dispatch(func() { close(ran) })
	waitFor(t, ran, "dispatched func")
}

func TestDispatchFromUIGoroutineDoesNotDeadlock(t *testing.T) {
	app := runApp(t)
	d := tui.NewDispatcher(app)

	ran := make(chan struct{})
	returned := make(chan struct{})
	go func() {
		// The callback runs on the UI goroutine, like a key handler would.
		app.QueueUpdate(func() { d.Dispatch(func() { close(ran) }) })
		close(returned)
	}()
	waitFor(t, returned, "Dispatch to return on the UI goroutine")
	waitFor(t, ran, "dispatched func")
}

func TestDispatchPreservesCallOrder(t *testing.T) {
	app := runApp(t)
	d := tui.NewDispatcher(app)

	const n = 200
	got := make([]int, 0, n) // only touched on the UI goroutine
	done := make(chan struct{})
	for i := range n {
		d.Dispatch(func() {
			got = append(got, i)
			if len(got) == n {
				close(done)
			}
		})
	}
	waitFor(t, done, "all dispatched funcs")
	for i, v := range got {
		if v != i {
			t.Fatalf("position %d ran func %d; order not preserved", i, v)
		}
	}
}

func TestDispatchedPanicGoesToGuard(t *testing.T) {
	app := runApp(t)
	panics := make(chan any, 1)
	guard := &tui.Guard{OnPanic: func(v any, stack []byte) {
		if len(stack) == 0 {
			t.Error("empty stack")
		}
		panics <- v
	}}
	d := tui.NewGuardedDispatcher(app, guard)

	d.Dispatch(func() { panic("boom") })

	select {
	case v := <-panics:
		if v != "boom" {
			t.Fatalf("recovered %v, want boom", v)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("panic did not reach the guard")
	}
	ran := make(chan struct{})
	d.Dispatch(func() { close(ran) })
	waitFor(t, ran, "func dispatched after the panic")
}
