package screens_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	if c := colorOf(t, login.Root(), "Tab"); c != tcell.ColorYellow || !strings.Contains(draw(t, login.Root()), "Tab Next field   Enter Press button") {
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
		{http.StatusBadRequest, "invalid_input", "username must be 1 to 32 characters; password at least 8 characters and at most 72 bytes", "Username: 1 to 32 characters. Password: at least 8 characters."},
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
	// With no message, the Entries box ends right above the help line.
	help := -1
	for i, line := range lines {
		if strings.Contains(line, "Enter Edit selected") {
			help = i
		}
	}
	if help < 1 || !strings.Contains(lines[help-1], "└") {
		t.Fatalf("gap between the table and the help line:\n%s\n%s", lines[help-1], lines[help])
	}
	lib.ApplyEvent(syncclient.Event{MangaID: "one-piece", Chapter: 6, Status: "reading", Version: 2})
	text := draw(t, lib.Root())
	if !strings.Contains(text, "Synced from another session: One Piece, chapter 6, reading.") {
		t.Fatalf("sync line not drawn with the title; screen:\n%s", text)
	}
}

func TestBrowserSaysWhenResultsWereCutOff(t *testing.T) {
	for _, tc := range []struct {
		matches int
		hint    bool
	}{{20, false}, {25, true}} {
		t.Run(fmt.Sprint(tc.matches), func(t *testing.T) {
			var limit atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/library" {
					_, _ = io.WriteString(w, `{"entries":[]}`)
					return
				}
				limit.Store(r.URL.Query().Get("limit"))
				n := tc.matches
				if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l < n {
					n = l
				}
				var items []string
				for i := range n {
					items = append(items, fmt.Sprintf(`{"id":"m%02d","title":"Manga %02d","author":"A"}`, i, i))
				}
				_, _ = io.WriteString(w, `{"manga":[`+strings.Join(items, ",")+`]}`)
			}))
			t.Cleanup(srv.Close)
			b, _ := searchBrowser(t, srv.URL)
			text := draw(t, b.Root())
			if strings.Contains(text, "Showing the first 20. Refine your search.") != tc.hint {
				t.Fatalf("cut-off hint shown = %v, want %v; screen:\n%s", !tc.hint, tc.hint, text)
			}
			if strings.Contains(text, "Manga 20") {
				t.Fatal("showed a 21st result")
			}
			if l := limit.Load(); l != "21" {
				t.Fatalf("search limit = %v, want 21", l)
			}
		})
	}
}
