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
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

func noop(tview.Primitive) {}

func searchBrowser(t *testing.T, url string) (*screens.Browser, *tview.Primitive) {
	t.Helper()
	ui := make(uiQueue, 1)
	focused := new(tview.Primitive)
	b := screens.NewBrowser(screens.Deps{
		API:      api.New(url, tui.NewSession(), 5*time.Second),
		Dispatch: ui,
		Focus:    func(p tview.Primitive) { *focused = p },
		Guard:    &tui.Guard{},
	}, nil)
	b.OnShow()
	ui.next(t) // the opening list
	typeText(*focused, "one")
	press(*focused, tcell.KeyEnter)
	ui.next(t)
	return b, focused
}

func TestBrowserResultsHighlightOnlyWhileFocused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"manga":[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda"},{"id":"one-punch","title":"One-Punch Man","author":"ONE"}]}`)
	}))
	t.Cleanup(srv.Close)
	b, focused := searchBrowser(t, srv.URL)
	if text := draw(t, b.Root()); strings.Contains(text, "results") || !strings.Contains(text, "Enter Search/Open") {
		t.Fatalf("count hint still shown or help line not updated; screen:\n%s", text)
	}
	plain := backgroundOf(t, b.Root(), "One-Punch Man")
	if got := backgroundOf(t, b.Root(), "One Piece"); got != plain {
		t.Fatalf("first result highlighted while the list lacks focus: %v vs %v", got, plain)
	}
	(*focused).Focus(noop)
	if got := backgroundOf(t, b.Root(), "One Piece"); got == plain {
		t.Fatal("first result not highlighted while the list has focus")
	}
}

func TestUnreachableBackendSaysSo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	b, _ := searchBrowser(t, url)
	if text := draw(t, b.Root()); !strings.Contains(text, "Can't reach the server. Try again.") {
		t.Fatalf("unreachable message not drawn; screen:\n%s", text)
	}
}

func TestLibraryKeepsTheWhiteBarOnTheEditedRow(t *testing.T) {
	lib, table := showLibrary(t, `[
		{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":3,"total_chapters":1200,"version":1},
		{"manga_id":"berserk","title":"Berserk","status":"completed","current_chapter":9,"total_chapters":380,"version":2}]`)
	plain := backgroundOf(t, lib.Root(), "Berserk")
	press(table, tcell.KeyEnter)
	if text := draw(t, lib.Root()); !strings.Contains(text, "Edit progress: One Piece") {
		t.Fatalf("editor not open; screen:\n%s", text)
	}
	// The form has the cursor, and the bar still marks the edited row in white.
	if bg := backgroundOf(t, lib.Root(), "One Piece"); bg == plain || bg == tcell.ColorGreen {
		t.Fatalf("edited row background = %v, want the white bar", bg)
	}
	if c := colorOf(t, lib.Root(), "Berserk"); c == tcell.ColorGreen {
		t.Fatal("green used in the library")
	}
}

func TestBrowserArrowsStayInTheResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"manga":[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda"}]}`)
	}))
	t.Cleanup(srv.Close)
	b, focused := searchBrowser(t, srv.URL)
	results := *focused
	press(results, tcell.KeyUp) // a scroll wheel sends these too
	if *focused != results {
		t.Fatal("Up on the first result left the list")
	}
	press(results, tcell.KeyTab)
	if *focused == results {
		t.Fatal("Tab did not move back to Search")
	}
	if text := draw(t, b.Root()); !strings.Contains(text, "Tab Results") || strings.Contains(text, "Down Results") {
		t.Fatalf("help line not updated; screen:\n%s", text)
	}
}

