package domain

import (
	"context"
	"errors"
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

// Catalog is the backend's port to the catalog service.
type Catalog interface {
	SearchManga(ctx context.Context, query string, limit int) ([]Manga, error)
	GetManga(ctx context.Context, id string) (Manga, error)
	// UpdateChapters sets a new total; it must exceed the current count.
	UpdateChapters(ctx context.Context, id string, totalChapters int) (Manga, error)
}
