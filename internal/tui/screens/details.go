package screens

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// Details shows one manga. Keys: a adds it to the library, Esc goes back to
// the Browser.
type Details struct {
	deps   Deps
	root   *tview.Flex
	body   *tview.TextView
	cache  *tview.TextView
	msg    *tview.TextView
	id     string
	title  string // of the loaded manga, for messages
	loaded bool
	seq    int
}

// NewDetails builds the Details screen.
func NewDetails(d Deps) *Details {
	v := &Details{deps: d, msg: message(), cache: message()}
	v.body = tview.NewTextView().SetDynamicColors(true).SetWordWrap(true)
	v.body.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch {
		case ev.Key() == tcell.KeyEscape:
			_ = d.Nav.Show(tui.ScreenBrowser)
			return nil
		case ev.Key() == tcell.KeyRune && ev.Rune() == 'a':
			v.add()
			return nil
		}
		return ev
	})
	v.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(v.body, 0, 1, true).
		AddItem(v.msg, 1, 0, false).
		AddItem(tview.NewFlex().
			AddItem(helpLine("a", "Add to library", "Esc", "Back"), 0, 1, false).
			AddItem(v.cache, 16, 0, false), 1, 0, false)
	v.root.SetBorder(true).SetTitle(" Manga Details ")
	return v
}

// Open selects the manga to show next time the screen is shown.
func (v *Details) Open(id string) { v.id = id }

func (v *Details) Name() string          { return tui.ScreenDetails }
func (v *Details) Root() tview.Primitive { return v.root }

func (v *Details) OnShow() {
	v.deps.Focus(v.body)
	v.loaded = false
	v.msg.SetText("")
	v.cache.SetText("")
	if v.id == "" {
		v.body.SetText("Pick a manga in the Browser first.")
		return
	}
	v.body.SetText("Loading…")
	v.seq++
	seq, id := v.seq, v.id
	type result struct {
		m     api.Manga
		cache string
	}
	async(v.deps, func(ctx context.Context) (result, error) {
		m, cache, err := v.deps.API.Details(ctx, id)
		return result{m, cache}, err
	}, func(r result, err error) {
		if seq != v.seq {
			return
		}
		if err != nil {
			v.body.SetText("")
			v.deps.fail(v.msg, err)
			return
		}
		v.loaded = true
		v.title = r.m.Title
		v.body.SetText(render(r.m))
		if r.cache != "" {
			v.cache.SetText("X-Cache: " + r.cache)
		}
	})
}

func render(m api.Manga) string {
	e := tview.Escape
	var b strings.Builder
	fmt.Fprintf(&b, "[::b]%s[::-]\n\n", e(m.Title))
	fmt.Fprintf(&b, "Author:         %s\n", e(m.Author))
	fmt.Fprintf(&b, "Genres:         %s\n", e(strings.Join(m.Genres, ", ")))
	fmt.Fprintf(&b, "Status:         %s\n", e(m.Status))
	fmt.Fprintf(&b, "Total chapters: %d\n\n", m.TotalChapters)
	b.WriteString(e(m.Description))
	return b.String()
}

func (v *Details) add() {
	if !v.loaded {
		return
	}
	id := v.id
	showInfo(v.msg, "Adding…")
	async(v.deps, func(ctx context.Context) (api.Entry, error) {
		return v.deps.API.AddToLibrary(ctx, id, "")
	}, func(e api.Entry, err error) {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Code == "already_in_library" {
			showError(v.msg, errors.New(titleOr(v.title, id)+" is already in your library."))
			return
		}
		if err != nil {
			v.deps.fail(v.msg, err)
			return
		}
		showSuccess(v.msg, fmt.Sprintf("Added %s to your library as %s.", titleOr(e.Title, e.MangaID), e.Status))
	})
}
