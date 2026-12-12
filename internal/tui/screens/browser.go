package screens

import (
	"context"
	"fmt"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// Browser searches the catalog. Enter in the search box searches; Ctrl+U
// clears it; Down or Tab moves to the results; Enter on a result opens Details.
type Browser struct {
	deps    Deps
	details *Details
	root    *tview.Flex
	query   *tview.InputField
	results *tview.List
	msg     *tview.TextView
	manga   []api.Manga
	seq     int // ignores replies to searches superseded by a newer one
}

// NewBrowser builds the Browser screen; selecting a result opens details.
func NewBrowser(d Deps, details *Details) *Browser {
	b := &Browser{deps: d, details: details, msg: message()}
	b.query = tview.NewInputField().SetLabel("Search: ")
	b.query.SetDoneFunc(func(key tcell.Key) {
		switch key {
		case tcell.KeyEnter:
			b.search()
		case tcell.KeyTab, tcell.KeyDown:
			if b.results.GetItemCount() > 0 {
				d.Focus(b.results)
			}
		}
	})
	// The highlight shows only while the list has the cursor.
	b.results = tview.NewList().ShowSecondaryText(false).SetHighlightFullLine(true).SetSelectedFocusOnly(true)
	b.results.SetSelectedFunc(func(i int, _, _ string, _ rune) { b.open(i) })
	b.results.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyTab || ev.Key() == tcell.KeyEscape ||
			(ev.Key() == tcell.KeyUp && b.results.GetCurrentItem() == 0) {
			d.Focus(b.query)
			return nil
		}
		return ev
	})
	b.results.SetBorder(true).SetTitle(" Results ")
	b.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(b.query, 1, 0, true).
		AddItem(b.msg, 1, 0, false).
		AddItem(b.results, 0, 1, false).
		AddItem(helpLine("Enter", "Search", "Ctrl+U", "Clear search", "Down", "Results", "Esc", "Back to search"), 1, 0, false)
	b.root.SetBorder(true).SetTitle(" Manga Browser ")
	return b
}

func (b *Browser) Name() string          { return tui.ScreenBrowser }
func (b *Browser) Root() tview.Primitive { return b.root }
func (b *Browser) OnShow()               { b.deps.Focus(b.query) }

func (b *Browser) search() {
	q := b.query.GetText()
	b.seq++
	seq := b.seq
	showInfo(b.msg, "Searching…")
	async(b.deps, func(ctx context.Context) ([]api.Manga, error) {
		return b.deps.API.Search(ctx, q)
	}, func(found []api.Manga, err error) {
		if seq != b.seq {
			return
		}
		if err != nil {
			b.deps.fail(b.msg, err)
			return
		}
		b.manga = found
		b.results.Clear()
		for _, m := range found {
			b.results.AddItem(tview.Escape(fmt.Sprintf("%s (%s)", m.Title, m.Author)), "", 0, nil)
		}
		if len(found) == 0 {
			showInfo(b.msg, "No results.")
			return
		}
		showInfo(b.msg, fmt.Sprintf("%d results. Enter for details.", len(found)))
		b.deps.Focus(b.results)
	})
}

func (b *Browser) open(i int) {
	if i < 0 || i >= len(b.manga) {
		return
	}
	b.details.Open(b.manga[i].ID)
	_ = b.deps.Nav.Show(tui.ScreenDetails)
}
