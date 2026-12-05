package infra_test

import (
	"context"
	"database/sql"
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
