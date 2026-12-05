package infra_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/catalog/infra"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// fakeServer answers every RPC with manga, or with err if set, after delay.
type fakeServer struct {
	catalogv1.UnimplementedCatalogServiceServer
	manga *catalogv1.Manga
	err   error
	delay time.Duration

	mu      sync.Mutex
	lastReq proto.Message
}

func (f *fakeServer) record(req proto.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastReq = req
}

func (f *fakeServer) last() proto.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastReq
}

func (f *fakeServer) wait(ctx context.Context) error {
	select {
	case <-time.After(f.delay):
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeServer) SearchManga(ctx context.Context, req *catalogv1.SearchMangaRequest) (*catalogv1.SearchMangaResponse, error) {
	f.record(req)
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	return &catalogv1.SearchMangaResponse{Manga: []*catalogv1.Manga{f.manga}}, nil
}

func (f *fakeServer) GetManga(ctx context.Context, req *catalogv1.GetMangaRequest) (*catalogv1.GetMangaResponse, error) {
	f.record(req)
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	return &catalogv1.GetMangaResponse{Manga: f.manga}, nil
}

func (f *fakeServer) UpdateChapters(ctx context.Context, req *catalogv1.UpdateChaptersRequest) (*catalogv1.UpdateChaptersResponse, error) {
	f.record(req)
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	m := proto.Clone(f.manga).(*catalogv1.Manga)
	m.TotalChapters = req.GetTotalChapters()
	return &catalogv1.UpdateChaptersResponse{Manga: m}, nil
}

func newClient(t *testing.T, srv *fakeServer, timeout time.Duration) *infra.CatalogClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	s := grpc.NewServer()
	catalogv1.RegisterCatalogServiceServer(s, srv)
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
	return infra.NewCatalogClient(conn, timeout)
}

var onePiece = &catalogv1.Manga{
	Id: "one-piece", Title: "One Piece", Author: "Eiichiro Oda",
	Genres: []string{"Action", "Adventure"}, Status: "RELEASING",
	TotalChapters: 1100, Description: "Pirates.",
}

func TestClientMapsMangaFromAllRPCs(t *testing.T) {
	srv := &fakeServer{manga: onePiece}
	c := newClient(t, srv, time.Second)
	ctx := context.Background()
	sent := func(want proto.Message) {
		t.Helper()
		if !proto.Equal(srv.last(), want) {
			t.Fatalf("server got %v, want %v", srv.last(), want)
		}
	}
	want := domain.Manga{
		ID: "one-piece", Title: "One Piece", Author: "Eiichiro Oda",
		Genres: []string{"Action", "Adventure"}, Status: "RELEASING",
		TotalChapters: 1100, Description: "Pirates.",
	}

	got, err := c.GetManga(ctx, "one-piece")
	if err != nil || !equal(got, want) {
		t.Fatalf("GetManga = %+v, %v; want %+v", got, err, want)
	}
	sent(&catalogv1.GetMangaRequest{Id: "one-piece"})

	list, err := c.SearchManga(ctx, "piece", 10)
	if err != nil || len(list) != 1 || !equal(list[0], want) {
		t.Fatalf("SearchManga = %+v, %v", list, err)
	}
	sent(&catalogv1.SearchMangaRequest{Query: "piece", Limit: 10})

	updated, err := c.UpdateChapters(ctx, "one-piece", 1101)
	if err != nil || updated.TotalChapters != 1101 {
		t.Fatalf("UpdateChapters = %+v, %v; want total 1101", updated, err)
	}
	sent(&catalogv1.UpdateChaptersRequest{Id: "one-piece", TotalChapters: 1101})
}

func equal(a, b domain.Manga) bool {
	if len(a.Genres) != len(b.Genres) {
		return false
	}
	for i := range a.Genres {
		if a.Genres[i] != b.Genres[i] {
			return false
		}
	}
	a.Genres, b.Genres = nil, nil
	return a.ID == b.ID && a.Title == b.Title && a.Author == b.Author &&
		a.Status == b.Status && a.TotalChapters == b.TotalChapters && a.Description == b.Description
}

