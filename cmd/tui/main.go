package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionstui"
	"github.com/dylantranee/manga-hub/internal/tui/notificationstui"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
	"github.com/dylantranee/manga-hub/internal/tui/statusstui"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

// logPath is where the TUI logs; writing to the terminal would corrupt the screen.
const logPath = "var/tui.log"

// requestTimeout bounds every HTTP call so a dead backend never hangs the UI.
const requestTimeout = 5 * time.Second

// errInternal is returned after a recovered panic; details are in the log.
var errInternal = errors.New("internal error; see " + logPath)

func main() {
	if err := run(); err != nil {
		// The terminal is restored by now (app.Run has returned), so stderr is safe.
		fmt.Fprintln(os.Stderr, "tui:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	if err := config.LoadDotEnv(".env"); err != nil {
		return err
	}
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

	app := tview.NewApplication()

	// A panic on any TUI goroutine is logged with its stack and stops the
	// app, so the terminal is restored instead of left in raw mode.
	var panicked atomic.Bool
	guard := &tui.Guard{OnPanic: func(v any, stack []byte) {
		log.Error("panic", "value", fmt.Sprint(v), "stack", string(stack))
		panicked.Store(true)
		go app.Stop()
	}}
	// A panic in a tview handler on the UI goroutine: tview restores the
	// terminal and re-panics out of app.Run.
	defer func() {
		if v := recover(); v != nil {
			log.Error("panic", "value", fmt.Sprint(v), "stack", string(debug.Stack()))
			err = errInternal
		}
	}()

	dispatch := tui.NewGuardedDispatcher(app, guard)
	session := tui.NewSession()
	session.Guard = guard
	client := api.New(cfg.BackendHTTPURL(), session, requestTimeout)
	focus := func(p tview.Primitive) { app.SetFocus(p) }

	var shell *tui.Shell
	var library *screens.Library
	var login *screens.Login
	var browser *screens.Browser

	// endSession is the one way out of a login: the Logout key, an expired
	// token on TCP (auth_error) and a 401 from the API all come here. UI
	// goroutine only.
	endSession := func(expired bool) {
		session.Logout() // fires OnLogout: stops the sync client
		library.Reset()
		browser.Reset()
		login.Reset()
		_ = shell.Show(tui.ScreenLogin)
		shell.SetStatus("")
		login.ShowEnded(expired)
	}

	shell = tui.NewShell([]tui.Shortcut{
		{Key: tcell.KeyF2, Label: "Browser", Screen: tui.ScreenBrowser},
		{Key: tcell.KeyF3, Label: "Library", Screen: tui.ScreenLibrary},
		{Key: tcell.KeyF4, Label: "Discussion", Screen: tui.ScreenDiscussion},
		{Key: tcell.KeyF5, Label: "Notifications", Screen: tui.ScreenNotifications},
		{Key: tcell.KeyF6, Label: "Status", Screen: tui.ScreenStatus},
		{Key: tcell.KeyF10, Label: "Logout", Action: func() { endSession(false) }},
	}, focus)
	shell.Allowed = session.LoggedIn

	deps := screens.Deps{
		API: client, Session: session, Dispatch: dispatch, Nav: shell, Focus: focus, Log: log, Guard: guard,
		Expired: func() { endSession(true) },
	}
	details := screens.NewDetails(deps)
	library = screens.NewLibrary(deps)

	// TCP progress sync follows the login: started by OnLogin, stopped by
	// OnLogout. Hooks run one at a time, so stopSync needs no other lock.
	var syncMu sync.Mutex
	var stopSync context.CancelFunc
	session.OnLogin(func(ev tui.LoginEvent) {
		ctx, cancel := context.WithCancel(context.Background())
		syncMu.Lock()
		stopSync = cancel
		syncMu.Unlock()
		startSync(ctx, cfg.BackendTCPAddr(), ev, session, dispatch, guard, library, endSession, log)
	})
	session.OnLogout(func() {
		syncMu.Lock()
		defer syncMu.Unlock()
		if stopSync != nil {
			stopSync()
			stopSync = nil
		}
	})
	session.WatchSync(func(st syncclient.State) {
		log.Info("tcp sync state", "status", st.Status.String(), "session_id", st.SessionID, "err", st.Err)
	})

	login = screens.NewLogin(deps)
	browser = screens.NewBrowser(deps, details)
	own := []tui.Screen{login, browser, details, library}

	// ---- Partner screens (Khoi Nguyen): register Discussion, Notifications and Connection Status here. ----
	// See docs/CONTRACTS.md for this block and the approved partner imports.
	// A partner screen is built from these values:
	//
	//	dispatch tui.Dispatcher - every widget update from a network goroutine goes through Dispatch
	//	session  *tui.Session   - Token(), User(); OnLogin/OnLogout to start and stop the UDP and
	//	                          WebSocket clients; SyncState()/WatchSync for the TCP state
	//	shell    *tui.Shell     - Show(name) to navigate (tui.Navigator), SetStatus(msg) for the status line
	//	client   *api.Client   - authenticated catalog search for Discussion
	//	focus, deps.Expired   - move focus or end the login on an HTTP 401 on the UI goroutine
	//	cfg      config.Config  - cfg.BackendUDPAddr(), cfg.BackendWSURL()
	//	log      *slog.Logger   - writes to var/tui.log; never print to the terminal
	//	guard    *tui.Guard     - guard.Go(f) for every goroutine the screen starts
	//
	// Register under tui.ScreenDiscussion (F4), tui.ScreenNotifications (F5)
	// and tui.ScreenStatus (F6). Each screen takes only the values it needs, as
	// Notifications does below with cfg.BackendUDPAddr() and no shell.
	var partner []tui.Screen
	discussion := discussionstui.New(discussionstui.Deps{
		API: client, Session: session, Dispatch: dispatch, Guard: guard, Log: log,
		Focus: focus, Expired: deps.Expired, WSURL: cfg.BackendWSURL(),
	})
	defer discussion.Close()
	partner = append(partner, discussion)
	notifications := notificationstui.New(dispatch, session, cfg.BackendUDPAddr(), log, guard)
	defer notifications.Close()
	partner = append(partner, notifications)
	status := statusstui.New(statusstui.Deps{
		Session: session, Dispatch: dispatch, Guard: guard,
		UDPState: notifications.UDPState, WSState: discussion.WSState,
		TCPAddr: cfg.BackendTCPAddr(), UDPAddr: cfg.BackendUDPAddr(), WSURL: cfg.BackendWSURL(),
	})
	defer status.Close()
	partner = append(partner, status)
	// ---- End of partner screens. ----

	for _, sc := range append(own, partner...) {
		if err := shell.Register(sc); err != nil {
			return err
		}
	}

	app.SetRoot(shell.Root(), true).SetInputCapture(shell.HandleKey)
	if err := shell.Show(tui.ScreenLogin); err != nil {
		return err
	}
	runErr := app.Run()
	session.Logout()
	log.Info("tui stopped", "err", runErr)
	if panicked.Load() {
		return errInternal
	}
	return runErr
}

// startSync runs the TCP progress-sync client for one login until ctx is
// cancelled. State goes to the session tagged with the login's generation;
// events go to the Library screen on the UI goroutine. An auth_error (for
// example an expired token) ends the session.
func startSync(ctx context.Context, addr string, login tui.LoginEvent, session *tui.Session,
	d tui.Dispatcher, guard *tui.Guard, library *screens.Library, endSession func(expired bool), log *slog.Logger) {
	current := func() bool { return session.Generation() == login.Gen }
	c := syncclient.New(addr, login.Token)
	c.OnState = func(st syncclient.State) {
		session.SetSyncState(login.Gen, st)
		if st.Status == syncclient.AuthFailed {
			d.Dispatch(func() {
				if current() {
					endSession(true)
				}
			})
		}
	}
	c.OnEvent = func(ev syncclient.Event) {
		log.Info("progress event", "manga_id", ev.MangaID, "chapter", ev.Chapter, "version", ev.Version)
		d.Dispatch(func() {
			if current() {
				library.ApplyEvent(ev)
			}
		})
	}
	guard.Go(func() {
		if err := c.Run(ctx); err != nil {
			log.Warn("tcp sync stopped", "err", err)
		}
	})
}
