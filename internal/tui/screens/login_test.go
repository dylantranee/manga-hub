package screens_test

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/screens"
)

func TestLoginResetClearsUsernameAndPassword(t *testing.T) {
	var focused tview.Primitive
	login := screens.NewLogin(screens.Deps{Focus: func(p tview.Primitive) { focused = p }})
	login.OnShow()
	focused.Focus(func(p tview.Primitive) { focused = p })

	typeText(focused, "alice")
	press(focused, tcell.KeyTab)
	typeText(focused, "secret")
	before := draw(t, login.Root())
	if !strings.Contains(before, "alice") || !strings.Contains(before, "******") {
		t.Fatalf("typed credentials not shown; screen:\n%s", before)
	}

	login.Reset()

	after := draw(t, login.Root())
	if strings.Contains(after, "alice") || strings.Contains(after, "*") {
		t.Errorf("credentials still shown after Reset; screen:\n%s", after)
	}
}
