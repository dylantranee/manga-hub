package screens_test

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestHelpLinesShowKeysInYellowAndLabelsPlain(t *testing.T) {
	cases := []struct {
		screen     string
		root       tview.Primitive
		key, label string
	}{
		{"Browser", screens.NewBrowser(screens.Deps{}, nil).Root(), "Ctrl+U", "Clear search"},
		{"Library", screens.NewLibrary(screens.Deps{}).Root(), "Enter", "Edit selected"},
		{"Details", screens.NewDetails(screens.Deps{}).Root(), "Esc", "Back"},
	}
	for _, c := range cases {
		if got := colorOf(t, c.root, c.key+" "+c.label); got != tcell.ColorYellow {
			t.Errorf("%s: key %q colour = %v, want yellow", c.screen, c.key, got)
		}
		if got := colorOf(t, c.root, c.label); got == tcell.ColorYellow {
			t.Errorf("%s: label %q is yellow too", c.screen, c.label)
		}
	}
}
