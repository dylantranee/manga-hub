package main

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	catalogtransport "github.com/dylantranee/manga-hub/internal/catalog/transport"
	discussiontransport "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
)

type routerDeps struct {
	Verifier identitydomain.TokenVerifier
	Release  *catalogapp.ReleaseChapters
	Log      *slog.Logger
}

func newRouter(d routerDeps) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery(), logErrors(d.Log))
	r.GET("/api/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	requireUser := identitytransport.RequireUser(d.Verifier)
	catalogtransport.RegisterReleaseRoute(r, requireUser, identitytransport.RequireAdmin(), d.Release)
	discussiontransport.RegisterRoutes(r, requireUser)
	return r
}

// logErrors logs errors handlers attached with c.Error (internal failures that
// the client only sees as a generic 500).
func logErrors(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		for _, e := range c.Errors {
			log.Error("request failed", "method", c.Request.Method, "path", c.FullPath(), "status", c.Writer.Status(), "err", e.Err)
		}
	}
}
