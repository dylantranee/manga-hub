package domain

import (
	"context"
	"errors"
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
}
