package libraryview_test

import (
	"testing"

	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/libraryview"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

func shown() *libraryview.Model {
	m := &libraryview.Model{}
	m.Set([]api.Entry{
		{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 25, TotalChapters: 1100, Version: 2},
		{MangaID: "naruto", Title: "Naruto", Status: "completed", CurrentChapter: 700, TotalChapters: 700, Version: 5},
	})
	return m
}

func onePiece(t *testing.T, m *libraryview.Model) api.Entry {
	t.Helper()
	for _, e := range m.Entries() {
		if e.MangaID == "one-piece" {
			return e
		}
	}
	t.Fatal("one-piece not shown")
	return api.Entry{}
}

func TestNewerEventIsApplied(t *testing.T) {
	m := shown()

	got := m.ApplyEvent(syncclient.Event{MangaID: "one-piece", Chapter: 30, Status: "completed", Version: 3})

	if got != libraryview.Applied {
		t.Fatalf("outcome = %v, want Applied", got)
	}
	want := api.Entry{MangaID: "one-piece", Title: "One Piece", Status: "completed", CurrentChapter: 30, TotalChapters: 1100, Version: 3}
	if e := onePiece(t, m); e != want {
		t.Fatalf("entry = %+v, want %+v", e, want)
	}
}

func TestEventWithEqualOrOlderVersionIsIgnored(t *testing.T) {
	for _, version := range []int{2, 1} {
		m := shown()

		got := m.ApplyEvent(syncclient.Event{MangaID: "one-piece", Chapter: 99, Status: "completed", Version: version})

		if got != libraryview.Stale {
			t.Errorf("version %d: outcome = %v, want Stale", version, got)
		}
		if e := onePiece(t, m); e.CurrentChapter != 25 || e.Status != "reading" || e.Version != 2 {
			t.Errorf("version %d: entry changed to %+v", version, e)
		}
	}
}

func TestEventForMangaNotShownIsUnknown(t *testing.T) {
	m := shown()

	got := m.ApplyEvent(syncclient.Event{MangaID: "bleach", Chapter: 1, Status: "reading", Version: 2})

	if got != libraryview.Unknown {
		t.Fatalf("outcome = %v, want Unknown", got)
	}
	if n := len(m.Entries()); n != 2 {
		t.Fatalf("%d entries shown, want 2 (unchanged)", n)
	}
}

func TestReloadWithOlderVersionKeepsNewerEvent(t *testing.T) {
	m := shown()
	m.ApplyEvent(syncclient.Event{MangaID: "one-piece", Chapter: 30, Status: "reading", Version: 3})

	// A GET /api/library answered before the update was committed.
	m.Set([]api.Entry{
		{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 25, TotalChapters: 1100, Version: 2},
		{MangaID: "naruto", Title: "Naruto", Status: "completed", CurrentChapter: 700, TotalChapters: 700, Version: 5},
	})

	if e := onePiece(t, m); e.CurrentChapter != 30 || e.Version != 3 {
		t.Fatalf("entry = %+v, want chapter 30 version 3 kept", e)
	}
}

func TestReloadWithNewerVersionReplacesAndDropsRemoved(t *testing.T) {
	m := shown()

	m.Set([]api.Entry{
		{MangaID: "one-piece", Title: "One Piece", Status: "completed", CurrentChapter: 1100, TotalChapters: 1100, Version: 9},
	})

	got := m.Entries()
	want := api.Entry{MangaID: "one-piece", Title: "One Piece", Status: "completed", CurrentChapter: 1100, TotalChapters: 1100, Version: 9}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("entries = %+v, want only %+v", got, want)
	}
}

func TestUpsertAddsNewEntryAndReplacesOnlyWithNewerVersion(t *testing.T) {
	m := shown()

	if got := m.Upsert(api.Entry{MangaID: "bleach", Title: "Bleach", Status: "plan-to-read", TotalChapters: 686, Version: 1}); got != libraryview.Applied {
		t.Fatalf("adding bleach: outcome = %v, want Applied", got)
	}
	if n := len(m.Entries()); n != 3 {
		t.Fatalf("%d entries, want 3", n)
	}
	if got := m.Upsert(api.Entry{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 10, TotalChapters: 1100, Version: 2}); got != libraryview.Stale {
		t.Fatalf("same version: outcome = %v, want Stale", got)
	}
	if got := m.Upsert(api.Entry{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 26, TotalChapters: 1100, Version: 3}); got != libraryview.Applied {
		t.Fatalf("newer version: outcome = %v, want Applied", got)
	}
	if e := onePiece(t, m); e.CurrentChapter != 26 || e.Version != 3 {
		t.Fatalf("entry = %+v, want chapter 26 version 3", e)
	}
}
