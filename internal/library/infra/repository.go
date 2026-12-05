package infra

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/dylantranee/manga-hub/internal/library/domain"
)

// Migrate creates the user_library table if it does not exist. It references
// identity's users table, so run identity's Migrate first.
func Migrate(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS user_library (
		user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		manga_id        TEXT NOT NULL,
		status          TEXT NOT NULL CHECK (status IN ('plan-to-read', 'reading', 'completed')),
		current_chapter INTEGER NOT NULL DEFAULT 0,
		version         INTEGER NOT NULL DEFAULT 1,
		updated_at      TEXT NOT NULL,
		PRIMARY KEY (user_id, manga_id)
	)`)
	if err != nil {
		return fmt.Errorf("library: migrate user_library: %w", err)
	}
	return nil
}

// Repository stores library entries in the SQLite user_library table.
type Repository struct {
	db *sql.DB
}

// NewRepository returns a repository on db; run Migrate first.
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

var _ domain.Repository = (*Repository)(nil)

const entryColumns = `user_id, manga_id, status, current_chapter, version, updated_at`

// Add inserts e at chapter 0, version 1. The primary key on (user_id, manga_id)
// turns a duplicate, even a concurrent one, into domain.ErrAlreadyInLibrary.
func (r *Repository) Add(ctx context.Context, e domain.Entry) (domain.Entry, error) {
	e.CurrentChapter, e.Version, e.UpdatedAt = 0, 1, now()
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO user_library (`+entryColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		e.UserID, e.MangaID, string(e.Status), e.CurrentChapter, e.Version, e.UpdatedAt.Format(time.RFC3339))
	if err != nil {
		var se sqlite3.Error
		if errors.As(err, &se) && se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey {
			return domain.Entry{}, domain.ErrAlreadyInLibrary
		}
		// A foreign-key failure (no users row) stays a 500: the user comes from a verified token, and accounts are never deleted.
		return domain.Entry{}, fmt.Errorf("library: insert entry: %w", err)
	}
	return e, nil
}

// List returns userID's entries in the order they were added.
func (r *Repository) List(ctx context.Context, userID string) ([]domain.Entry, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+entryColumns+` FROM user_library WHERE user_id = ? ORDER BY rowid`, userID)
	if err != nil {
		return nil, fmt.Errorf("library: list entries: %w", err)
	}
	defer rows.Close()
	var out []domain.Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library: list entries: %w", err)
	}
	return out, nil
}

// Get returns domain.ErrEntryNotFound when userID has no entry for mangaID.
func (r *Repository) Get(ctx context.Context, userID, mangaID string) (domain.Entry, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+entryColumns+` FROM user_library WHERE user_id = ? AND manga_id = ?`, userID, mangaID)
	return entryOrNotFound(row)
}

// UpdateProgress writes chapter and status (an empty status keeps the stored
// one) and increments version in one UPDATE ... RETURNING, so concurrent
// updates each get a distinct version and none overwrites another's status.
func (r *Repository) UpdateProgress(ctx context.Context, userID, mangaID string, chapter int, status domain.Status) (domain.Entry, error) {
	row := r.db.QueryRowContext(ctx,
		`UPDATE user_library SET current_chapter = ?, status = COALESCE(NULLIF(?, ''), status), version = version + 1, updated_at = ?
		 WHERE user_id = ? AND manga_id = ? RETURNING `+entryColumns,
		chapter, string(status), now().Format(time.RFC3339), userID, mangaID)
	return entryOrNotFound(row)
}

func entryOrNotFound(row *sql.Row) (domain.Entry, error) {
	e, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Entry{}, domain.ErrEntryNotFound
	}
	if err != nil {
		return domain.Entry{}, fmt.Errorf("library: entry: %w", err)
	}
	return e, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanEntry(s scanner) (domain.Entry, error) {
	var (
		e       domain.Entry
		status  string
		updated string
	)
	if err := s.Scan(&e.UserID, &e.MangaID, &status, &e.CurrentChapter, &e.Version, &updated); err != nil {
		return domain.Entry{}, err
	}
	e.Status = domain.Status(status)
	t, err := time.Parse(time.RFC3339, updated)
	if err != nil {
		return domain.Entry{}, fmt.Errorf("library: entry %s/%s updated_at: %w", e.UserID, e.MangaID, err)
	}
	e.UpdatedAt = t
	return e, nil
}

func now() time.Time { return time.Now().UTC().Truncate(time.Second) }
