package domain

import (
	"context"
	"errors"
	"fmt"
)

// Manga is one catalog record.
type Manga struct {
	ID            string
	Title         string
	Author        string
	Genres        []string
	Status        string
	TotalChapters int
	Description   string
}

// Catalog errors. Adapters translate transport errors into these so callers
// never depend on gRPC status codes.
var (
	ErrNotFound        = errors.New("manga not found")
	ErrInvalidArgument = errors.New("invalid argument")
	ErrUnavailable     = errors.New("catalog unavailable")
)

// Release returns m with total chapters. A release only ever adds chapters, so
// it returns ErrInvalidArgument unless total exceeds the current count.
func (m Manga) Release(total int) (Manga, error) {
	if total <= m.TotalChapters {
		return Manga{}, fmt.Errorf("%w: total_chapters %d is not greater than current %d",
			ErrInvalidArgument, total, m.TotalChapters)
	}
	m.TotalChapters = total
	return m, nil
}

// Catalog is the backend's port to the catalog service.
type Catalog interface {
	SearchManga(ctx context.Context, query string, limit int) ([]Manga, error)
	GetManga(ctx context.Context, id string) (Manga, error)
	// UpdateChapters stores a release accepted by Manga.Release.
	UpdateChapters(ctx context.Context, id string, totalChapters int) (Manga, error)
}
