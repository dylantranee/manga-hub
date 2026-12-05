package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/dylantranee/manga-hub/internal/catalog/app"
	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// fakeCatalog records its arguments and answers with the catalog's canonical
// record, which differs from the request (canonical id, its own count), so
// tests can tell which one the use case reports.
type fakeCatalog struct {
	domain.Catalog
	err      error
	gotID    string
	gotTotal int
}

func (f *fakeCatalog) UpdateChapters(_ context.Context, id string, total int) (domain.Manga, error) {
	f.gotID, f.gotTotal = id, total
	if f.err != nil {
		return domain.Manga{}, f.err
	}
	return domain.Manga{ID: "one-piece", Title: "One Piece", TotalChapters: 1101}, nil
}

type fakeNotifier struct {
	events []domain.ChapterReleased
	err    error
}

func (f *fakeNotifier) NotifyChapterReleased(_ context.Context, ev domain.ChapterReleased) error {
	f.events = append(f.events, ev)
	return f.err
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestReleaseNotifiesAfterCatalogAcceptsIt(t *testing.T) {
	n := &fakeNotifier{}
	cat := &fakeCatalog{}
	uc := app.NewReleaseChapters(cat, n, nil, quiet)

	m, err := uc.Release(context.Background(), "ONE-PIECE", 1101)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if cat.gotID != "ONE-PIECE" || cat.gotTotal != 1101 {
		t.Fatalf("catalog called with (%q, %d)", cat.gotID, cat.gotTotal)
	}
	if m.ID != "one-piece" || m.TotalChapters != 1101 {
		t.Fatalf("manga = %+v, want the catalog's record", m)
	}
	want := []domain.ChapterReleased{{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}}
	if len(n.events) != 1 || n.events[0] != want[0] {
		t.Fatalf("events = %+v, want %+v", n.events, want)
	}
}

func TestReleaseDoesNotNotifyWhenCatalogRejects(t *testing.T) {
	for _, catErr := range []error{domain.ErrNotFound, domain.ErrInvalidArgument, domain.ErrUnavailable} {
		n := &fakeNotifier{}
		uc := app.NewReleaseChapters(&fakeCatalog{err: catErr}, n, nil, quiet)

		if _, err := uc.Release(context.Background(), "one-piece", 1101); !errors.Is(err, catErr) {
			t.Errorf("err = %v, want %v", err, catErr)
		}
		if len(n.events) != 0 {
			t.Errorf("catalog error %v: notifier called %d times", catErr, len(n.events))
		}
	}
}

func TestReleaseSucceedsWhenNotifierFails(t *testing.T) {
	n := &fakeNotifier{err: errors.New("udp down")}
	uc := app.NewReleaseChapters(&fakeCatalog{}, n, nil, quiet)

	m, err := uc.Release(context.Background(), "one-piece", 1101)
	if err != nil {
		t.Fatalf("Release: %v, want nil (notifications are best-effort)", err)
	}
	if m.ID != "one-piece" || m.TotalChapters != 1101 {
		t.Fatalf("manga = %+v", m)
	}
}
