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

type fakeCatalog struct {
	domain.Catalog
	updated domain.Manga
	err     error
}

func (f *fakeCatalog) UpdateChapters(_ context.Context, id string, total int) (domain.Manga, error) {
	if f.err != nil {
		return domain.Manga{}, f.err
	}
	return domain.Manga{ID: id, Title: "One Piece", TotalChapters: total}, nil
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
	uc := app.NewReleaseChapters(&fakeCatalog{}, n, quiet)

	m, err := uc.Release(context.Background(), "one-piece", 1101)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if m.TotalChapters != 1101 {
		t.Fatalf("manga = %+v", m)
	}
	want := []domain.ChapterReleased{{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}}
	if len(n.events) != 1 || n.events[0] != want[0] {
		t.Fatalf("events = %+v, want %+v", n.events, want)
	}
}

func TestReleaseDoesNotNotifyWhenCatalogRejects(t *testing.T) {
	for _, catErr := range []error{domain.ErrNotFound, domain.ErrInvalidArgument, domain.ErrUnavailable} {
		n := &fakeNotifier{}
		uc := app.NewReleaseChapters(&fakeCatalog{err: catErr}, n, quiet)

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
	uc := app.NewReleaseChapters(&fakeCatalog{}, n, quiet)

	if _, err := uc.Release(context.Background(), "one-piece", 1101); err != nil {
		t.Fatalf("Release: %v, want nil (notifications are best-effort)", err)
	}
}
