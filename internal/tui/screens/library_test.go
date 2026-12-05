package screens_test

import (
	"strings"
	"testing"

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
