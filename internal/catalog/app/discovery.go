package app

import (
	"context"
	"log/slog"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// Discovery is the reader-facing catalog use case: search and details.
type Discovery struct {
	catalog domain.Catalog
	cache   domain.MangaCache
	log     *slog.Logger
}

// NewDiscovery wires the use case. A nil cache disables caching.
func NewDiscovery(c domain.Catalog, cache domain.MangaCache, log *slog.Logger) *Discovery {
	return &Discovery{catalog: c, cache: cache, log: log}
}

// Search returns up to limit records matching query. Results are not cached.
func (uc *Discovery) Search(ctx context.Context, query string, limit int) ([]domain.Manga, error) {
	return uc.catalog.SearchManga(ctx, query, limit)
}

// Details returns one record, cache-aside: a cached copy if there is one
// (hit is true), otherwise the catalog's record, which is then cached. Cache
// failures are logged and treated as a miss; they never fail the request.
func (uc *Discovery) Details(ctx context.Context, id string) (m domain.Manga, hit bool, err error) {
	if uc.cache != nil {
		m, ok, err := uc.cache.Get(ctx, id)
		if err != nil {
			uc.log.Warn("manga cache read failed, using catalog", "manga_id", id, "err", err)
		} else if ok {
			return m, true, nil
		}
	}
	m, err = uc.catalog.GetManga(ctx, id)
	if err != nil {
		return domain.Manga{}, false, err
	}
	if uc.cache != nil {
		if err := uc.cache.Set(ctx, m); err != nil {
			uc.log.Warn("manga cache write failed", "manga_id", id, "err", err)
		}
	}
	return m, false, nil
}
