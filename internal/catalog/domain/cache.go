package domain

import "context"

// MangaCache is a best-effort store of manga records keyed by ID, used
// cache-aside in front of Catalog.GetManga. Callers treat any error as a
// miss: the catalog stays the source of truth.
type MangaCache interface {
	// Get returns the cached record and true, or false on a miss.
	Get(ctx context.Context, id string) (Manga, bool, error)
	Set(ctx context.Context, m Manga) error
	Delete(ctx context.Context, id string) error
}
