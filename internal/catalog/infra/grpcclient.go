package infra

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// GRPCCatalog implements domain.Catalog by calling the separate catalog
// service. Every call carries a deadline so a stopped or slow catalog yields
// domain.ErrUnavailable instead of a hang.
type GRPCCatalog struct {
	client  catalogv1.CatalogServiceClient
	timeout time.Duration
}

var _ domain.Catalog = (*GRPCCatalog)(nil)

// NewGRPCCatalog wraps a generated client with a per-call timeout.
func NewGRPCCatalog(client catalogv1.CatalogServiceClient, timeout time.Duration) *GRPCCatalog {
	return &GRPCCatalog{client: client, timeout: timeout}
}

// Get returns one manga.
func (g *GRPCCatalog) Get(ctx context.Context, id string) (domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	resp, err := g.client.GetManga(ctx, &catalogv1.GetMangaRequest{Id: id})
	if err != nil {
		return domain.Manga{}, translate("GetManga", err)
	}
	return fromProto(resp.GetManga()), nil
}

// Search returns manga matching query by title or author.
func (g *GRPCCatalog) Search(ctx context.Context, query string, limit int) ([]domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	resp, err := g.client.SearchManga(ctx, &catalogv1.SearchMangaRequest{Query: query, Limit: int32(limit)})
	if err != nil {
		return nil, translate("SearchManga", err)
	}
	out := make([]domain.Manga, 0, len(resp.GetManga()))
	for _, m := range resp.GetManga() {
		out = append(out, fromProto(m))
	}
	return out, nil
}

// UpdateChapters stores a new chapter count.
func (g *GRPCCatalog) UpdateChapters(ctx context.Context, id string, total int) (domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	resp, err := g.client.UpdateChapters(ctx, &catalogv1.UpdateChaptersRequest{Id: id, TotalChapters: int32(total)})
	if err != nil {
		return domain.Manga{}, translate("UpdateChapters", err)
	}
	return fromProto(resp.GetManga()), nil
}

// translate maps gRPC status codes to domain errors, keeping the original
// status in the message for logs.
func translate(rpc string, err error) error {
	var kind error
	switch status.Code(err) {
	case codes.NotFound:
		kind = domain.ErrNotFound
	case codes.InvalidArgument:
		kind = domain.ErrInvalidRelease
	case codes.Unavailable, codes.DeadlineExceeded:
		kind = domain.ErrUnavailable
	default:
		return fmt.Errorf("catalog %s: %w", rpc, err)
	}
	return fmt.Errorf("%w: catalog %s: %v", kind, rpc, err)
}

func fromProto(m *catalogv1.Manga) domain.Manga {
	return domain.Manga{
		ID:            m.GetId(),
		Title:         m.GetTitle(),
		Author:        m.GetAuthor(),
		Genres:        append([]string(nil), m.GetGenres()...),
		Status:        m.GetStatus(),
		TotalChapters: int(m.GetTotalChapters()),
		Description:   m.GetDescription(),
	}
}
