package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// Releaser runs the admin "new chapter released" use case on the backend:
// store the new count in the catalog service, then announce it.
type Releaser struct {
	catalog  domain.Catalog
	notifier domain.ChapterNotifier
	log      *slog.Logger
}

// NewReleaser wires the use case to its ports.
func NewReleaser(c domain.Catalog, n domain.ChapterNotifier, log *slog.Logger) *Releaser {
	return &Releaser{catalog: c, notifier: n, log: log}
}

// Release sets the manga's chapter count to total, or to the current count
// plus one when total is nil. Subscribers are notified only after the catalog
// accepted the update; a notification failure is logged and does not fail the
// release, because delivery is best-effort.
func (r *Releaser) Release(ctx context.Context, id string, total *int) (domain.Manga, error) {
	if id == "" {
		return domain.Manga{}, domain.ErrNotFound
	}

	var next int
	if total != nil {
		if *total <= 0 {
			return domain.Manga{}, fmt.Errorf("%w: total_chapters must be positive", domain.ErrInvalidRelease)
		}
		next = *total
	} else {
		current, err := r.catalog.Get(ctx, id)
		if err != nil {
			return domain.Manga{}, err
		}
		next = current.TotalChapters + 1
	}

	updated, err := r.catalog.UpdateChapters(ctx, id, next)
	if err != nil {
		return domain.Manga{}, err
	}

	ev := domain.ChapterReleased{MangaID: updated.ID, Title: updated.Title, TotalChapters: updated.TotalChapters}
	if err := r.notifier.NotifyChapterReleased(ctx, ev); err != nil {
		r.log.Warn("chapter release notification failed", "manga_id", ev.MangaID, "chapter", ev.TotalChapters, "err", err)
	}
	return updated, nil
}
