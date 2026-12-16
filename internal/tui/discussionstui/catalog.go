package discussionstui

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
)

const general = "general"

// firstRoomRow is General's row, below the COMMUNITY heading.
const firstRoomRow = 1

type roomChoice struct {
	id    string
	title string
}

func (s *Screen) loadCatalog(run *loginRun) {
	if run != nil && !s.loaded {
		s.loaded = true
		s.search()
	}
}

func (s *Screen) cancelCatalogSearch() {
	s.querySeq++
	if s.cancelSearch != nil {
		s.cancelSearch()
		s.cancelSearch = nil
	}
}

func (s *Screen) search() {
	run := s.current()
	if run == nil {
		return
	}
	s.cancelCatalogSearch()
	ctx, cancel := context.WithCancel(run.ctx)
	s.cancelSearch = cancel
	seq, query := s.querySeq, strings.TrimSpace(s.query.GetText())
	s.catalog.SetText("Searching the catalog…")

	s.mu.Lock()
	if s.closed || s.active != run {
		s.mu.Unlock()
		cancel()
		return
	}
	s.workers.Add(1)
	s.mu.Unlock()
	s.deps.Guard.Go(func() {
		defer s.workers.Done()
		found, err := s.deps.API.Search(ctx, query)
		if ctx.Err() != nil {
			return
		}
		s.deps.Dispatch.Dispatch(func() {
			if s.current() != run || s.querySeq != seq {
				return
			}
			s.cancelCatalogSearch()
			s.applySearch(query, found, err)
			// Results take the focus from the search box so ↑/↓ pick a room.
			if s.query.HasFocus() {
				s.focus(s.rooms)
			}
		})
	})
}

func (s *Screen) applySearch(query string, found []api.Manga, err error) {
	if err != nil {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized && s.deps.Expired != nil {
			s.deps.Expired()
			return
		}
		s.deps.Log.Debug("discussion catalog search failed", "err", err)
		s.renderRooms(nil, false)
		s.catalog.SetText("Catalog unavailable. General is still available.")
		return
	}

	choices := make([]roomChoice, 0, len(found))
	seen := map[string]bool{general: true}
	for _, manga := range found {
		if seen[manga.ID] || !discussionclient.ValidRoomID(manga.ID) {
			continue
		}
		seen[manga.ID] = true
		title := displayText(manga.Title)
		if title == "" {
			title = manga.ID
		}
		choices = append(choices, roomChoice{id: manga.ID, title: title})
		s.titles[manga.ID] = title
	}
	// A search for something selects its first match; the full list keeps
	// the room that was selected before.
	s.renderRooms(choices, query != "")

	// The line stays empty when rooms were found; it only reports problems.
	var parts []string
	if len(choices) == 0 {
		parts = append(parts, "No manga rooms found.")
	}
	if len(found) != len(choices) {
		parts = append(parts, "Some IDs cannot be used.")
	}
	s.catalog.SetText(strings.Join(parts, " "))
}

// renderRooms lists General and the manga rooms. The selection stays on the
// room selected before, or on General; with firstMatch it moves to the first
// manga room instead.
func (s *Screen) renderRooms(manga []roomChoice, firstMatch bool) {
	selected, _ := s.rooms.GetSelection()
	previous := s.rows[selected].id
	s.rooms.Clear()
	s.rows = map[int]roomChoice{1: {id: general, title: "General"}}
	heading := func(row int, label string) {
		s.rooms.SetCell(row, 0, tview.NewTableCell(label).SetSelectable(false).SetTextColor(tcell.ColorYellow))
	}
	heading(0, "COMMUNITY")
	heading(2, "MANGA DISCUSSIONS")
	selected = firstRoomRow
	for i, choice := range manga {
		row := i + 3
		s.rows[row] = choice
		if choice.id == previous && !firstMatch {
			selected = row
		}
	}
	if firstMatch && len(manga) > 0 {
		selected = 3
	}
	s.paintRooms()
	// tview keeps following the last row once it was visible, which would
	// open a fresh list scrolled to the bottom; start new rooms at the top.
	s.rooms.ScrollToBeginning()
	s.rooms.Select(selected, 0)
}

// paintRooms writes each room's cell and shows the joined room in green.
// The selection bar is drawn only while the list has the cursor, so it
// always marks where ↑/↓ act; otherwise the selected row looks like the rest.
func (s *Screen) paintRooms() {
	for row, choice := range s.rows {
		color := tview.Styles.PrimaryTextColor
		if choice.id == s.joined {
			color = tcell.ColorGreen
		}
		// Expansion stretches the column to the list width, so the selection
		// bar covers the whole line, not just the longest title.
		cell := tview.NewTableCell(tview.Escape(choice.title)).SetTextColor(color).SetExpansion(1)
		if !s.listFocused {
			cell.SetSelectedStyle(tcell.StyleDefault.Foreground(color).Background(s.rooms.GetBackgroundColor()))
		}
		s.rooms.SetCell(row, 0, cell)
	}
}

func (s *Screen) title(id string) string {
	if id == general {
		return "General"
	}
	if title := s.titles[id]; title != "" {
		return title
	}
	return id
}
