package domain

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Entry is one manga in a user's library. Version starts at 1 and increases by
// one on every progress update, so clients can ignore stale events.
type Entry struct {
	UserID         string
	MangaID        string
	Status         Status
	CurrentChapter int
	Version        int
	UpdatedAt      time.Time
}

// Library errors.
var (
	ErrAlreadyInLibrary = errors.New("manga already in library")
	ErrEntryNotFound    = errors.New("library entry not found")
	ErrInvalidChapter   = errors.New("invalid chapter")
	ErrInvalidStatus    = errors.New("invalid status")
)

// Repository stores library entries.
type Repository interface {
	// Add stores e with chapter 0 and version 1 and returns the stored entry.
	// An entry for the same user and manga is ErrAlreadyInLibrary.
	Add(ctx context.Context, e Entry) (Entry, error)
	// List returns the user's entries, oldest first.
	List(ctx context.Context, userID string) ([]Entry, error)
	// Get returns one entry, or ErrEntryNotFound.
	Get(ctx context.Context, userID, mangaID string) (Entry, error)
	// UpdateProgress sets the chapter and status and increases the version by
	// one in a single atomic write, returning the stored entry. An empty status
	// keeps the stored one. A missing entry is ErrEntryNotFound.
	UpdateProgress(ctx context.Context, userID, mangaID string, chapter int, status Status) (Entry, error)
}

// ValidateChapter returns a ChapterRangeError, which is ErrInvalidChapter,
// unless 0 <= chapter <= total.
func ValidateChapter(chapter, total int) error {
	if chapter < 0 || chapter > total {
		return ChapterRangeError{Total: total}
	}
	return nil
}

// ChapterRangeError reports the valid chapter range; errors.Is matches it
// with ErrInvalidChapter.
type ChapterRangeError struct {
	Total int
}

func (e ChapterRangeError) Error() string {
	return fmt.Sprintf("chapter must be between 0 and %d", e.Total)
}

// Is makes errors.Is(err, ErrInvalidChapter) true.
func (e ChapterRangeError) Is(target error) bool { return target == ErrInvalidChapter }
