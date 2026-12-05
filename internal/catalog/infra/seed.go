package infra

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
)

// SeedManga is one record in the seed file (SEED_PATH), using the same field
// names as the HTTP manga object.
type SeedManga struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
}

// ImportSeed loads the JSON array at path into the manga table, but only when
// the table is empty, so restarts never duplicate or overwrite records. A
// populated catalog never reads the file, so it starts even without one. It
// returns how many manga were inserted: 0 means the table already had data.
// A seed with no manga for an empty catalog is an error.
func ImportSeed(ctx context.Context, db *sql.DB, path string) (int, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("catalog: seed: %w", err)
	}
	defer tx.Rollback()

	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM manga`).Scan(&n); err != nil {
		return 0, fmt.Errorf("catalog: seed: %w", err)
	}
	if n > 0 {
		return 0, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("catalog: seed: %w", err)
	}
	var records []SeedManga
	if err := json.Unmarshal(raw, &records); err != nil {
		return 0, fmt.Errorf("catalog: seed %s: %w", path, err)
	}
	if len(records) == 0 {
		return 0, fmt.Errorf("catalog: seed %s: no manga to import into an empty catalog", path)
	}
	for _, m := range records {
		genres, err := json.Marshal(nonNil(m.Genres))
		if err != nil {
			return 0, fmt.Errorf("catalog: seed %s: %w", m.ID, err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO manga (`+mangaColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.Title, m.Author, string(genres), m.Status, m.TotalChapters, m.Description); err != nil {
			return 0, fmt.Errorf("catalog: seed %s: %w", m.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("catalog: seed: %w", err)
	}
	return len(records), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
