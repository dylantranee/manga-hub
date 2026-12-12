package screens_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestLibraryEditFormShowsOnlyWhileEditing(t *testing.T) {
	lib, table := showLibrary(t, `[{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":5,"total_chapters":1200,"version":1}]`)
	if text := draw(t, lib.Root()); strings.Contains(text, "Edit progress") {
		t.Fatalf("edit form shown before a row was chosen; screen:\n%s", text)
	}
	if colorOf(t, lib.Root(), "One Piece") == tcell.ColorGreen {
		t.Fatal("row green before it is edited")
	}
	press(table, tcell.KeyEnter)
	if c := colorOf(t, lib.Root(), "One Piece"); c != tcell.ColorGreen {
		t.Fatalf("edited row color = %v, want green", c)
	}
	text := draw(t, lib.Root())
	for _, label := range []string{"Edit progress: One Piece", "Chapter", "Status", "Save", "Cancel"} {
		if !strings.Contains(text, label) {
			t.Errorf("%q not drawn; screen:\n%s", label, text)
		}
	}
	// Esc in the form cancels and the form goes away again. The form is the
	// second item of the screen's layout; give it real focus first.
	form := lib.Root().(*tview.Flex).GetItem(1)
	var item tview.Primitive
	form.Focus(func(p tview.Primitive) { item = p; p.Focus(func(tview.Primitive) {}) })
	press(item, tcell.KeyEscape)
	if text := draw(t, lib.Root()); strings.Contains(text, "Edit progress") {
		t.Fatalf("edit form still shown after Esc; screen:\n%s", text)
	}
	if colorOf(t, lib.Root(), "One Piece") == tcell.ColorGreen {
		t.Fatal("row still green after cancelling")
	}
}

// uiQueue stands in for the UI goroutine: Dispatch queues f, and the test
// runs it with next.
type uiQueue chan func()

func (q uiQueue) Dispatch(f func()) { q <- f }

func (q uiQueue) next(t *testing.T) {
	t.Helper()
	select {
	case f := <-q:
		f()
	case <-time.After(5 * time.Second):
		t.Fatal("no UI update dispatched")
	}
}

// showLibrary shows the Library against a backend that returns entries (a
// JSON array), waits for the load, and returns it with the focused widget.
func showLibrary(t *testing.T, entries string) (*screens.Library, tview.Primitive) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"entries":`+entries+`}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	lib := screens.NewLibrary(screens.Deps{
		API:      api.New(srv.URL, tui.NewSession(), 5*time.Second),
		Dispatch: ui,
		Focus:    func(p tview.Primitive) { focused = p },
		Guard:    &tui.Guard{},
	})
	lib.OnShow()
	ui.next(t)
	return lib, focused
}

// loadedLibrary shows the Library with entries and returns the header row
// as drawn.
func loadedLibrary(t *testing.T, entries string) string {
	t.Helper()
	lib, _ := showLibrary(t, entries)
	text := draw(t, lib.Root())
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "Title") && strings.Contains(line, "Version") {
			return line
		}
	}
	t.Fatalf("header row not drawn; screen:\n%s", text)
	return ""
}

func TestEmptyLibraryHeadersSpanTheTable(t *testing.T) {
	header := loadedLibrary(t, `[]`)

	// Title takes the spare width, as it does with entries, so the last
	// header sits at the right edge of the 120-column screen.
	if i := strings.Index(header, "Version"); i < 100 {
		t.Errorf("Version header at column %d, want >= 100:\n%s", i, header)
	}
}

func TestKeysInEmptyLibraryDoNotHang(t *testing.T) {
	lib, focused := showLibrary(t, `[]`)
	draw(t, lib.Root()) // the screen is drawn before the user presses anything

	for _, k := range []tcell.Key{tcell.KeyDown, tcell.KeyUp, tcell.KeyHome, tcell.KeyEnd,
		tcell.KeyPgDn, tcell.KeyPgUp, tcell.KeyEnter} {
		done := make(chan struct{})
		go func() {
			press(focused, k)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s in an empty library hung the UI", tcell.KeyNames[k])
		}
	}
	if text := draw(t, lib.Root()); !strings.Contains(text, "Your library is empty") {
		t.Errorf("empty-library message gone; screen:\n%s", text)
	}
}

