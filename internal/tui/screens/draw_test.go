package screens_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// draw renders p on a 120x40 simulated terminal and returns the screen text.
func draw(t *testing.T, p tview.Primitive) string {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(120, 40)
	p.SetRect(0, 0, 120, 40)
	p.Draw(screen)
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
	return text.String()
}

// typeText sends s as key presses to p, which must hold focus.
func typeText(p tview.Primitive, s string) {
	handle := p.InputHandler()
	for _, r := range s {
		handle(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone), func(tview.Primitive) {})
	}
}

// press sends one special key to p.
func press(p tview.Primitive, k tcell.Key) {
	p.InputHandler()(tcell.NewEventKey(k, 0, tcell.ModNone), func(tview.Primitive) {})
}

// colorOf renders p on a 120x40 simulated terminal and returns the
// foreground colour of the first cell of the first occurrence of s.
func colorOf(t *testing.T, p tview.Primitive, s string) tcell.Color {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(120, 40)
	p.SetRect(0, 0, 120, 40)
	p.Draw(screen)
	screen.Show()

	cells, _, _ := screen.GetContents()
	var text strings.Builder
	for _, c := range cells {
		if len(c.Runes) > 0 {
			text.WriteRune(c.Runes[0])
		} else {
			text.WriteByte(' ')
		}
	}
	// One rune per cell, so the rune offset of s is its cell index.
	idx := strings.Index(text.String(), s)
	if idx < 0 {
		t.Fatalf("%q not drawn", s)
	}
	fg, _, _ := cells[utf8.RuneCountInString(text.String()[:idx])].Style.Decompose()
	return fg
}

// backgroundOf renders p on a 120x40 simulated terminal and returns the
// background colour of the first cell of the first occurrence of s.
func backgroundOf(t *testing.T, p tview.Primitive, s string) tcell.Color {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(120, 40)
	p.SetRect(0, 0, 120, 40)
	p.Draw(screen)
	screen.Show()

	cells, _, _ := screen.GetContents()
	var text strings.Builder
	for _, c := range cells {
		if len(c.Runes) > 0 {
			text.WriteRune(c.Runes[0])
		} else {
			text.WriteByte(' ')
		}
	}
	idx := strings.Index(text.String(), s)
	if idx < 0 {
		t.Fatalf("%q not drawn", s)
	}
	_, bg, _ := cells[utf8.RuneCountInString(text.String()[:idx])].Style.Decompose()
	return bg
}
