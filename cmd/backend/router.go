package main

import (
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	catalogtransport "github.com/dylantranee/manga-hub/internal/catalog/transport"
	discussiontransport "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identityapp "github.com/dylantranee/manga-hub/internal/identity/app"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	libraryapp "github.com/dylantranee/manga-hub/internal/library/app"
	librarytransport "github.com/dylantranee/manga-hub/internal/library/transport"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

type routerDeps struct {
	Verifier   identitydomain.TokenVerifier
	Accounts   *identityapp.Accounts
	Release    *catalogapp.ReleaseChapters
	Discovery  *catalogapp.Discovery
	Library    *libraryapp.Library
	Discussion *discussiontransport.Server
	Log        *slog.Logger
}

func newRouter(d routerDeps) *gin.Engine {
	r := gin.New()
	r.Use(logRequests(d.Log), logErrors(d.Log), gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, err any) {
		d.Log.Error("panic in handler", "method", c.Request.Method, "path", c.FullPath(), "panic", err)
		httpx.Error(c, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
	}))
	r.NoRoute(func(c *gin.Context) {
		httpx.Error(c, http.StatusNotFound, httpx.CodeNotFound, "no such route")
	})
	r.GET("/api/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	identitytransport.RegisterAuthRoutes(r, d.Accounts)
	requireUser := identitytransport.RequireUser(d.Verifier)
	catalogtransport.RegisterReleaseRoute(r, requireUser, identitytransport.RequireAdmin(), d.Release)
	catalogtransport.RegisterDiscoveryRoutes(r, requireUser, d.Discovery)
	librarytransport.RegisterRoutes(r, requireUser, d.Library)
	if d.Discussion != nil {
		d.Discussion.RegisterRoutes(r, requireUser)
	} else {
		discussiontransport.RegisterRoutes(r, requireUser)
	}
	return r
}

// logRequests logs one line per request once it is answered: method, path
// without the query, status and duration. Headers, bodies and query text are
// never logged, so tokens, passwords and search terms stay out of the log.
// A WebSocket is logged when it closes.
func logRequests(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		log.Info("request", "method", c.Request.Method, "path", c.Request.URL.Path,
			"status", c.Writer.Status(), "duration", time.Since(start).Round(time.Microsecond))
	}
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
