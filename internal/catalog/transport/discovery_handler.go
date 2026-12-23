package transport

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/catalog/app"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// Search limits for GET /api/manga.
const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 50
)

// RegisterDiscoveryRoutes mounts GET /api/manga?q=&limit= and
// GET /api/manga/:id behind requireUser.
func RegisterDiscoveryRoutes(r gin.IRoutes, requireUser gin.HandlerFunc, uc *app.Discovery) {
	r.GET("/api/manga", requireUser, func(c *gin.Context) {
		limit := DefaultSearchLimit
		if raw, ok := c.GetQuery("limit"); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > MaxSearchLimit {
				httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidInput, "limit must be an integer between 1 and "+strconv.Itoa(MaxSearchLimit))
				return
			}
			limit = n
		}
		found, err := uc.Search(c.Request.Context(), c.Query("q"), limit)
		if err != nil {
			WriteCatalogError(c, err)
			return
		}
		out := make([]MangaJSON, 0, len(found))
		for _, m := range found {
			out = append(out, toJSON(m))
		}
		c.JSON(http.StatusOK, gin.H{"manga": out})
	})
	r.GET("/api/manga/:id", requireUser, func(c *gin.Context) {
		m, hit, err := uc.Details(c.Request.Context(), c.Param("id"))
		if err != nil {
			WriteCatalogError(c, err)
			return
		}
		if hit {
			c.Header("X-Cache", "HIT")
		} else {
			c.Header("X-Cache", "MISS")
		}
		c.JSON(http.StatusOK, gin.H{"manga": toJSON(m)})
	})
}
