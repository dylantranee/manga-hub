package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// Releaser is the use case behind the release endpoint (app.Releaser).
type Releaser interface {
	Release(ctx context.Context, id string, total *int) (domain.Manga, error)
}

// RegisterAdminRoutes mounts POST /manga/:id/release on r. The caller must
// put r behind RequireUser and RequireAdmin.
func RegisterAdminRoutes(r gin.IRoutes, rel Releaser) {
	r.POST("/manga/:id/release", releaseHandler(rel))
}

type releaseRequest struct {
	TotalChapters *int `json:"total_chapters"`
}

func releaseHandler(rel Releaser) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req releaseRequest
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<10))
		if err != nil {
			httpx.Abort(c, http.StatusBadRequest, "invalid_input", "could not read request body")
			return
		}
		if len(bytes.TrimSpace(body)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			// The second Decode must hit EOF: anything after the object
			// (garbage or a second object) makes the body invalid.
			if err := dec.Decode(&req); err != nil || dec.Decode(&struct{}{}) != io.EOF {
				httpx.Abort(c, http.StatusBadRequest, "invalid_input", `body must be empty or {"total_chapters": N} with N an integer`)
				return
			}
		}

		m, err := rel.Release(c.Request.Context(), c.Param("id"), req.TotalChapters)
		if err != nil {
			abortWithDomainError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"manga": m})
	}
}

// abortWithDomainError maps catalog domain errors to HTTP statuses.
func abortWithDomainError(c *gin.Context, err error) {
	_ = c.Error(err) // logged by the request logger, never sent to the client
	switch {
	case errors.Is(err, domain.ErrNotFound):
		httpx.Abort(c, http.StatusNotFound, "manga_not_found", "manga not found")
	case errors.Is(err, domain.ErrInvalidRelease):
		httpx.Abort(c, http.StatusBadRequest, "invalid_release", "total_chapters must be greater than the current chapter count")
	case errors.Is(err, domain.ErrUnavailable):
		httpx.Abort(c, http.StatusServiceUnavailable, "catalog_unavailable", "catalog service is unavailable, try again later")
	default:
		httpx.Abort(c, http.StatusInternalServerError, "internal", "internal server error")
	}
}
