package screens_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestLibraryEditFormFieldsAreVisible(t *testing.T) {
	text := draw(t, screens.NewLibrary(screens.Deps{}).Root())
	for _, label := range []string{"Chapter", "Status", "Save", "Cancel"} {
		if !strings.Contains(text, label) {
			t.Errorf("%q not drawn; screen:\n%s", label, text)
		}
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

// loadedLibrary shows the Library against a backend that returns entries
// (a JSON array) and returns the header row as drawn.
func loadedLibrary(t *testing.T, entries string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"entries":`+entries+`}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	lib := screens.NewLibrary(screens.Deps{
		API:      api.New(srv.URL, tui.NewSession(), 5*time.Second),
		Dispatch: ui,
		Focus:    func(tview.Primitive) {},
		Guard:    &tui.Guard{},
	})
	lib.OnShow()
	ui.next(t)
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
