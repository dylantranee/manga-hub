package infra

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// Search limits: a non-positive limit means DefaultSearchLimit; larger
// limits are capped at MaxSearchLimit.
const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 100
)

// Migrate creates the catalog's manga table if it does not exist.
func Migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS manga (
			id             TEXT PRIMARY KEY,
			title          TEXT NOT NULL,
			author         TEXT NOT NULL DEFAULT '',
			genres         TEXT NOT NULL DEFAULT '[]',
			status         TEXT NOT NULL DEFAULT '',
			total_chapters INTEGER NOT NULL DEFAULT 0,
			description    TEXT NOT NULL DEFAULT ''
		)`)
	if err != nil {
		return fmt.Errorf("catalog: migrate: %w", err)
	}
	return nil
}

// MangaRepository implements domain.Catalog on the catalog's SQLite database.
type MangaRepository struct {
	db *sql.DB
}

// NewMangaRepository returns a repository on db; call Migrate first.
func NewMangaRepository(db *sql.DB) *MangaRepository {
	return &MangaRepository{db: db}
}

var _ domain.Catalog = (*MangaRepository)(nil)

const mangaColumns = `id, title, author, genres, status, total_chapters, description`

// SearchManga returns manga whose title or author contains query literally,
// ignoring ASCII case, ordered by title. An empty query matches everything.
func (r *MangaRepository) SearchManga(ctx context.Context, query string, limit int) ([]domain.Manga, error) {
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	limit = min(limit, MaxSearchLimit)
	// SQLite's LIKE ignores case for ASCII letters only; other characters
	// match exactly as typed.
	pattern := "%" + escapeLike(query) + "%"
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+mangaColumns+` FROM manga
		WHERE title LIKE ?1 ESCAPE '\' OR author LIKE ?1 ESCAPE '\'
		ORDER BY title COLLATE NOCASE, id
		LIMIT ?2`, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("catalog: search: %w", err)
	}
	defer rows.Close()
	out := []domain.Manga{}
	for rows.Next() {
		m, err := scanManga(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("catalog: search: %w", err)
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanManga(s scanner) (domain.Manga, error) {
	var m domain.Manga
	var genres string
	if err := s.Scan(&m.ID, &m.Title, &m.Author, &genres, &m.Status, &m.TotalChapters, &m.Description); err != nil {
		return domain.Manga{}, err
	}
	if err := json.Unmarshal([]byte(genres), &m.Genres); err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: manga %s: genres: %w", m.ID, err)
	}
	return m, nil
}

// escapeLike escapes LIKE wildcards so query is matched literally.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// GetManga returns one manga, or domain.ErrNotFound.
func (r *MangaRepository) GetManga(ctx context.Context, id string) (domain.Manga, error) {
	return getManga(ctx, r.db, id)
}

func getManga(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (domain.Manga, error) {
	m, err := scanManga(q.QueryRowContext(ctx, `SELECT `+mangaColumns+` FROM manga WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Manga{}, fmt.Errorf("%w: %s", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: get %s: %w", id, err)
	}
	return m, nil
}

// UpdateChapters sets total_chapters to total and returns the updated manga.
// The check and the write are one UPDATE, so two concurrent releases cannot
// both pass with the same count. It returns domain.ErrNotFound for an unknown
// id and domain.ErrInvalidArgument when total is not greater than the current
// count.
func (r *MangaRepository) UpdateChapters(ctx context.Context, id string, total int) (domain.Manga, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: update %s: %w", id, err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE manga SET total_chapters = ? WHERE id = ? AND total_chapters < ?`, total, id, total)
	if err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: update %s: %w", id, err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: update %s: %w", id, err)
	}
	m, err := getManga(ctx, tx, id)
	if err != nil {
		return domain.Manga{}, err
	}
	if changed == 0 {
		return domain.Manga{}, fmt.Errorf("%w: total_chapters %d is not greater than current %d",
			domain.ErrInvalidArgument, total, m.TotalChapters)
	}
	if err := tx.Commit(); err != nil {
		return domain.Manga{}, fmt.Errorf("catalog: update %s: %w", id, err)
	}
	return m, nil
}
