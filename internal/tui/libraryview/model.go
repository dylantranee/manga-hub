// Package libraryview holds the Library screen's state without any widgets:
// the shown entries and the version rule for live updates (docs/CONTRACTS.md:
// clients ignore an event whose version is not newer than what they show).
// It is not safe for concurrent use; the Library screen touches it only on
// the UI goroutine.
package libraryview

import (
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

// Outcome says what an update did to the shown entries.
type Outcome int

const (
	// Applied: the update was newer (or a new entry) and is now shown.
	Applied Outcome = iota
	// Stale: its version was not newer than the shown entry's; ignored.
	Stale
	// Unknown: the event is for a manga not shown; ignored. The screen
	// reloads the list, since an event carries no title or total.
	Unknown
)

func (o Outcome) String() string {
	switch o {
	case Applied:
		return "applied"
	case Stale:
		return "stale"
	}
	return "unknown"
}

// Model is the ordered list of shown library entries.
type Model struct {
	entries []api.Entry
}

// Set replaces the shown entries, for example after GET /api/library. The
// new list decides which manga are shown and in what order, but where the
// shown entry has a higher version (a live event that arrived while the
// list was loading) the shown entry is kept.
func (m *Model) Set(entries []api.Entry) {
	next := make([]api.Entry, len(entries))
	for i, e := range entries {
		if j := m.index(e.MangaID); j >= 0 && m.entries[j].Version > e.Version {
			e = m.entries[j]
		}
		next[i] = e
	}
	m.entries = next
}

// Entries returns a copy of the shown entries in display order.
func (m *Model) Entries() []api.Entry {
	return append([]api.Entry(nil), m.entries...)
}

func (m *Model) index(mangaID string) int {
	for i, e := range m.entries {
		if e.MangaID == mangaID {
			return i
		}
	}
	return -1
}

// ApplyEvent applies a progress_updated event only if its version is newer
// than the shown entry's.
func (m *Model) ApplyEvent(ev syncclient.Event) Outcome {
	i := m.index(ev.MangaID)
	if i < 0 {
		return Unknown
	}
	e := &m.entries[i]
	if ev.Version <= e.Version {
		return Stale
	}
	e.CurrentChapter, e.Status, e.Version = ev.Chapter, ev.Status, ev.Version
	return Applied
}

// Upsert shows an entry returned by the backend (add or progress response):
// a new manga is appended; a shown one is replaced only by a newer version.
func (m *Model) Upsert(entry api.Entry) Outcome {
	i := m.index(entry.MangaID)
	if i < 0 {
		m.entries = append(m.entries, entry)
		return Applied
	}
	if entry.Version <= m.entries[i].Version {
		return Stale
	}
	m.entries[i] = entry
	return Applied
}
