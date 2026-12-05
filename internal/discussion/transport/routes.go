package transport

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// RegisterRoutes mounts GET /ws behind requireUser, so an unauthenticated
// handshake gets 401 before any upgrade. Inside the handler, read the user
// with identity/transport.ClaimsFrom(c).
//
// PLACEHOLDER: answers 501 until the WebSocket hub lands. Owner Khoi Nguyen
// replaces the handler body; keep this signature (docs/CONTRACTS.md).
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc) {
	r.GET("/ws", requireUser, func(c *gin.Context) {
		httpx.Error(c, http.StatusNotImplemented, "not_implemented", "discussion is not available yet")
	})
}
