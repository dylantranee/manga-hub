package app

import (
	"context"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// Discovery is the reader-facing catalog use case: search and details.
type Discovery struct {
	catalog domain.Catalog
}

// NewDiscovery wires the use case.
func NewDiscovery(c domain.Catalog) *Discovery {
	return &Discovery{catalog: c}
}

// Search returns up to limit records matching query.
func (uc *Discovery) Search(ctx context.Context, query string, limit int) ([]domain.Manga, error) {
	return uc.catalog.SearchManga(ctx, query, limit)
}

// Details returns one record. hit reports whether it came from the cache.
func (uc *Discovery) Details(ctx context.Context, id string) (m domain.Manga, hit bool, err error) {
	m, err = uc.catalog.GetManga(ctx, id)
	return m, false, err
}