func TestBrowserListsTheCatalogOnFirstVisit(t *testing.T) {
	queries := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/library" {
			_, _ = io.WriteString(w, `{"entries":[]}`)
			return
		}
		queries <- r.URL.Query().Get("q")
		_, _ = io.WriteString(w, `{"manga":[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda"}]}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	b := screens.NewBrowser(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Focus: func(p tview.Primitive) { focused = p },
	}, nil)
	b.OnShow()
	search := focused
	ui.next(t)
	if q := <-queries; q != "" {
		t.Fatalf("opening query = %q, want empty", q)
	}
	if text := draw(t, b.Root()); !strings.Contains(text, "One Piece") || strings.Contains(text, "Enter for details") {
		t.Fatalf("opening list not drawn; screen:\n%s", text)
	}
	if focused != search {
		t.Fatal("opening list took the cursor from Search")
	}
	// Results are a table: a yellow Title/Author header, then one row each.
	var header, row string
	for _, line := range strings.Split(draw(t, b.Root()), "\n") {
		switch {
		case strings.Contains(line, "Title") && strings.Contains(line, "Author"):
			header = line
		case strings.Contains(line, "One Piece"):
			row = line
		}
	}
	if header == "" || !strings.Contains(row, "Eiichiro Oda") || strings.Contains(row, "(") {
		t.Fatalf("header %q, row %q; want a Title/Author header and the author in its own column", header, row)
	}
	if colorOf(t, b.Root(), "Author") != tcell.ColorYellow {
		t.Fatal("header not yellow")
	}
	if strings.Index(header, "Author") != strings.Index(row, "Eiichiro Oda") {
		t.Fatalf("author not under its header:\n%s\n%s", header, row)
	}

	// A later visit keeps the list; after Reset (logout) the next visit lists again.
	b.OnShow()
	select {
	case q := <-queries:
		t.Fatalf("second visit searched again (%q)", q)
	case <-time.After(100 * time.Millisecond):
	}
	b.Reset()
	if text := draw(t, b.Root()); strings.Contains(text, "One Piece") {
		t.Fatalf("Reset kept the results; screen:\n%s", text)
	}
	b.OnShow()
	ui.next(t)
	<-queries
}

func TestDetailsAddShowsAGreenSuccessLine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"entry":{"manga_id":"one-piece","title":"One Piece","status":"plan-to-read","current_chapter":0,"total_chapters":1200,"version":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"manga":{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","total_chapters":1200}}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	v := screens.NewDetails(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Focus: func(p tview.Primitive) { focused = p },
	})
	v.Open("one-piece")
	v.OnShow()
	ui.next(t)
	typeText(focused, "a")
	ui.next(t)
	if text := draw(t, v.Root()); !strings.Contains(text, "✓ Added One Piece to your library as plan-to-read.") {
		t.Fatalf("success line not drawn; screen:\n%s", text)
	}
	if c := colorOf(t, v.Root(), "✓ Added"); c != tcell.ColorGreen {
		t.Fatalf("success line color = %v, want green", c)
	}
}

func TestBrowserMarksMangaAlreadyInTheLibrary(t *testing.T) {
	var owned atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/library" {
			if owned.Load() {
				_, _ = io.WriteString(w, `{"entries":[{"manga_id":"berserk","title":"Berserk","status":"reading"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"entries":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"manga":[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda"},{"id":"berserk","title":"Berserk","author":"Kentaro Miura"}]}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	b := screens.NewBrowser(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Focus: func(tview.Primitive) {},
	}, nil)
	b.OnShow()
	ui.next(t)
	rowOf := func(title string) string {
		for _, line := range strings.Split(draw(t, b.Root()), "\n") {
			if strings.Contains(line, title) {
				return line
			}
		}
		t.Fatalf("%q not drawn", title)
		return ""
	}
	if !strings.Contains(draw(t, b.Root()), "In library") || strings.Contains(rowOf("Berserk"), "✓") {
		t.Fatal("header missing or Berserk marked before it was added")
	}

	// Berserk is added elsewhere (Details); coming back refreshes the marks.
	owned.Store(true)
	b.OnShow()
	ui.next(t)
	if !strings.Contains(rowOf("Berserk"), "✓") || strings.Contains(rowOf("One Piece"), "✓") {
		t.Fatalf("marks after returning:\n%s\n%s", rowOf("Berserk"), rowOf("One Piece"))
	}
}

func TestLoginHelpLineAndGreenRegisterSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"user":{"id":"u_1","username":"alice"}}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	login := screens.NewLogin(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Focus: func(p tview.Primitive) { focused = p },
	})
	login.OnShow()
	if text := draw(t, login.Root()); !strings.Contains(text, " MangaHub ") || strings.Contains(text, "log in or register") {
		t.Fatalf("login box not titled MangaHub; screen:\n%s", text)
	}
	if c := colorOf(t, login.Root(), "Tab"); c != tcell.ColorYellow || !strings.Contains(draw(t, login.Root()), "Tab Next field   Enter Press button   Ctrl+C Quit") {
		t.Fatalf("help line not in the yellow-key style; screen:\n%s", draw(t, login.Root()))
	}
	focused.Focus(func(p tview.Primitive) { focused = p })
	typeText(focused, "alice")
	press(focused, tcell.KeyTab)
	typeText(focused, "secret123")
	press(focused, tcell.KeyTab) // Login button
	press(focused, tcell.KeyTab) // Register button
	press(focused, tcell.KeyEnter)
	ui.next(t)
	if text := draw(t, login.Root()); !strings.Contains(text, "✓ Account alice created. Press Login.") {
		t.Fatalf("register success not drawn; screen:\n%s", text)
	}
	if c := colorOf(t, login.Root(), "✓ Account"); c != tcell.ColorGreen {
		t.Fatalf("register success color = %v, want green", c)
	}
}

