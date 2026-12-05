// Command tui runs the MangaHub terminal client (tview).
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/platform/logging"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/screens/discussion"
	"github.com/dylantranee/manga-hub/internal/tui/screens/notifications"
	"github.com/dylantranee/manga-hub/internal/tui/screens/status"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tui:", err)
		os.Exit(1)
	}
}

func run() error {
	if err := config.LoadDotEnv(); err != nil {
		return err
	}
	cfg, err := config.LoadClient(os.LookupEnv)
	if err != nil {
		return err
	}

	// Logs go to a file: anything written to the terminal corrupts the TUI.
	if err := os.MkdirAll("var", 0o755); err != nil {
		return err
	}
	logPath := filepath.Join("var", fmt.Sprintf("tui-%d.log", os.Getpid()))
	logFile, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logFile.Close()
	log := logging.New("tui", logFile)

	shell := tui.NewShell(cfg, log)
	env := shell.Env()

	// Screens appear in this order (F1, F2, ...). Login, Browser, Details and
	// Library are added in later steps.
	shell.Register(discussion.New(env))
	shell.Register(notifications.New(env))
	shell.Register(status.New(env))

	// Until the Login screen exists: MANGAHUB_DEV_TOKEN=$(go run ./tools/devtoken)
	// starts the TUI already logged in.
	if tok := os.Getenv("MANGAHUB_DEV_TOKEN"); tok != "" {
		sess, err := devSession(tok)
		if err != nil {
			return fmt.Errorf("MANGAHUB_DEV_TOKEN: %w", err)
		}
		env.Login(sess)
	}

	return shell.Run()
}

// devSession reads the token's claims without verifying the signature; the
// backend still verifies it on every request.
func devSession(tok string) (tui.Session, error) {
	var c struct {
		Username string `json:"username"`
		IsAdmin  bool   `json:"is_admin"`
		jwt.RegisteredClaims
	}
	if _, _, err := jwt.NewParser().ParseUnverified(tok, &c); err != nil {
		return tui.Session{}, err
	}
	return tui.Session{Token: tok, UserID: c.Subject, Username: c.Username, IsAdmin: c.IsAdmin}, nil
}