func TestEnterOnALibraryRowOpensItsEditor(t *testing.T) {
	lib, focused := showLibrary(t, `[{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":5,"total_chapters":1200,"version":1}]`)
	draw(t, lib.Root())

	press(focused, tcell.KeyEnter)

	if text := draw(t, lib.Root()); !strings.Contains(text, "Edit progress: One Piece") {
		t.Errorf("editor not opened for the row; screen:\n%s", text)
	}
}

func TestLibraryHeadersDoNotMoveWhenEntriesArrive(t *testing.T) {
	empty := loadedLibrary(t, `[]`)
	for _, status := range []string{"plan-to-read", "reading", "completed"} {
		filled := loadedLibrary(t, `[{"manga_id":"one-piece","title":"One Piece","status":"`+status+`","current_chapter":5,"total_chapters":1200,"version":1}]`)
		if filled != empty {
			t.Errorf("headers move with a %s entry:\nempty:  %q\nfilled: %q", status, empty, filled)
		}
	}
	if !regexp.MustCompile(`Status {2,}Chapter {2,}Total {2,}Version`).MatchString(empty) {
		t.Errorf("headers need at least two spaces between them: %q", empty)
	}
}

func TestEmptyLibraryMessageSaysHowToAddManga(t *testing.T) {
	lib, _ := showLibrary(t, `[]`)

	want := "Your library is empty. Press F2, open a manga, then press a to add it."
	if text := draw(t, lib.Root()); !strings.Contains(text, want) {
		t.Errorf("message %q not shown; screen:\n%s", want, text)
	}
}

func TestLibraryIsBoxedLikeTheOtherScreens(t *testing.T) {
	text := draw(t, screens.NewLibrary(screens.Deps{}).Root())
	lines := strings.Split(text, "\n")

	if !strings.Contains(lines[0], " My Library ") {
		t.Errorf("outer border title not on the first line: %q", lines[0])
	}
	if !strings.Contains(text, " Entries ") {
		t.Errorf("table box not titled Entries; screen:\n%s", text)
	}
	for _, line := range lines {
		if strings.Contains(line, "Enter Edit selected") && !strings.HasPrefix(line, "│") {
			t.Errorf("help line is outside the box: %q", line)
		}
	}
}

func TestLibrarySavedRowStaysGreenAndSelectionWraps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"entries":[
				{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":5,"total_chapters":1200,"version":1},
				{"manga_id":"berserk","title":"Berserk","status":"reading","current_chapter":1,"total_chapters":380,"version":1}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"entry":{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":6,"total_chapters":1200,"version":2}}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	var focused tview.Primitive
	lib := screens.NewLibrary(screens.Deps{
		API:      api.New(srv.URL, tui.NewSession(), 5*time.Second),
		Dispatch: ui,
		Focus:    func(p tview.Primitive) { focused = p },
		Guard:    &tui.Guard{},
	})
	lib.OnShow()
	ui.next(t)
	table := focused
	table.Focus(func(tview.Primitive) {})
	draw(t, lib.Root())

	// Up on the first row wraps to the last.
	press(table, tcell.KeyUp)
	if bg := backgroundOf(t, lib.Root(), "Berserk"); bg == backgroundOf(t, lib.Root(), "Title") {
		t.Fatal("Up on the first row did not wrap to the last")
	}
	press(table, tcell.KeyDown)

	// Edit One Piece and save: the row stays green afterwards.
	press(table, tcell.KeyEnter)
	form := focused
	var item tview.Primitive
	form.Focus(func(p tview.Primitive) { item = p; p.Focus(func(tview.Primitive) {}) })
	press(item, tcell.KeyTab) // chapter -> status
	press(item, tcell.KeyTab) // status -> Save
	form.Focus(func(p tview.Primitive) { item = p; p.Focus(func(tview.Primitive) {}) })
	press(item, tcell.KeyEnter)
	ui.next(t)
	if text := draw(t, lib.Root()); !strings.Contains(text, "Saved: chapter 6") || strings.Contains(text, "Edit progress") {
		t.Fatalf("save did not finish and close the form; screen:\n%s", text)
	}
	// Back in the list with the saved row selected: a green bar.
	table.Focus(func(tview.Primitive) {})
	if bg := backgroundOf(t, lib.Root(), "One Piece"); bg != tcell.ColorGreen {
		t.Fatalf("selected saved row background = %v, want a green bar", bg)
	}
	// With the cursor elsewhere it is green text.
	table.Blur()
	if c := colorOf(t, lib.Root(), "One Piece"); c != tcell.ColorGreen {
		t.Fatalf("saved row color without the cursor = %v, want green", c)
	}
}
