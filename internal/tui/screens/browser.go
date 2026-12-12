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
// clears it; Tab moves to the results; Enter on a result opens Details.
type Browser struct {
	deps    Deps
	details *Details
	root    *tview.Flex
	query   *tview.InputField
	results *tview.Table
	msg     *tview.TextView
	manga   []api.Manga
	owned   map[string]bool // manga IDs already in the user's library
	seq     int             // ignores replies to searches superseded by a newer one
	loaded  bool            // the first visit after login has shown the opening list
}

// NewBrowser builds the Browser screen; selecting a result opens details.
func NewBrowser(d Deps, details *Details) *Browser {
	b := &Browser{deps: d, details: details, msg: message()}
	b.query = tview.NewInputField().SetLabel("Search: ")
	b.query.SetDoneFunc(func(key tcell.Key) {
		switch key {
		case tcell.KeyEnter:
			b.search()
		case tcell.KeyTab:
			// Arrows stay inside a box; Tab and Esc move between boxes.
			if len(b.manga) > 0 {
				d.Focus(b.results)
			}
		}
	})
	// Title and Author columns, laid out like the Library table. ↑/↓ wrap,
	// and the selection bar shows only while the table has the cursor.
	b.results = tview.NewTable().SetFixed(1, 0).SetWrapSelection(true, false)
	b.results.SetFocusFunc(func() { b.results.SetSelectedStyle(tcell.StyleDefault) })
	b.results.SetBlurFunc(func() { b.results.SetSelectedStyle(unfocusedSelection(b.results)) })
	b.results.SetSelectedStyle(unfocusedSelection(b.results))
	b.results.SetSelectedFunc(func(row, _ int) { b.open(row - 1) })
	b.results.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyTab || ev.Key() == tcell.KeyEscape {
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
		AddItem(helpLine("Enter", "Search/Open", "Ctrl+U", "Clear search", "Tab", "Results", "Esc", "Back to search"), 1, 0, false)
	b.root.SetBorder(true).SetTitle(" Manga Browser ")
	b.render(false)
	return b
}

// browserPage is how many results one search shows.
const browserPage = 20

// authorWidth fits the longest seeded author ("Muneyuki Kaneshiro");
// ownedWidth fits the "In library" header.
const (
	authorWidth = 20
	ownedWidth  = 10
)

// render draws the header and one row per result. keepSelection keeps the
// selected row when only the In library marks changed; new results start at
// the first row. A table with only the
// header is not selectable, because tview loops forever moving the
// selection when no row can be selected.
func (b *Browser) render(keepSelection bool) {
	row := 1
	if keepSelection {
		row, _ = b.results.GetSelection()
	}
	b.results.Clear()
	header := func(text string) *tview.TableCell {
		return tview.NewTableCell(text).SetTextColor(tcell.ColorYellow).SetSelectable(false)
	}
	b.results.SetCell(0, 0, header("Title").SetExpansion(1))
	b.results.SetCell(0, 1, header(fmt.Sprintf("  %-*s", authorWidth, "Author")))
	b.results.SetCell(0, 2, header(fmt.Sprintf("  %-*s", ownedWidth, "In library")))
	for i, m := range b.manga {
		mark := ""
		if b.owned[m.ID] {
			mark = "✓"
		}
		b.results.SetCell(i+1, 0, tview.NewTableCell(tview.Escape(m.Title)).SetExpansion(1))
		b.results.SetCell(i+1, 1, tview.NewTableCell(tview.Escape(fmt.Sprintf("  %-*s", authorWidth, m.Author))))
		b.results.SetCell(i+1, 2, tview.NewTableCell(fmt.Sprintf("  %-*s", ownedWidth, mark)))
	}
	b.results.SetSelectable(len(b.manga) > 0, false)
	if len(b.manga) > 0 {
		b.results.Select(min(max(row, 1), len(b.manga)), 0)
	}
}

func (b *Browser) Name() string          { return tui.ScreenBrowser }
func (b *Browser) Root() tview.Primitive { return collapsingFlex{b.root, b.msg} }

// OnShow focuses Search. The first visit after login also lists the
// catalog's first page, as an empty search, without moving the cursor.
func (b *Browser) OnShow() {
	b.deps.Focus(b.query)
	if !b.loaded {
		b.loaded = true
		b.run(false)
		return
	}
	// Back from Details or Library: the library may have changed.
	b.refreshOwned()
}

// refreshOwned reloads which results are in the library and redraws the
// In library column. A failed load keeps the previous marks.
func (b *Browser) refreshOwned() {
	seq := b.seq
	async(b.deps, func(ctx context.Context) (map[string]bool, error) {
		return b.loadOwned(ctx)
	}, func(owned map[string]bool, err error) {
		if seq != b.seq || err != nil {
			return
		}
		b.owned = owned
		b.render(true)
	})
}

func (b *Browser) loadOwned(ctx context.Context) (map[string]bool, error) {
	entries, err := b.deps.API.Library(ctx)
	if err != nil {
		return nil, err
	}
	owned := make(map[string]bool, len(entries))
	for _, e := range entries {
		owned[e.MangaID] = true
	}
	return owned, nil
}

// Reset clears the screen for logout, so the next login lists again.
func (b *Browser) Reset() {
	b.seq++
	b.loaded = false
	b.manga, b.owned = nil, nil
	b.query.SetText("")
	b.render(false)
	b.msg.SetText("")
}

func (b *Browser) search() { b.run(true) }

// run searches for the query; focusResults moves the cursor to the results,
// as a search the user started does.
func (b *Browser) run(focusResults bool) {
	q := b.query.GetText()
	b.seq++
	seq := b.seq
	showInfo(b.msg, "Searching…")
	type result struct {
		found []api.Manga
		owned map[string]bool
	}
	async(b.deps, func(ctx context.Context) (result, error) {
		// One more than a page tells whether the results were cut off.
		found, err := b.deps.API.SearchLimit(ctx, q, browserPage+1)
		if err != nil {
			return result{}, err
		}
		// The In library marks are a hint: without them the results still show.
		owned, _ := b.loadOwned(ctx)
		return result{found, owned}, nil
	}, func(r result, err error) {
		if seq != b.seq {
			return
		}
		if err != nil {
			b.deps.fail(b.msg, err)
			return
		}
		found := r.found
		truncated := len(found) > browserPage
		if truncated {
			found = found[:browserPage]
		}
		b.manga, b.owned = found, r.owned
		b.render(false)
		switch {
		case len(found) == 0:
			showInfo(b.msg, "No results.")
			return
		case truncated:
			showInfo(b.msg, fmt.Sprintf("Showing the first %d. Refine your search.", browserPage))
		default:
			b.msg.SetText("")
		}
		if focusResults {
			b.deps.Focus(b.results)
		}
	})
}

func (b *Browser) open(i int) {
	if i < 0 || i >= len(b.manga) {
		return
	}
	b.details.Open(b.manga[i].ID)
	_ = b.deps.Nav.Show(tui.ScreenDetails)
}
