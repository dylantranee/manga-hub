package screens

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/libraryview"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

var statuses = []string{"plan-to-read", "reading", "completed"}

// Library lists the user's entries and edits progress. Keys: Enter on a row
// edits it, r reloads; in the editor Esc goes back to the list. Progress
// events from other sessions arrive through ApplyEvent.
type Library struct {
	deps     Deps
	model    libraryview.Model
	root     *tview.Flex
	table    *tview.Table
	form     *tview.Form
	chapter  *tview.InputField
	status   *tview.DropDown
	msg      *tview.TextView
	selected string // manga ID in the editor
	seq      int
	epoch    int // bumped by Reset; replies from before it are dropped
	// chosen is the manga ID of the row being edited or last saved, drawn in
	// green; "" when nothing is chosen.
	chosen string
	// tableFocused is true while the table has the cursor.
	tableFocused bool
}

// NewLibrary builds the Library screen.
func NewLibrary(d Deps) *Library {
	l := &Library{deps: d, msg: message()}
	// ↑ on the first row wraps to the last and ↓ on the last to the first,
	// as in the Browser's result list.
	l.table = tview.NewTable().SetSelectable(true, false).SetFixed(1, 0).SetWrapSelection(true, false)
	// The selection bar shows only while the table has the cursor, so it
	// never competes with the edit form.
	l.table.SetFocusFunc(func() {
		l.tableFocused = true
		l.table.SetSelectedStyle(tcell.StyleDefault)
		l.render()
	})
	l.table.SetBlurFunc(func() {
		l.tableFocused = false
		l.table.SetSelectedStyle(unfocusedSelection(l.table))
		l.render()
	})
	l.table.SetSelectedStyle(unfocusedSelection(l.table))
	l.table.SetSelectedFunc(func(row, _ int) { l.edit(row) })
	l.table.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyRune && ev.Rune() == 'r' {
			l.reload()
			return nil
		}
		return ev
	})
	l.table.SetBorder(true).SetTitle(" Entries ")

	l.chapter = tview.NewInputField().SetLabel("Chapter ").SetFieldWidth(8)
	l.status = tview.NewDropDown().SetLabel("Status ").SetOptions(statuses, nil)
	l.form = tview.NewForm().
		AddFormItem(l.chapter).
		AddFormItem(l.status).
		AddButton("Save", l.save).
		AddButton("Cancel", l.closeForm).
		SetHorizontal(true)
	l.form.SetCancelFunc(l.closeForm)
	// Form pads 1 row top and bottom by default, which leaves no room inside
	// the 3-row slot below.
	l.form.SetBorder(true).SetTitle(" Edit progress ").SetBorderPadding(0, 0, 1, 1)

	l.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(l.table, 0, 1, true).
		AddItem(l.form, 3, 0, false).
		AddItem(l.msg, 1, 0, false).
		AddItem(helpLine("Enter", "Edit selected", "r", "Reload", "Esc", "Back to list"), 1, 0, false)
	l.root.SetBorder(true).SetTitle(" My Library ")
	l.showForm(false)
	return l
}

// showForm shows the edit form only while an entry is being edited, so an
// empty form never sits under the table.
func (l *Library) showForm(show bool) {
	height := 0
	if show {
		height = 3
	}
	l.root.ResizeItem(l.form, height, 0)
}

// closeForm hides the form and returns to the list. Cancelling un-chooses
// the row; a save keeps it green.
func (l *Library) closeForm() {
	l.chosen = ""
	l.leaveForm()
}

func (l *Library) leaveForm() {
	l.render()
	l.showForm(false)
	l.deps.Focus(l.table)
}

func (l *Library) Name() string          { return tui.ScreenLibrary }
func (l *Library) Root() tview.Primitive { return l.root }

func (l *Library) OnShow() {
	l.deps.Focus(l.table)
	l.reload()
}

func (l *Library) reload() {
	l.seq++
	seq := l.seq
	showInfo(l.msg, "Loading…")
	async(l.deps, func(ctx context.Context) ([]api.Entry, error) {
		return l.deps.API.Library(ctx)
	}, func(entries []api.Entry, err error) {
		if seq != l.seq {
			return
		}
		if err != nil {
			l.deps.fail(l.msg, err)
			return
		}
		l.model.Set(entries)
		l.render()
		if len(entries) == 0 {
			showInfo(l.msg, "Your library is empty. Press F2, open a manga, then press a to add it.")
		} else {
			l.msg.SetText("")
		}
	})
}

// Reset forgets the shown entries and any pending load, for logout: the
// next user must not inherit this user's entries. UI goroutine only.
func (l *Library) Reset() {
	l.seq++
	l.epoch++
	l.selected, l.chosen = "", ""
	l.model.Set(nil)
	l.render()
	l.msg.SetText("")
	l.showForm(false)
}

