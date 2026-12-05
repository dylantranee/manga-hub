package app

import (
	"context"
	"log/slog"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// ReleaseChapters is the admin "new chapter" use case: update the catalog,
// drop the cached record, then notify subscribers.
type ReleaseChapters struct {
	catalog  domain.Catalog
	notifier domain.ChapterNotifier
	cache    domain.MangaCache
	log      *slog.Logger
}

// NewReleaseChapters wires the use case. A nil cache disables invalidation.
func NewReleaseChapters(c domain.Catalog, n domain.ChapterNotifier, cache domain.MangaCache, log *slog.Logger) *ReleaseChapters {
	return &ReleaseChapters{catalog: c, notifier: n, cache: cache, log: log}
}

// Release sets id's chapter count to total. Subscribers are notified only once
// the catalog has accepted the change.
func (uc *ReleaseChapters) Release(ctx context.Context, id string, total int) (domain.Manga, error) {
	m, err := uc.catalog.UpdateChapters(ctx, id, total)
	if err != nil {
		return domain.Manga{}, err
	}
	if uc.cache != nil {
		if err := uc.cache.Delete(ctx, m.ID); err != nil {
			// The stale copy expires after CACHE_TTL; the release has succeeded.
			uc.log.Warn("manga cache invalidation failed", "manga_id", m.ID, "err", err)
		}
	}
	ev := domain.ChapterReleased{MangaID: m.ID, Title: m.Title, TotalChapters: m.TotalChapters}
	if err := uc.notifier.NotifyChapterReleased(ctx, ev); err != nil {
		// Notifications are best-effort: the release itself has succeeded.
		uc.log.Warn("chapter release notification failed", "manga_id", m.ID, "err", err)
	}
	return m, nil
}
