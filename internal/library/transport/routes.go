package transport

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	"github.com/dylantranee/manga-hub/internal/library/app"
	"github.com/dylantranee/manga-hub/internal/library/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// EntryJSON is a library entry on the wire (docs/CONTRACTS.md).
type EntryJSON struct {
	MangaID        string `json:"manga_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	CurrentChapter int    `json:"current_chapter"`
	TotalChapters  int    `json:"total_chapters"`
	Version        int    `json:"version"`
	UpdatedAt      string `json:"updated_at"`
}

func toJSON(v app.EntryView) EntryJSON {
	return EntryJSON{
		MangaID:        v.MangaID,
		Title:          v.Title,
		Status:         string(v.Status),
		CurrentChapter: v.CurrentChapter,
		TotalChapters:  v.TotalChapters,
		Version:        v.Version,
		UpdatedAt:      v.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// RegisterRoutes mounts GET and POST /api/library and
// PUT /api/library/:mangaId/progress behind requireUser. The user is always
// the token's subject; a user_id in a body is ignored.
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc, uc *app.Library) {
	r.GET("/api/library", requireUser, func(c *gin.Context) {
		claims, _ := identitytransport.ClaimsFrom(c)
		views, err := uc.List(c.Request.Context(), claims.UserID)
		if err != nil {
			writeError(c, err)
			return
		}
		out := make([]EntryJSON, 0, len(views))
		for _, v := range views {
			out = append(out, toJSON(v))
		}
		c.JSON(http.StatusOK, gin.H{"entries": out})
	})
	r.POST("/api/library", requireUser, func(c *gin.Context) {
		var req struct {
			MangaID string `json:"manga_id"`
			Status  string `json:"status"`
		}
		if err := httpx.DecodeJSON(c, &req); err != nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, err.Error())
			return
		}
		if req.MangaID == "" {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, "manga_id is required")
			return
		}
		claims, _ := identitytransport.ClaimsFrom(c)
		v, err := uc.Add(c.Request.Context(), claims.UserID, req.MangaID, domain.Status(req.Status))
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"entry": toJSON(v)})
	})
	r.PUT("/api/library/:mangaId/progress", requireUser, func(c *gin.Context) {
		var req struct {
			CurrentChapter *int   `json:"current_chapter"`
			Status         string `json:"status"`
		}
		if err := httpx.DecodeJSON(c, &req); err != nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, err.Error())
			return
		}
		if req.CurrentChapter == nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, "current_chapter is required")
			return
		}
		claims, _ := identitytransport.ClaimsFrom(c)
		v, err := uc.UpdateProgress(c.Request.Context(), app.Progress{
			UserID:          claims.UserID,
			MangaID:         c.Param("mangaId"),
			Chapter:         *req.CurrentChapter,
			Status:          domain.Status(req.Status),
			OriginSessionID: c.GetHeader("X-Session-ID"),
		})
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"entry": toJSON(v)})
	})
}

// writeError maps library and catalog errors to the contract's statuses.
func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidStatus):
		httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidStatus, "status must be plan-to-read, reading or completed")
	case errors.Is(err, domain.ErrInvalidChapter):
		httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidChapter, err.Error())
	case errors.Is(err, domain.ErrAlreadyInLibrary):
		httpx.Error(c, http.StatusConflict, httpx.CodeAlreadyInLibrary, "manga already in library")
	case errors.Is(err, domain.ErrEntryNotFound):
		httpx.Error(c, http.StatusNotFound, httpx.CodeEntryNotFound, "manga not in your library")
	case errors.Is(err, catalogdomain.ErrNotFound):
		httpx.Error(c, http.StatusNotFound, httpx.CodeMangaNotFound, "manga not found")
	case errors.Is(err, catalogdomain.ErrUnavailable):
		httpx.Error(c, http.StatusServiceUnavailable, httpx.CodeCatalogUnavailable, "catalog service unavailable, try again")
	default:
		_ = c.Error(err)
		httpx.Error(c, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
	}
}
