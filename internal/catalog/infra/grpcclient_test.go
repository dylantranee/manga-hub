package infra_test

import (
	"context"
	"errors"
	"net"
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

type fakeServer struct {
	catalogv1.UnimplementedCatalogServiceServer
	err      error
	delay    time.Duration
	lastReq  any
	searched *catalogv1.SearchMangaRequest
}

var onePiece = &catalogv1.Manga{
	Id: "one-piece", Title: "One Piece", Author: "Oda Eiichiro",
	Genres: []string{"Action", "Adventure"}, Status: "ongoing",
	TotalChapters: 1100, Description: "Pirates.",
}

func (s *fakeServer) wait(ctx context.Context) error {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.err
}

func (s *fakeServer) GetManga(ctx context.Context, req *catalogv1.GetMangaRequest) (*catalogv1.GetMangaResponse, error) {
	s.lastReq = req
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	return &catalogv1.GetMangaResponse{Manga: onePiece}, nil
}

func (s *fakeServer) SearchManga(ctx context.Context, req *catalogv1.SearchMangaRequest) (*catalogv1.SearchMangaResponse, error) {
	s.searched = req
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	return &catalogv1.SearchMangaResponse{Manga: []*catalogv1.Manga{onePiece}}, nil
}

func (s *fakeServer) UpdateChapters(ctx context.Context, req *catalogv1.UpdateChaptersRequest) (*catalogv1.UpdateChaptersResponse, error) {
	s.lastReq = req
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	m := proto.Clone(onePiece).(*catalogv1.Manga)
	m.TotalChapters = req.GetTotalChapters()
	return &catalogv1.UpdateChaptersResponse{Manga: m}, nil
}

func newClient(t *testing.T, srv *fakeServer, timeout time.Duration) *infra.GRPCCatalog {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	catalogv1.RegisterCatalogServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return infra.NewGRPCCatalog(catalogv1.NewCatalogServiceClient(conn), timeout)
}

func TestGetMapsAllFields(t *testing.T) {
	srv := &fakeServer{}
	got, err := newClient(t, srv, time.Second).Get(context.Background(), "one-piece")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if id := srv.lastReq.(*catalogv1.GetMangaRequest).GetId(); id != "one-piece" {
		t.Fatalf("sent id %q", id)
	}
	want := domain.Manga{
		ID: "one-piece", Title: "One Piece", Author: "Oda Eiichiro",
		Genres: []string{"Action", "Adventure"}, Status: "ongoing",
		TotalChapters: 1100, Description: "Pirates.",
	}
	if got.ID != want.ID || got.Title != want.Title || got.Author != want.Author ||
		len(got.Genres) != 2 || got.Genres[1] != "Adventure" || got.Status != want.Status ||
		got.TotalChapters != want.TotalChapters || got.Description != want.Description {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestSearchPassesQueryAndLimit(t *testing.T) {
	srv := &fakeServer{}
	got, err := newClient(t, srv, time.Second).Search(context.Background(), "piece", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].ID != "one-piece" {
		t.Fatalf("got %+v", got)
	}
	if srv.searched.GetQuery() != "piece" || srv.searched.GetLimit() != 5 {
		t.Fatalf("request = %+v", srv.searched)
	}
}

func TestUpdateChaptersSendsTotal(t *testing.T) {
	srv := &fakeServer{}
	got, err := newClient(t, srv, time.Second).UpdateChapters(context.Background(), "one-piece", 1101)
	if err != nil {
		t.Fatalf("UpdateChapters: %v", err)
	}
	req := srv.lastReq.(*catalogv1.UpdateChaptersRequest)
	if req.GetId() != "one-piece" || req.GetTotalChapters() != 1101 || got.TotalChapters != 1101 {
		t.Fatalf("req %+v, got %+v", req, got)
	}
}

func TestGRPCStatusesBecomeDomainErrors(t *testing.T) {
	cases := map[codes.Code]error{
		codes.NotFound:         domain.ErrNotFound,
		codes.InvalidArgument:  domain.ErrInvalidRelease,
		codes.Unavailable:      domain.ErrUnavailable,
		codes.DeadlineExceeded: domain.ErrUnavailable,
	}
	for code, want := range cases {
		t.Run(code.String(), func(t *testing.T) {
			c := newClient(t, &fakeServer{err: status.Error(code, "boom")}, time.Second)
			_, err := c.Get(context.Background(), "x")
			if !errors.Is(err, want) {
				t.Fatalf("Get err = %v, want %v", err, want)
			}
			_, err = c.UpdateChapters(context.Background(), "x", 2)
			if !errors.Is(err, want) {
				t.Fatalf("UpdateChapters err = %v, want %v", err, want)
			}
			_, err = c.Search(context.Background(), "x", 1)
			if !errors.Is(err, want) {
				t.Fatalf("Search err = %v, want %v", err, want)
			}
		})
	}
}

func TestUnexpectedStatusIsNotADomainError(t *testing.T) {
	_, err := newClient(t, &fakeServer{err: status.Error(codes.Internal, "boom")}, time.Second).Get(context.Background(), "x")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, e := range []error{domain.ErrNotFound, domain.ErrInvalidRelease, domain.ErrUnavailable} {
		if errors.Is(err, e) {
			t.Fatalf("err %v should not match %v", err, e)
		}
	}
}

func TestSlowCatalogIsBoundedByDeadline(t *testing.T) {
	c := newClient(t, &fakeServer{delay: 5 * time.Second}, 100*time.Millisecond)
	calls := map[string]func() error{
		"Get":            func() error { _, err := c.Get(context.Background(), "one-piece"); return err },
		"Search":         func() error { _, err := c.Search(context.Background(), "one", 1); return err },
		"UpdateChapters": func() error { _, err := c.UpdateChapters(context.Background(), "one-piece", 2); return err },
	}
	for name, call := range calls {
		start := time.Now()
		if err := call(); !errors.Is(err, domain.ErrUnavailable) {
			t.Fatalf("%s: err = %v, want ErrUnavailable", name, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("%s took %v, want about 100ms", name, elapsed)
		}
	}
}

func TestStoppedCatalogIsUnavailable(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := lis.Addr().String()
	_ = lis.Close() // nothing listens here any more

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer conn.Close()

	start := time.Now()
	_, err = infra.NewGRPCCatalog(catalogv1.NewCatalogServiceClient(conn), 500*time.Millisecond).Get(context.Background(), "one-piece")
	if !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("call took %v, want bounded by the deadline", elapsed)
	}
}