func TestClientMapsStatusCodesToDomainErrors(t *testing.T) {
	cases := []struct {
		code codes.Code
		want error
	}{
		{codes.NotFound, domain.ErrNotFound},
		{codes.InvalidArgument, domain.ErrInvalidArgument},
		{codes.Unavailable, domain.ErrUnavailable},
		{codes.DeadlineExceeded, domain.ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.code.String(), func(t *testing.T) {
			c := newClient(t, &fakeServer{manga: onePiece, err: status.Error(tc.code, "boom")}, time.Second)
			ctx := context.Background()
			if _, err := c.GetManga(ctx, "x"); !errors.Is(err, tc.want) {
				t.Errorf("GetManga err = %v, want %v", err, tc.want)
			}
			if _, err := c.SearchManga(ctx, "x", 10); !errors.Is(err, tc.want) {
				t.Errorf("SearchManga err = %v, want %v", err, tc.want)
			}
			if _, err := c.UpdateChapters(ctx, "x", 2); !errors.Is(err, tc.want) {
				t.Errorf("UpdateChapters err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestClientInternalErrorIsNotADomainError(t *testing.T) {
	c := newClient(t, &fakeServer{err: status.Error(codes.Internal, "db exploded")}, time.Second)
	_, err := c.GetManga(context.Background(), "x")
	if err == nil {
		t.Fatal("want error")
	}
	for _, d := range []error{domain.ErrNotFound, domain.ErrInvalidArgument, domain.ErrUnavailable} {
		if errors.Is(err, d) {
			t.Fatalf("err = %v, should not map to %v", err, d)
		}
	}
}

func TestClientEnforcesTimeoutOnSlowServer(t *testing.T) {
	c := newClient(t, &fakeServer{manga: onePiece, delay: 2 * time.Second}, 100*time.Millisecond)
	ctx := context.Background()
	calls := map[string]func() error{
		"GetManga":       func() error { _, err := c.GetManga(ctx, "one-piece"); return err },
		"SearchManga":    func() error { _, err := c.SearchManga(ctx, "piece", 10); return err },
		"UpdateChapters": func() error { _, err := c.UpdateChapters(ctx, "one-piece", 1101); return err },
	}
	for name, call := range calls {
		start := time.Now()
		err := call()
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("%s took %v; deadline of 100ms not applied", name, elapsed)
		}
		if !errors.Is(err, domain.ErrUnavailable) {
			t.Errorf("%s err = %v, want ErrUnavailable", name, err)
		}
	}
}

func TestClientReportsUnreachableServerAsUnavailable(t *testing.T) {
	conn, err := grpc.NewClient("passthrough:///unreachable",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return nil, errors.New("refused") }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := infra.NewCatalogClient(conn, 200*time.Millisecond)

	if _, err := c.GetManga(context.Background(), "one-piece"); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// While the catalog is down and calls keep arriving, the client must retry
// the connection often enough that a restarted catalog is used within about
// a second, not after gRPC's default backoff (which grows to minutes).
func TestClientRetriesUnreachableCatalogAtLeastEverySecond(t *testing.T) {
	var mu sync.Mutex
	var dials []time.Time
	refuse := func(context.Context, string) (net.Conn, error) {
		mu.Lock()
		dials = append(dials, time.Now())
		mu.Unlock()
		return nil, errors.New("refused")
	}
	conn, err := grpc.NewClient("passthrough:///down",
		append(infra.DialOptions(), grpc.WithContextDialer(refuse))...)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := infra.NewCatalogClient(conn, 100*time.Millisecond)

	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		_, _ = c.GetManga(context.Background(), "one-piece")
		time.Sleep(50 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(dials) < 2 {
		t.Fatalf("dial attempts = %d, want several", len(dials))
	}
	for i := 1; i < len(dials); i++ {
		if gap := dials[i].Sub(dials[i-1]); gap > time.Second {
			t.Errorf("gap between dial %d and %d = %v, want at most 1s", i-1, i, gap)
		}
	}
}
