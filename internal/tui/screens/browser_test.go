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

func TestBrowserHelpLineNamesCtrlUAndItClearsTheSearch(t *testing.T) {
	var focused tview.Primitive
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"manga":[]}`)
	}))
	t.Cleanup(srv.Close)
	ui := make(uiQueue, 1)
	b := screens.NewBrowser(screens.Deps{
		API: api.New(srv.URL, tui.NewSession(), 5*time.Second), Dispatch: ui, Guard: &tui.Guard{},
		Focus: func(p tview.Primitive) { focused = p },
	}, nil)
	b.OnShow()
	ui.next(t) // the opening list
	typeText(focused, "one piece")
	if text := draw(t, b.Root()); !strings.Contains(text, "Search: one piece") {
		t.Fatalf("typed query not drawn; screen:\n%s", text)
	}

	press(focused, tcell.KeyCtrlU)

	text := draw(t, b.Root())
	if strings.Contains(text, "one piece") {
		t.Errorf("Ctrl+U left the query; screen:\n%s", text)
	}
	if !strings.Contains(text, "Ctrl+U Clear search") {
		t.Errorf("help line does not mention Ctrl+U; screen:\n%s", text)
	}
}
