package transport

import (
	"errors"
	"math"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/catalog/app"
	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// MangaJSON is the HTTP representation of a manga record.
type MangaJSON struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
}

func toJSON(m domain.Manga) MangaJSON {
	genres := m.Genres
	if genres == nil {
		genres = []string{}
	}
	return MangaJSON{
		ID: m.ID, Title: m.Title, Author: m.Author, Genres: genres,
		Status: m.Status, TotalChapters: m.TotalChapters, Description: m.Description,
	}
}

// RegisterReleaseRoute mounts POST /api/admin/manga/:id/release.
// Body {"total_chapters": N} with N > 0; response 200 {"manga": {...}}.
func RegisterReleaseRoute(r gin.IRoutes, requireUser, requireAdmin gin.HandlerFunc, uc *app.ReleaseChapters) {
	r.POST("/api/admin/manga/:id/release", requireUser, requireAdmin, func(c *gin.Context) {
		var body struct {
			TotalChapters *int `json:"total_chapters"`
		}
		if err := httpx.DecodeJSON(c, &body); err != nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, err.Error())
			return
		}
		// The proto field is int32; larger values would wrap silently.
		if body.TotalChapters == nil || *body.TotalChapters <= 0 || *body.TotalChapters > math.MaxInt32 {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidChapter, "total_chapters must be a positive 32-bit integer")
			return
		}
		m, err := uc.Release(c.Request.Context(), c.Param("id"), *body.TotalChapters)
		if err != nil {
			WriteCatalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"manga": toJSON(m)})
	})
}

// WriteCatalogError maps catalog domain errors to HTTP statuses
// (docs/CONTRACTS.md, gRPC catalog).
func WriteCatalogError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		httpx.Error(c, http.StatusNotFound, httpx.CodeMangaNotFound, "manga not found")
	case errors.Is(err, domain.ErrInvalidArgument):
		httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidArgument, err.Error())
	case errors.Is(err, domain.ErrUnavailable):
		httpx.Error(c, http.StatusServiceUnavailable, httpx.CodeCatalogUnavailable, "catalog service unavailable, try again")
	default:
		_ = c.Error(err)
		httpx.Error(c, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
	}
}