func TestBackendErrorsShowAsSentences(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		msg    string
		want   string
	}{
		{http.StatusUnauthorized, "invalid_credentials", "invalid username or password", "Wrong username or password."},
		{http.StatusConflict, "username_taken", "username is already taken", "That username is taken."},
		{http.StatusBadRequest, "invalid_input", "username must be 1 to 32 characters; password at least 8 characters and at most 72 bytes", "Username must be 1 to 32 characters; password at least 8 characters and at most 72 bytes."},
		{http.StatusBadRequest, "some_new_code", "something went wrong", "Something went wrong."},
	} {
		t.Run(tc.code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"code":"`+tc.code+`","message":"`+tc.msg+`"}}`)
			}))
			t.Cleanup(srv.Close)
			ui := make(uiQueue, 1)
			var focused tview.Primitive
			login := screens.NewLogin(screens.Deps{
				API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
				Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
				Focus: func(p tview.Primitive) { focused = p },
			})
			login.OnShow()
			focused.Focus(func(p tview.Primitive) { focused = p })
			typeText(focused, "alice")
			press(focused, tcell.KeyTab)
			typeText(focused, "secret123")
			press(focused, tcell.KeyTab) // Login button
			press(focused, tcell.KeyEnter)
			ui.next(t)
			if text := draw(t, login.Root()); !strings.Contains(text, tc.want) {
				t.Fatalf("want %q; screen:\n%s", tc.want, text)
			}
		})
	}
}

func TestDetailsSaysWhichMangaIsAlreadyInTheLibrary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":{"code":"already_in_library","message":"manga already in library"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"manga":{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","total_chapters":1200}}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	v := screens.NewDetails(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Focus: func(p tview.Primitive) { focused = p },
	})
	v.Open("one-piece")
	v.OnShow()
	ui.next(t)
	typeText(focused, "a")
	ui.next(t)
	if text := draw(t, v.Root()); !strings.Contains(text, "One Piece is already in your library.") {
		t.Fatalf("duplicate add message not drawn; screen:\n%s", text)
	}
}

func TestLibrarySyncLineUsesTheTitleAndEmptyMessageLeavesNoGap(t *testing.T) {
	lib, _ := showLibrary(t, `[{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":5,"total_chapters":1200,"version":1}]`)
	lines := strings.Split(draw(t, lib.Root()), "\n")
	// With no message, the table's last row sits right above the help line:
	// that row is blank table space, not a reserved message row.
	help := -1
	for i, line := range lines {
		if strings.Contains(line, "Enter Edit selected") {
			help = i
		}
	}
	tableBottom := help
	lib.ApplyEvent(syncclient.Event{MangaID: "one-piece", Chapter: 6, Status: "reading", Version: 2})
	text := draw(t, lib.Root())
	if !strings.Contains(text, "Synced from another session: One Piece, chapter 6, reading.") {
		t.Fatalf("sync line not drawn with the title; screen:\n%s", text)
	}
	// The help line stays put; the message takes the table's last row.
	withMsg := strings.Split(text, "\n")
	if !strings.Contains(withMsg[tableBottom], "Enter Edit selected") || !strings.Contains(withMsg[tableBottom-1], "Synced from another session") {
		t.Fatalf("message row not placed directly above the help line:\n%s\n%s", withMsg[tableBottom-1], withMsg[tableBottom])
	}
}

func TestBrowserNoResultsSitsInTheResultsTable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/library" {
			_, _ = io.WriteString(w, `{"entries":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"manga":[]}`)
	}))
	t.Cleanup(srv.Close)
	b, _ := searchBrowser(t, srv.URL)
	header, empty := -1, -1
	for i, line := range strings.Split(draw(t, b.Root()), "\n") {
		if header < 0 && strings.Contains(line, "Title") && strings.Contains(line, "Author") {
			header = i
		}
		if empty < 0 && strings.Contains(line, "No results.") {
			empty = i
		}
	}
	if header < 0 || empty != header+1 {
		t.Fatalf("header at row %d, \"No results.\" at row %d; want it directly under the headers", header, empty)
	}
}

