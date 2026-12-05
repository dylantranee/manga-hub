package screens_test

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestLibraryEditFormFieldsAreVisible(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(120, 40)

	root := screens.NewLibrary(screens.Deps{}).Root()
	root.SetRect(0, 0, 120, 40)
	root.Draw(screen)
	screen.Show()

	cells, width, _ := screen.GetContents()
	var text strings.Builder
	for i, c := range cells {
		if i > 0 && i%width == 0 {
			text.WriteByte('\n')
		}
		if len(c.Runes) > 0 {
			text.WriteRune(c.Runes[0])
		} else {
			text.WriteByte(' ')
		}
	}
	for _, label := range []string{"Chapter", "Status", "Save", "Cancel"} {
		if !strings.Contains(text.String(), label) {
			t.Errorf("%q not drawn; screen:\n%s", label, text.String())
		}
	}
}
