package domain

import (
	"context"
	"errors"
)

// Domain errors. Infra adapters wrap their transport errors so callers can
// match these with errors.Is while the original cause stays available.
var (
	ErrNotFound       = errors.New("manga not found")
	ErrInvalidRelease = errors.New("invalid chapter release")
	ErrUnavailable    = errors.New("catalog unavailable")
)

// Manga is a catalog record. The catalog service's SQLite database is its
// source of truth.
type Manga struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
}

// Catalog is the backend's port to the catalog service.
type Catalog interface {
	Get(ctx context.Context, id string) (Manga, error)
	Search(ctx context.Context, query string, limit int) ([]Manga, error)
	UpdateChapters(ctx context.Context, id string, totalChapters int) (Manga, error)
}

// ChapterReleased is raised after a chapter release has been stored.
type ChapterReleased struct {
	MangaID       string
	Title         string
	TotalChapters int
}

// ChapterNotifier announces releases to subscribers. Delivery is best-effort:
// an error is logged by the caller and never undoes the release.
type ChapterNotifier interface {
	NotifyChapterReleased(ctx context.Context, ev ChapterReleased) error
}
