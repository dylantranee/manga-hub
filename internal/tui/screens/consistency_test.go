package screens_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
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
	if text := draw(t, b.Root()); !strings.Contains(text, "2 results. Enter for details.") {
		t.Fatalf("result hint not drawn; screen:\n%s", text)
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

func TestLibrarySelectionBarOnlyWhileTableFocused(t *testing.T) {
	lib, table := showLibrary(t, `[
		{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":3,"total_chapters":1200,"version":1},
		{"manga_id":"berserk","title":"Berserk","status":"completed","current_chapter":9,"total_chapters":380,"version":2}]`)
	plain := backgroundOf(t, lib.Root(), "Berserk")
	if got := backgroundOf(t, lib.Root(), "One Piece"); got != plain {
		t.Fatalf("first row highlighted while the table lacks focus: %v vs %v", got, plain)
	}
	table.Focus(noop)
	if got := backgroundOf(t, lib.Root(), "One Piece"); got == plain {
		t.Fatal("first row not highlighted while the table has focus")
	}
	table.Blur()
	if got := backgroundOf(t, lib.Root(), "One Piece"); got != plain {
		t.Fatal("highlight kept after the table lost focus")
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