// ApplyEvent shows a progress change from another session if its version is
// newer than the shown one. Call it on the UI goroutine (via Dispatch).
func (l *Library) ApplyEvent(ev syncclient.Event) {
	switch l.model.ApplyEvent(ev) {
	case libraryview.Applied:
		l.render()
		showInfo(l.msg, fmt.Sprintf("Synced from another session: %s chapter %d (%s)", ev.MangaID, ev.Chapter, ev.Status))
	case libraryview.Unknown:
		l.reload()
	case libraryview.Stale:
		l.deps.Log.Debug("stale progress event ignored", "manga_id", ev.MangaID, "version", ev.Version)
	}
}

// libraryColumns are the table's columns. Every column but Title has a fixed
// width, wide enough for its longest value (Status: "plan-to-read"), so the
// headers stay put whatever the entries hold; Title takes the spare width.
var libraryColumns = []struct {
	header string
	width  int
	right  bool // right-aligned, header included
}{
	{"Title", 0, false},
	{"Status", 12, false},
	{"Chapter", 7, true},
	{"Total", 5, true},
	{"Version", 7, true},
}

// libraryCell formats text for column c: padded to the column's width and
// preceded by a gap, except for Title.
func libraryCell(c int, text string) *tview.TableCell {
	col := libraryColumns[c]
	switch {
	case c == 0:
		return tview.NewTableCell(text).SetExpansion(1)
	case col.right:
		return tview.NewTableCell(fmt.Sprintf("  %*s", col.width, text))
	default:
		return tview.NewTableCell(fmt.Sprintf("  %-*s", col.width, text))
	}
}

func (l *Library) render() {
	row, _ := l.table.GetSelection()
	l.table.Clear()
	for c, col := range libraryColumns {
		l.table.SetCell(0, c, libraryCell(c, col.header).SetTextColor(tcell.ColorYellow).SetSelectable(false))
	}
	for i, e := range l.model.Entries() {
		values := []string{tview.Escape(e.Title), e.Status,
			strconv.Itoa(e.CurrentChapter), strconv.Itoa(e.TotalChapters), strconv.Itoa(e.Version)}
		for c, v := range values {
			cell := libraryCell(c, v)
			if e.MangaID == l.chosen {
				// The chosen row is green, as the joined room is on the
				// Discussion screen: green text, or a green bar with dark
				// text while the table has the cursor on it.
				cell.SetTextColor(tcell.ColorGreen)
				if l.tableFocused {
					cell.SetSelectedStyle(tcell.StyleDefault.Foreground(l.table.GetBackgroundColor()).Background(tcell.ColorGreen))
				} else {
					cell.SetSelectedStyle(tcell.StyleDefault.Foreground(tcell.ColorGreen).Background(l.table.GetBackgroundColor()))
				}
			}
			l.table.SetCell(i+1, c, cell)
		}
	}
	// tview loops forever moving the selection when no row is selectable, so
	// a table with only the header row is not selectable at all.
	n := l.table.GetRowCount()
	l.table.SetSelectable(n > 1, false)
	if n > 1 {
		l.table.Select(min(max(row, 1), n-1), 0)
	}
}

func (l *Library) edit(row int) {
	entries := l.model.Entries()
	if row < 1 || row > len(entries) {
		return
	}
	e := entries[row-1]
	l.selected = e.MangaID
	l.chapter.SetText(strconv.Itoa(e.CurrentChapter))
	l.status.SetCurrentOption(max(slices.Index(statuses, e.Status), 0))
	l.form.SetTitle(" Edit progress: " + tview.Escape(e.Title) + " ")
	l.form.SetFocus(0)
	l.chosen = e.MangaID
	l.render()
	l.showForm(true)
	l.deps.Focus(l.form)
}

func (l *Library) save() {
	if l.selected == "" {
		showInfo(l.msg, "Select an entry first (Enter on a row).")
		return
	}
	chapter, err := strconv.Atoi(l.chapter.GetText())
	if err != nil {
		l.msg.SetText("[red]Chapter must be a whole number.[-]")
		return
	}
	_, status := l.status.GetCurrentOption()
	id, epoch := l.selected, l.epoch
	showInfo(l.msg, "Saving…")
	async(l.deps, func(ctx context.Context) (api.Entry, error) {
		return l.deps.API.UpdateProgress(ctx, id, chapter, status)
	}, func(e api.Entry, err error) {
		if epoch != l.epoch {
			return
		}
		if err != nil {
			l.deps.fail(l.msg, err)
			return
		}
		l.model.Upsert(e)
		l.render()
		showInfo(l.msg, fmt.Sprintf("Saved: chapter %d, %s (version %d)", e.CurrentChapter, e.Status, e.Version))
		l.leaveForm()
	})
}
