package screens_test

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestBrowserHelpLineNamesCtrlUAndItClearsTheSearch(t *testing.T) {
	var focused tview.Primitive
	b := screens.NewBrowser(screens.Deps{Focus: func(p tview.Primitive) { focused = p }}, nil)
	b.OnShow()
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
