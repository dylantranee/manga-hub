package transport_test

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/catalog/infra"
	"github.com/dylantranee/manga-hub/internal/catalog/transport"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// newCatalog starts the catalog gRPC server over bufconn, backed by a fresh
// SQLite file seeded from testdata/catalog.json, and returns a client for it.
func newCatalog(t *testing.T) *infra.CatalogClient {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := infra.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := infra.ImportSeed(context.Background(), db, "testdata/catalog.json"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	lis := bufconn.Listen(1 << 20)
	s := grpc.NewServer()
	catalogv1.RegisterCatalogServiceServer(s, transport.NewCatalogServer(infra.NewMangaRepository(db)))
	go s.Serve(lis)
	t.Cleanup(s.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return infra.NewCatalogClient(conn, 2*time.Second)
}

func ids(list []domain.Manga) []string {
	out := []string{}
	for _, m := range list {
		out = append(out, m.ID)
	}
	return out
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestServerSearchMatchesTitleCaseInsensitively(t *testing.T) {
	c := newCatalog(t)

	got, err := c.SearchManga(context.Background(), "PIECE", 10)
	if err != nil {
		t.Fatalf("SearchManga: %v", err)
	}
	if !sameIDs(ids(got), []string{"one-piece"}) {
		t.Fatalf("ids = %v, want [one-piece]", ids(got))
	}
	want := domain.Manga{
		ID: "one-piece", Title: "One Piece", Author: "Eiichiro Oda",
		Genres: []string{"Action", "Adventure"}, Status: "releasing",
		TotalChapters: 1100, Description: "Pirates.",
	}
	m := got[0]
	if m.Title != want.Title || m.Author != want.Author || m.Status != want.Status ||
		m.TotalChapters != want.TotalChapters || m.Description != want.Description ||
		!sameIDs(m.Genres, want.Genres) {
		t.Fatalf("manga = %+v, want %+v", m, want)
	}
}

func TestServerSearchMatchesAuthorCaseInsensitively(t *testing.T) {
	c := newCatalog(t)

	got, err := c.SearchManga(context.Background(), "arakawa", 10)
	if err != nil {
		t.Fatalf("SearchManga: %v", err)
	}
	if !sameIDs(ids(got), []string{"fullmetal-alchemist"}) {
		t.Fatalf("ids = %v, want [fullmetal-alchemist]", ids(got))
	}
}

func TestServerSearchMatchesWildcardCharactersLiterally(t *testing.T) {
	c := newCatalog(t)
	cases := map[string][]string{
		"100%": {"100-percent"},
		"_":    {"zero-day"},
	}
	for q, want := range cases {
		got, err := c.SearchManga(context.Background(), q, 10)
		if err != nil {
			t.Fatalf("SearchManga(%q): %v", q, err)
		}
		if !sameIDs(ids(got), want) {
			t.Errorf("SearchManga(%q) ids = %v, want %v", q, ids(got), want)
		}
	}
}

func TestServerSearchMatchesNonASCIITitleWithExactCase(t *testing.T) {
	c := newCatalog(t)

	got, err := c.SearchManga(context.Background(), "Ōoku", 10)
	if err != nil {
		t.Fatalf("SearchManga: %v", err)
	}
	if !sameIDs(ids(got), []string{"ooku"}) {
		t.Fatalf("ids = %v, want [ooku]", ids(got))
	}
}

func TestServerSearchWithNoMatchReturnsEmptyList(t *testing.T) {
	c := newCatalog(t)

	got, err := c.SearchManga(context.Background(), "no such manga", 10)
	if err != nil {
		t.Fatalf("SearchManga: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ids = %v, want none", ids(got))
	}
}

func TestServerGetMangaUnknownIDIsNotFound(t *testing.T) {
	c := newCatalog(t)

	_, err := c.GetManga(context.Background(), "no-such-id")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if got, want := err.Error(), "manga not found: no-such-id"; got != want {
		t.Fatalf("err text = %q, want %q", got, want)
	}
}

func TestServerUpdateChaptersNotGreaterIsInvalidAndKeepsCount(t *testing.T) {
	c := newCatalog(t)
	ctx := context.Background()

	wantText := map[int]string{
		1100: "invalid argument: total_chapters 1100 is not greater than current 1100",
		1099: "invalid argument: total_chapters 1099 is not greater than current 1100",
	}
	for _, total := range []int{1100, 1099} {
		_, err := c.UpdateChapters(ctx, "one-piece", total)
		if !errors.Is(err, domain.ErrInvalidArgument) {
			t.Fatalf("UpdateChapters(%d) err = %v, want ErrInvalidArgument", total, err)
		}
		if err.Error() != wantText[total] {
			t.Fatalf("UpdateChapters(%d) err text = %q, want %q", total, err.Error(), wantText[total])
		}
	}
	got, err := c.GetManga(ctx, "one-piece")
	if err != nil || got.TotalChapters != 1100 {
		t.Fatalf("after rejected updates: total = %d, %v; want 1100", got.TotalChapters, err)
	}
}

func TestServerConcurrentReleasesOfSameCountAcceptOnlyOne(t *testing.T) {
	c := newCatalog(t)
	ctx := context.Background()

	const clients = 8
	start := make(chan struct{})
	errs := make(chan error, clients)
	for range clients {
		go func() {
			<-start
			_, err := c.UpdateChapters(ctx, "one-piece", 1101)
			errs <- err
		}()
	}
	close(start)
	accepted := 0
	for range clients {
		switch err := <-errs; {
		case err == nil:
			accepted++
		case !errors.Is(err, domain.ErrInvalidArgument):
			t.Errorf("UpdateChapters err = %v, want nil or ErrInvalidArgument", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted releases = %d, want 1", accepted)
	}
}

func TestServerUpdateChaptersStoresAndReturnsNewCount(t *testing.T) {
	c := newCatalog(t)
	ctx := context.Background()

	updated, err := c.UpdateChapters(ctx, "one-piece", 1101)
	if err != nil {
		t.Fatalf("UpdateChapters: %v", err)
	}
	if updated.ID != "one-piece" || updated.Title != "One Piece" || updated.TotalChapters != 1101 {
		t.Fatalf("updated = %+v, want one-piece with 1101 chapters", updated)
	}
	got, err := c.GetManga(ctx, "one-piece")
	if err != nil || got.TotalChapters != 1101 {
		t.Fatalf("GetManga total = %d, %v; want 1101", got.TotalChapters, err)
	}
}

func TestServerRejectsInvalidArguments(t *testing.T) {
	c := newCatalog(t)
	ctx := context.Background()
	calls := map[string]func() error{
		"GetManga empty id":          func() error { _, err := c.GetManga(ctx, ""); return err },
		"UpdateChapters empty id":    func() error { _, err := c.UpdateChapters(ctx, "", 5); return err },
		"UpdateChapters zero":        func() error { _, err := c.UpdateChapters(ctx, "one-piece", 0); return err },
		"UpdateChapters negative":    func() error { _, err := c.UpdateChapters(ctx, "one-piece", -1); return err },
		"SearchManga negative limit": func() error { _, err := c.SearchManga(ctx, "piece", -1); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, domain.ErrInvalidArgument) {
			t.Errorf("%s: err = %v, want ErrInvalidArgument", name, err)
		}
	}
}

func TestServerUpdateChaptersUnknownIDIsNotFound(t *testing.T) {
	c := newCatalog(t)

	_, err := c.UpdateChapters(context.Background(), "no-such-id", 5)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
