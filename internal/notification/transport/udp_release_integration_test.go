package transport_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	cataloginfra "github.com/dylantranee/manga-hub/internal/catalog/infra"
	catalogtransport "github.com/dylantranee/manga-hub/internal/catalog/transport"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// startReleaseCatalog runs the gRPC catalog over an in-memory listener backed
// by a seeded SQLite database in the test's temporary directory.
func startReleaseCatalog(t *testing.T) *cataloginfra.CatalogClient {
	t.Helper()
	temp := t.TempDir()
	db, err := sqlite.Open(filepath.Join(temp, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := cataloginfra.Migrate(db); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(temp, "seed.json")
	const record = `[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","genres":["adventure"],"status":"ongoing","total_chapters":1100,"description":"Release test"}]`
	if err := os.WriteFile(seed, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cataloginfra.ImportSeed(t.Context(), db, seed); err != nil {
		t.Fatal(err)
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	catalogv1.RegisterCatalogServiceServer(server, catalogtransport.NewCatalogServer(cataloginfra.NewMangaRepository(db)))
	go server.Serve(listener)
	t.Cleanup(func() {
		server.Stop()
		listener.Close()
	})
	conn, err := grpc.NewClient("passthrough:///release-test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return cataloginfra.NewCatalogClient(conn, 2*time.Second)
}

// TestAdminReleaseReachesUDPSubscribers drives the authenticated HTTP release
// route through gRPC, then verifies the stored chapter count and the payload
// received by two UDP subscribers.
func TestAdminReleaseReachesUDPSubscribers(t *testing.T) {
	catalog := startReleaseCatalog(t)
	f := newUDPFixture()
	addr, _ := f.run(t)
	first := dialUDP(t, addr)
	second := dialUDP(t, addr)
	subscribeUDP(t, first, f.token(t, "alice"))
	subscribeUDP(t, second, f.token(t, "bob"))

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	release := catalogapp.NewReleaseChapters(catalog, f.server, nil, log)
	router := gin.New()
	catalogtransport.RegisterReleaseRoute(router, identitytransport.RequireUser(f.tokens), identitytransport.RequireAdmin(), release)
	httpServer := httptest.NewServer(router)
	t.Cleanup(httpServer.Close)

	admin := issueUDPToken(t, f.tokens, identitydomain.Claims{UserID: "admin", Username: "admin", IsAdmin: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpServer.URL+"/api/admin/manga/one-piece/release",
		strings.NewReader(`{"total_chapters":1101}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+admin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("release status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		Manga catalogtransport.MangaJSON `json:"manga"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Manga.ID != "one-piece" || body.Manga.TotalChapters != 1101 {
		t.Fatalf("release returned %s chapter %d, want one-piece chapter 1101", body.Manga.ID, body.Manga.TotalChapters)
	}
	stored, err := catalog.GetManga(ctx, "one-piece")
	if err != nil {
		t.Fatal(err)
	}
	if stored.TotalChapters != 1101 {
		t.Fatalf("stored chapters = %d, want 1101", stored.TotalChapters)
	}
	expectUDP(t, first, chapterMessage, false)
	expectUDP(t, second, chapterMessage, false)
}
