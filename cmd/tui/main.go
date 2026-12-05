package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

// logPath is where the TUI logs; writing to the terminal would corrupt the screen.
const logPath = "var/tui.log"

// requestTimeout bounds every HTTP call so a dead backend never hangs the UI.
const requestTimeout = 5 * time.Second

// shortcuts are the global keys shown in the footer. Discussion,
// Notifications and Connection Status are registered by the partner's
// screens; until then their keys say "not available yet".
var shortcuts = []tui.Shortcut{
	{Key: tcell.KeyF2, Label: "Browser", Screen: tui.ScreenBrowser},
	{Key: tcell.KeyF3, Label: "Library", Screen: tui.ScreenLibrary},
	{Key: tcell.KeyF4, Label: "Discussion", Screen: tui.ScreenDiscussion},
	{Key: tcell.KeyF5, Label: "Notifications", Screen: tui.ScreenNotifications},
	{Key: tcell.KeyF6, Label: "Status", Screen: tui.ScreenStatus},
}

func main() {
	if err := run(); err != nil {
		// The terminal is restored by now (app.Run has returned), so stderr is safe.
		fmt.Fprintln(os.Stderr, "tui:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer logFile.Close()
	log := slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug}))
	log.Info("tui starting", "backend_http", cfg.BackendHTTPURL(), "backend_tcp", cfg.BackendTCPAddr())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := tview.NewApplication()
	dispatch := tui.NewDispatcher(app)
	session := tui.NewSession()
	client := api.New(cfg.BackendHTTPURL(), session, requestTimeout)
	focus := func(p tview.Primitive) { app.SetFocus(p) }

	shell := tui.NewShell(shortcuts, focus)
	shell.Allowed = session.LoggedIn

	deps := screens.Deps{API: client, Session: session, Dispatch: dispatch, Nav: shell, Focus: focus, Log: log}
	details := screens.NewDetails(deps)
	library := screens.NewLibrary(deps)

	session.WatchSync(func(st syncclient.State) {
		log.Info("tcp sync state", "status", st.Status.String(), "session_id", st.SessionID, "err", st.Err)
	})

	var stopSync context.CancelFunc
	onLogin := func(s api.Session) {
		session.SetLogin(s.Token, tui.User{ID: s.User.ID, Username: s.User.Username, IsAdmin: s.User.IsAdmin})
		if stopSync != nil {
			stopSync() // a new login replaces the previous connection
		}
		var syncCtx context.Context
		syncCtx, stopSync = context.WithCancel(ctx)
		startSync(syncCtx, cfg.BackendTCPAddr(), s.Token, session, dispatch, library, log)
	}

	for _, sc := range []tui.Screen{
		screens.NewLogin(deps, onLogin),
		screens.NewBrowser(deps, details),
		details,
		library,
	} {
		if err := shell.Register(sc); err != nil {
			return err
		}
	}

	app.SetRoot(shell.Root(), true).SetInputCapture(shell.HandleKey)
	if err := shell.Show(tui.ScreenLogin); err != nil {
		return err
	}
	err = app.Run()
	cancel()
	log.Info("tui stopped", "err", err)
	return err
}

// startSync runs the TCP progress-sync client until ctx is cancelled. State
// goes to the session (for X-Session-ID and the Connection Status screen);
// events go to the Library screen on the UI goroutine.
func startSync(ctx context.Context, addr, token string, session *tui.Session, d tui.Dispatcher, library *screens.Library, log *slog.Logger) {
	c := syncclient.New(addr, token)
	c.OnState = session.SetSyncState
	c.OnEvent = func(ev syncclient.Event) {
		log.Info("progress event", "manga_id", ev.MangaID, "chapter", ev.Chapter, "version", ev.Version)
		d.Dispatch(func() { library.ApplyEvent(ev) })
	}
	go func() {
		if err := c.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Warn("tcp sync stopped", "err", err)
		}
	}()
}
