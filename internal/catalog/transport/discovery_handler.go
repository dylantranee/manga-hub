package transport

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/catalog/app"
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
		found, err := uc.Search(c.Request.Context(), c.Query("q"), DefaultSearchLimit)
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
