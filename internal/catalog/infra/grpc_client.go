package infra

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// CatalogClient implements domain.Catalog over gRPC. Every call carries a
// deadline of timeout (GRPC_TIMEOUT).
type CatalogClient struct {
	rpc     catalogv1.CatalogServiceClient
	timeout time.Duration
}

// NewCatalogClient wraps an existing connection.
func NewCatalogClient(conn grpc.ClientConnInterface, timeout time.Duration) *CatalogClient {
	return &CatalogClient{rpc: catalogv1.NewCatalogServiceClient(conn), timeout: timeout}
}

func (c *CatalogClient) SearchManga(ctx context.Context, query string, limit int) ([]domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.rpc.SearchManga(ctx, &catalogv1.SearchMangaRequest{Query: query, Limit: int32(limit)})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]domain.Manga, 0, len(resp.GetManga()))
	for _, m := range resp.GetManga() {
		out = append(out, toDomain(m))
	}
	return out, nil
}

func (c *CatalogClient) GetManga(ctx context.Context, id string) (domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.rpc.GetManga(ctx, &catalogv1.GetMangaRequest{Id: id})
	if err != nil {
		return domain.Manga{}, mapErr(err)
	}
	return toDomain(resp.GetManga()), nil
}

func (c *CatalogClient) UpdateChapters(ctx context.Context, id string, total int) (domain.Manga, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.rpc.UpdateChapters(ctx, &catalogv1.UpdateChaptersRequest{Id: id, TotalChapters: int32(total)})
	if err != nil {
		return domain.Manga{}, mapErr(err)
	}
	return toDomain(resp.GetManga()), nil
}

func toDomain(m *catalogv1.Manga) domain.Manga {
	return domain.Manga{
		ID:            m.GetId(),
		Title:         m.GetTitle(),
		Author:        m.GetAuthor(),
		Genres:        m.GetGenres(),
		Status:        m.GetStatus(),
		TotalChapters: int(m.GetTotalChapters()),
		Description:   m.GetDescription(),
	}
}

// mapErr turns gRPC statuses into domain errors (docs/CONTRACTS.md, gRPC
// catalog), keeping the original message for logs.
func mapErr(err error) error {
	var kind error
	switch status.Code(err) {
	case codes.NotFound:
		kind = domain.ErrNotFound
	case codes.InvalidArgument:
		kind = domain.ErrInvalidArgument
	case codes.Unavailable, codes.DeadlineExceeded:
		kind = domain.ErrUnavailable
	default:
		return fmt.Errorf("catalog rpc: %w", err)
	}
	return fmt.Errorf("%w: %s", kind, status.Convert(err).Message())
}
