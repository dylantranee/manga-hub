package infra_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dylantranee/manga-hub/internal/catalog/infra"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
)

func openCatalogDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := infra.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func TestImportSeedFillsEmptyCatalog(t *testing.T) {
	db := openCatalogDB(t)
	ctx := context.Background()

	n, err := infra.ImportSeed(ctx, db, "testdata/seed.json")
	if err != nil || n != 2 {
		t.Fatalf("ImportSeed = %d, %v; want 2", n, err)
	}
	repo := infra.NewMangaRepository(db)
	m, err := repo.GetManga(ctx, "berserk")
	if err != nil {
		t.Fatalf("GetManga: %v", err)
	}
	if m.Title != "Berserk" || m.Author != "Kentarou Miura" || m.Status != "hiatus" ||
		m.TotalChapters != 380 || m.Description != "Struggler." ||
		len(m.Genres) != 2 || m.Genres[0] != "Action" || m.Genres[1] != "Drama" {
		t.Fatalf("berserk = %+v", m)
	}
}

func TestImportSeedSkipsNonEmptyCatalog(t *testing.T) {
	db := openCatalogDB(t)
	ctx := context.Background()
	if _, err := infra.ImportSeed(ctx, db, "testdata/seed.json"); err != nil {
		t.Fatalf("first import: %v", err)
	}
	repo := infra.NewMangaRepository(db)
	if _, err := repo.UpdateChapters(ctx, "one-piece", 1101); err != nil {
		t.Fatalf("UpdateChapters: %v", err)
	}

	n, err := infra.ImportSeed(ctx, db, "testdata/seed.json")
	if err != nil || n != 0 {
		t.Fatalf("second import = %d, %v; want 0", n, err)
	}
	all, err := repo.SearchManga(ctx, "", 100)
	if err != nil || len(all) != 2 {
		t.Fatalf("catalog has %d manga, %v; want 2", len(all), err)
	}
	m, err := repo.GetManga(ctx, "one-piece")
	if err != nil || m.TotalChapters != 1101 {
		t.Fatalf("one-piece total = %d, %v; want 1101 (update must survive)", m.TotalChapters, err)
	}
}

func TestImportSeedIgnoresMissingFileWhenCatalogPopulated(t *testing.T) {
	db := openCatalogDB(t)
	ctx := context.Background()
	if _, err := infra.ImportSeed(ctx, db, "testdata/seed.json"); err != nil {
		t.Fatalf("first import: %v", err)
	}

	n, err := infra.ImportSeed(ctx, db, filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || n != 0 {
		t.Fatalf("ImportSeed with missing file = %d, %v; want 0, nil", n, err)
	}
}

func TestImportSeedRejectsEmptySeedForEmptyCatalog(t *testing.T) {
	db := openCatalogDB(t)

	n, err := infra.ImportSeed(context.Background(), db, "testdata/empty.json")
	if err == nil {
		t.Fatalf("ImportSeed = %d, nil; want an error for a seed with no manga", n)
	}
}

// TestCommittedSeedMeetsSpec checks data/seed.json against F06-7: at least 30
// manga across at least 4 genres, each with a known chapter count.
func TestCommittedSeedMeetsSpec(t *testing.T) {
	raw, err := os.ReadFile("../../../data/seed.json")
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}
	var seed []infra.SeedManga
	if err := json.Unmarshal(raw, &seed); err != nil {
		t.Fatalf("parse seed: %v", err)
	}
	if len(seed) < 30 {
		t.Errorf("seed has %d manga, want at least 30", len(seed))
	}
	ids := map[string]bool{}
	genres := map[string]bool{}
	for _, m := range seed {
		if m.ID == "" || ids[m.ID] {
			t.Errorf("id %q is empty or duplicated", m.ID)
		}
		ids[m.ID] = true
		if m.TotalChapters <= 0 {
			t.Errorf("%s: total_chapters = %d, want > 0", m.ID, m.TotalChapters)
		}
		for _, g := range m.Genres {
			genres[g] = true
		}
	}
	if len(genres) < 4 {
		t.Errorf("seed has %d distinct genres, want at least 4", len(genres))
	}
	// The release demo (F04) updates one-piece, an ongoing series.
	if !ids["one-piece"] {
		t.Error("seed has no one-piece")
	}
	releasing := false
	for _, m := range seed {
		releasing = releasing || m.Status == "releasing"
	}
	if !releasing {
		t.Error("seed has no manga with status releasing")
	}

	// The whole file must also import cleanly.
	db := openCatalogDB(t)
	n, err := infra.ImportSeed(context.Background(), db, "../../../data/seed.json")
	if err != nil || n != len(seed) {
		t.Fatalf("ImportSeed = %d, %v; want %d", n, err, len(seed))
	}
}
