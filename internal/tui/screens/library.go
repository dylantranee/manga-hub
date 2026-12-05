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
}

// NewLibrary builds the Library screen.
func NewLibrary(d Deps) *Library {
	l := &Library{deps: d, msg: message()}
	l.table = tview.NewTable().SetSelectable(true, false).SetFixed(1, 0)
	l.table.SetSelectedFunc(func(row, _ int) { l.edit(row) })
	l.table.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyRune && ev.Rune() == 'r' {
			l.reload()
			return nil
		}
		return ev
	})
	l.table.SetBorder(true).SetTitle(" My Library ")

	l.chapter = tview.NewInputField().SetLabel("Chapter ").SetFieldWidth(8)
	l.status = tview.NewDropDown().SetLabel("Status ").SetOptions(statuses, nil)
	l.form = tview.NewForm().
		AddFormItem(l.chapter).
		AddFormItem(l.status).
		AddButton("Save", l.save).
		AddButton("Cancel", func() { d.Focus(l.table) }).
		SetHorizontal(true)
	l.form.SetCancelFunc(func() { d.Focus(l.table) })
	// Form pads 1 row top and bottom by default, which leaves no room inside
	// the 3-row slot below.
	l.form.SetBorder(true).SetTitle(" Edit progress ").SetBorderPadding(0, 0, 1, 1)

	l.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(l.table, 0, 1, true).
		AddItem(l.form, 3, 0, false).
		AddItem(l.msg, 1, 0, false).
		AddItem(tview.NewTextView().SetText("Enter Edit selected   r Reload   Esc Back to list"), 1, 0, false)
	return l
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
	showInfo(l.msg, "Loading...")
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
			showInfo(l.msg, "Your library is empty; add manga from Details.")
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
	l.selected = ""
	l.model.Set(nil)
	l.render()
	l.msg.SetText("")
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

func (l *Library) render() {
	row, _ := l.table.GetSelection()
	l.table.Clear()
	for c, h := range []string{"Title", "Status", "Chapter", "Total", "Version"} {
		l.table.SetCell(0, c, tview.NewTableCell(h).SetTextColor(tcell.ColorYellow).SetSelectable(false))
	}
	// Title takes the spare width even with no entries, so the headers sit
	// where they will be once rows arrive.
	l.table.GetCell(0, 0).SetExpansion(1)
	for i, e := range l.model.Entries() {
		r := i + 1
		l.table.SetCell(r, 0, tview.NewTableCell(tview.Escape(e.Title)).SetExpansion(1))
		l.table.SetCell(r, 1, tview.NewTableCell(e.Status))
		l.table.SetCell(r, 2, tview.NewTableCell(strconv.Itoa(e.CurrentChapter)).SetAlign(tview.AlignRight))
		l.table.SetCell(r, 3, tview.NewTableCell(strconv.Itoa(e.TotalChapters)).SetAlign(tview.AlignRight))
		l.table.SetCell(r, 4, tview.NewTableCell(strconv.Itoa(e.Version)).SetAlign(tview.AlignRight))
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
	l.deps.Focus(l.form)
}

func (l *Library) save() {
	if l.selected == "" {
		showInfo(l.msg, "Select an entry first (Enter on a row).")
		return
	}
	chapter, err := strconv.Atoi(l.chapter.GetText())
	if err != nil {
		l.msg.SetText("[red]Chapter must be a whole number[-]")
		return
	}
	_, status := l.status.GetCurrentOption()
	id, epoch := l.selected, l.epoch
	showInfo(l.msg, "Saving...")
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
		l.deps.Focus(l.table)
	})
}
