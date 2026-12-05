package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/dylantranee/manga-hub/internal/catalog/app"
	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

type fakeCatalog struct {
	manga     domain.Manga
	getErr    error
	updateErr error
	updates   []int
}

func (f *fakeCatalog) Get(_ context.Context, id string) (domain.Manga, error) {
	if f.getErr != nil {
		return domain.Manga{}, f.getErr
	}
	if id != f.manga.ID {
		return domain.Manga{}, domain.ErrNotFound
	}
	return f.manga, nil
}

func (f *fakeCatalog) Search(context.Context, string, int) ([]domain.Manga, error) {
	return nil, nil
}

func (f *fakeCatalog) UpdateChapters(_ context.Context, id string, total int) (domain.Manga, error) {
	f.updates = append(f.updates, total)
	if f.updateErr != nil {
		return domain.Manga{}, f.updateErr
	}
	if id != f.manga.ID {
		return domain.Manga{}, domain.ErrNotFound
	}
	if total <= f.manga.TotalChapters {
		return domain.Manga{}, domain.ErrInvalidRelease
	}
	f.manga.TotalChapters = total
	return f.manga, nil
}

type fakeNotifier struct {
	events []domain.ChapterReleased
	err    error
}

func (f *fakeNotifier) NotifyChapterReleased(_ context.Context, ev domain.ChapterReleased) error {
	f.events = append(f.events, ev)
	return f.err
}

func onePiece() *fakeCatalog {
	return &fakeCatalog{manga: domain.Manga{ID: "one-piece", Title: "One Piece", TotalChapters: 1100}}
}

func newReleaser(c domain.Catalog, n domain.ChapterNotifier) *app.Releaser {
	return app.NewReleaser(c, n, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func intp(v int) *int { return &v }

func TestReleaseDefaultsToNextChapter(t *testing.T) {
	cat, notif := onePiece(), &fakeNotifier{}

	got, err := newReleaser(cat, notif).Release(context.Background(), "one-piece", nil)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got.TotalChapters != 1101 {
		t.Fatalf("total = %d, want 1101", got.TotalChapters)
	}
	want := []domain.ChapterReleased{{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}}
	if len(notif.events) != 1 || notif.events[0] != want[0] {
		t.Fatalf("events = %+v, want %+v", notif.events, want)
	}
}

func TestReleaseWithExplicitTotal(t *testing.T) {
	cat, notif := onePiece(), &fakeNotifier{}

	got, err := newReleaser(cat, notif).Release(context.Background(), "one-piece", intp(1105))
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got.TotalChapters != 1105 || len(notif.events) != 1 || notif.events[0].TotalChapters != 1105 {
		t.Fatalf("got %+v, events %+v", got, notif.events)
	}
}

func TestReleaseRejectsNonPositiveTotalWithoutCallingCatalog(t *testing.T) {
	for _, total := range []int{0, -3} {
		cat, notif := onePiece(), &fakeNotifier{}
		_, err := newReleaser(cat, notif).Release(context.Background(), "one-piece", intp(total))
		if !errors.Is(err, domain.ErrInvalidRelease) {
			t.Fatalf("total %d: err = %v, want ErrInvalidRelease", total, err)
		}
		if len(cat.updates) != 0 || len(notif.events) != 0 {
			t.Fatalf("total %d: catalog or notifier was called", total)
		}
	}
}

func TestReleaseRejectsEmptyID(t *testing.T) {
	cat, notif := onePiece(), &fakeNotifier{}
	if _, err := newReleaser(cat, notif).Release(context.Background(), "", nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if len(cat.updates) != 0 || len(notif.events) != 0 {
		t.Fatal("catalog or notifier was called")
	}
}

func TestReleaseFailureDoesNotNotify(t *testing.T) {
	cases := map[string]struct {
		cat   *fakeCatalog
		id    string
		total *int
		want  error
	}{
		"unknown manga":       {onePiece(), "nope", nil, domain.ErrNotFound},
		"not greater":         {onePiece(), "one-piece", intp(1100), domain.ErrInvalidRelease},
		"catalog down on get": {&fakeCatalog{getErr: domain.ErrUnavailable}, "one-piece", nil, domain.ErrUnavailable},
		"catalog down on update": {
			&fakeCatalog{manga: domain.Manga{ID: "one-piece", TotalChapters: 1}, updateErr: domain.ErrUnavailable},
			"one-piece", intp(2), domain.ErrUnavailable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			notif := &fakeNotifier{}
			_, err := newReleaser(tc.cat, notif).Release(context.Background(), tc.id, tc.total)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(notif.events) != 0 {
				t.Fatalf("notifier called: %+v", notif.events)
			}
		})
	}
}

func TestNotifierErrorDoesNotFailRelease(t *testing.T) {
	cat, notif := onePiece(), &fakeNotifier{err: errors.New("udp send failed")}

	got, err := newReleaser(cat, notif).Release(context.Background(), "one-piece", nil)
	if err != nil {
		t.Fatalf("Release returned %v, want nil (notification is best-effort)", err)
	}
	if got.TotalChapters != 1101 || len(notif.events) != 1 {
		t.Fatalf("got %+v, events %d", got, len(notif.events))
	}
}

// renamingCatalog returns a record that differs from what was sent, so the
// test can tell whether the event is built from the catalog's answer.
type renamingCatalog struct{ fakeCatalog }

func (r *renamingCatalog) UpdateChapters(_ context.Context, id string, total int) (domain.Manga, error) {
	return domain.Manga{ID: id, Title: "One Piece (updated)", TotalChapters: total + 10}, nil
}

func TestEventIsBuiltFromStoredRecord(t *testing.T) {
	cat := &renamingCatalog{fakeCatalog: *onePiece()}
	notif := &fakeNotifier{}

	got, err := newReleaser(cat, notif).Release(context.Background(), "one-piece", intp(1101))
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	want := domain.ChapterReleased{MangaID: "one-piece", Title: "One Piece (updated)", TotalChapters: 1111}
	if len(notif.events) != 1 || notif.events[0] != want {
		t.Fatalf("events = %+v, want %+v", notif.events, want)
	}
	if got.TotalChapters != 1111 || got.Title != want.Title {
		t.Fatalf("returned %+v, want the stored record", got)
	}
}

func TestNotifierErrorIsLogged(t *testing.T) {
	var buf bytes.Buffer
	rel := app.NewReleaser(onePiece(), &fakeNotifier{err: errors.New("udp send failed")}, slog.New(slog.NewTextHandler(&buf, nil)))
	if _, err := rel.Release(context.Background(), "one-piece", nil); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if out := buf.String(); !strings.Contains(out, "udp send failed") || !strings.Contains(out, "one-piece") {
		t.Fatalf("log = %q, want the error and manga id", out)
	}
}