func TestLoginShowsWhyTheSessionEnded(t *testing.T) {
	login := screens.NewLogin(screens.Deps{Focus: func(tview.Primitive) {}})
	login.ShowEnded(false)
	text := draw(t, login.Root())
	box, msg, help, buttons := -1, -1, -1, -1
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "Register") {
			buttons = i
		}
		if strings.Contains(line, "└") && box < 0 {
			box = i
		}
		if strings.Contains(line, "✓ Logged out.") {
			msg = i
		}
		if strings.Contains(line, "Tab Next field") {
			help = i
		}
	}
	// Message and help line sit inside the one MangaHub frame, message first.
	if buttons < 0 || msg != buttons+2 {
		t.Fatalf("buttons at row %d, message at row %d; want one blank row between", buttons, msg)
	}
	if box < 0 || msg != help-1 || help != box-1 || strings.Count(text, "┌") != 1 || colorOf(t, login.Root(), "✓ Logged out.") != tcell.ColorGreen {
		t.Fatalf("message %d, help %d, frame ends %d; want both inside the single frame; screen:\n%s", msg, help, box, text)
	}
	login.ShowEnded(true)
	if c := colorOf(t, login.Root(), "Session expired. Log in again."); c != tcell.ColorRed {
		t.Fatalf("expiry message color = %v, want red", c)
	}
	login.Reset()
	if strings.Contains(draw(t, login.Root()), "Session expired") {
		t.Fatal("Reset kept the message")
	}
}

func TestLoginSaysExactlyWhatIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name, user, pass string
		register         bool
		want             string
	}{
		{"both empty", "", "", false, "Enter a username and password."},
		{"no password", "alice", "", false, "Enter a password."},
		{"blank username", "   ", "secret123", false, "Enter a username."},
		{"short password", "alice", "short", true, "Password must be at least 8 characters."},
		{"long username", strings.Repeat("a", 33), "secret123", true, "Username must be at most 32 characters."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
			}))
			t.Cleanup(srv.Close)
			var focused tview.Primitive
			login := screens.NewLogin(screens.Deps{
				API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: make(uiQueue, 1), Guard: &tui.Guard{},
				Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
				Focus: func(p tview.Primitive) { focused = p },
			})
			login.OnShow()
			focused.Focus(func(p tview.Primitive) { focused = p })
			typeText(focused, tc.user)
			press(focused, tcell.KeyTab)
			typeText(focused, tc.pass)
			press(focused, tcell.KeyTab) // Login button
			if tc.register {
				press(focused, tcell.KeyTab) // Register button
			}
			press(focused, tcell.KeyEnter)
			if text := draw(t, login.Root()); !strings.Contains(text, tc.want) {
				t.Fatalf("want %q; screen:\n%s", tc.want, text)
			}
			if c := colorOf(t, login.Root(), tc.want); c != tcell.ColorRed {
				t.Fatalf("message color = %v, want red", c)
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("sent %d requests for a form that was not ready", n)
			}
		})
	}
}
