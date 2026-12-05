package tui

import "runtime/debug"

// Guard recovers panics on goroutines the TUI starts (backend calls, the
// sync client, session hooks, dispatched funcs). A panic that escaped would
// kill the process with the terminal still in raw mode; OnPanic instead logs
// it and stops the application so the terminal is restored.
type Guard struct {
	// OnPanic receives the recovered value and the goroutine's stack.
	OnPanic func(v any, stack []byte)
}

// Run calls f, recovering a panic into OnPanic. A nil Guard (or one without
// OnPanic) lets the panic through.
func (g *Guard) Run(f func()) {
	if g == nil || g.OnPanic == nil {
		f()
		return
	}
	defer func() {
		if v := recover(); v != nil {
			g.OnPanic(v, debug.Stack())
		}
	}()
	f()
}

// Go runs f on a new goroutine under Run.
func (g *Guard) Go(f func()) { go g.Run(f) }
