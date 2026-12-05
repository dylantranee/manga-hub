package logging

import (
	"io"
	"log/slog"
)

// New returns a text logger that tags every record with the service name.
// The TUI must pass a file, not stderr, or log lines corrupt the screen.
func New(service string, w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})).With("service", service)
}
