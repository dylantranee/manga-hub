package transport

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// CatalogServer implements the generated CatalogService on a domain.Catalog
// (the SQLite repository in cmd/catalog).
type CatalogServer struct {
	catalogv1.UnimplementedCatalogServiceServer
	catalog domain.Catalog
}

// NewCatalogServer returns a gRPC catalog server backed by catalog.
func NewCatalogServer(catalog domain.Catalog) *CatalogServer {
	return &CatalogServer{catalog: catalog}
}

func (s *CatalogServer) SearchManga(ctx context.Context, req *catalogv1.SearchMangaRequest) (*catalogv1.SearchMangaResponse, error) {
	if req.GetLimit() < 0 {
		return nil, status.Error(codes.InvalidArgument, "limit must not be negative")
	}
	// Limit 0 means the repository default; large limits are capped there.
	list, err := s.catalog.SearchManga(ctx, req.GetQuery(), int(req.GetLimit()))
	if err != nil {
		return nil, toStatus(err)
	}
	out := make([]*catalogv1.Manga, 0, len(list))
	for _, m := range list {
		out = append(out, toProto(m))
	}
	return &catalogv1.SearchMangaResponse{Manga: out}, nil
}

func (s *CatalogServer) GetManga(ctx context.Context, req *catalogv1.GetMangaRequest) (*catalogv1.GetMangaResponse, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	m, err := s.catalog.GetManga(ctx, req.GetId())
	if err != nil {
		return nil, toStatus(err)
	}
	return &catalogv1.GetMangaResponse{Manga: toProto(m)}, nil
}

func (s *CatalogServer) UpdateChapters(ctx context.Context, req *catalogv1.UpdateChaptersRequest) (*catalogv1.UpdateChaptersResponse, error) {
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "id is required")
	}
	if req.GetTotalChapters() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "total_chapters must be positive")
	}
	m, err := s.catalog.UpdateChapters(ctx, req.GetId(), int(req.GetTotalChapters()))
	if err != nil {
		return nil, toStatus(err)
	}
	return &catalogv1.UpdateChaptersResponse{Manga: toProto(m)}, nil
}

// toStatus maps domain errors to gRPC statuses (docs/CONTRACTS.md). The
// status code already carries the sentinel, so its text is stripped from the
// message; the client adds it back when mapping the code.
func toStatus(err error) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return status.Error(codes.NotFound, detail(err, domain.ErrNotFound))
	case errors.Is(err, domain.ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, detail(err, domain.ErrInvalidArgument))
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

func detail(err, sentinel error) string {
	return strings.TrimPrefix(err.Error(), sentinel.Error()+": ")
}

func toProto(m domain.Manga) *catalogv1.Manga {
	return &catalogv1.Manga{
		Id:            m.ID,
		Title:         m.Title,
		Author:        m.Author,
		Genres:        m.Genres,
		Status:        m.Status,
		TotalChapters: int32(m.TotalChapters),
		Description:   m.Description,
	}
}
