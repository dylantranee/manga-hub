package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/library/app"
	"github.com/dylantranee/manga-hub/internal/library/domain"
)

// failingRepo is the repository port with one entry; every write fails.
type failingRepo struct {
	domain.Repository
	err error
}

func (r failingRepo) Get(_ context.Context, userID, mangaID string) (domain.Entry, error) {
	return domain.Entry{UserID: userID, MangaID: mangaID, Status: domain.StatusReading, Version: 1, UpdatedAt: time.Now()}, nil
}

func (r failingRepo) UpdateProgress(context.Context, string, string, int, domain.Status) (domain.Entry, error) {
	return domain.Entry{}, r.err
}

type oneManga struct{ catalogdomain.Catalog }

func (oneManga) GetManga(_ context.Context, id string) (catalogdomain.Manga, error) {
	return catalogdomain.Manga{ID: id, Title: "One Piece", TotalChapters: 1100}, nil
}

type recordingPublisher struct{ events []domain.ProgressUpdated }

func (p *recordingPublisher) PublishProgress(_ context.Context, ev domain.ProgressUpdated) error {
	p.events = append(p.events, ev)
	return nil
}

func TestUpdateProgressPublishesNothingWhenWriteFails(t *testing.T) {
	dbErr := errors.New("disk I/O error")
	pub := &recordingPublisher{}
	uc := app.NewLibrary(failingRepo{err: dbErr}, oneManga{}, pub, slog.New(slog.NewTextHandler(io.Discard, nil)))

	_, err := uc.UpdateProgress(context.Background(), app.Progress{
		UserID: "u_1", MangaID: "one-piece", Chapter: 25, Status: domain.StatusReading, OriginSessionID: "s_1",
	})
	if !errors.Is(err, dbErr) {
		t.Fatalf("err = %v, want %v", err, dbErr)
	}
	if len(pub.events) != 0 {
		t.Fatalf("published %+v after a failed write, want nothing", pub.events)
	}
}
