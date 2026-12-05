// PLACEHOLDER: replace the handler with the WebSocket hub (owner Khoi Nguyen).
// Keep the RegisterRoutes signature; see docs/CONTRACTS.md, "WebSocket discussion".

package transport

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// RegisterRoutes mounts GET /ws behind requireUser, so the handler only runs
// for a verified user (read it with identity/transport.PrincipalFrom).
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc) {
	r.GET("/ws", requireUser, func(c *gin.Context) {
		httpx.Abort(c, http.StatusNotImplemented, "not_implemented", "discussion is not implemented yet")
	})
}
