package transport

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

const claimsKey = "identity.claims"

// RequireUser rejects requests without a valid "Authorization: Bearer <jwt>"
// header with 401 and stores the verified claims for ClaimsFrom. It runs
// before any handler, including the /ws upgrade.
func RequireUser(v domain.TokenVerifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || token == "" {
			httpx.Error(c, httpx.CodeUnauthorized, "missing bearer token")
			return
		}
		claims, err := v.Verify(token)
		if err != nil {
			httpx.Error(c, httpx.CodeUnauthorized, "invalid or expired token")
			return
		}
		c.Set(claimsKey, claims)
		c.Next()
	}
}

// RequireAdmin must run after RequireUser; it rejects non-admins with 403.
func RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := ClaimsFrom(c)
		if !ok {
			httpx.Error(c, httpx.CodeUnauthorized, "missing bearer token")
			return
		}
		if !claims.IsAdmin {
			httpx.Error(c, httpx.CodeForbidden, "admin only")
			return
		}
		c.Next()
	}
}

// ClaimsFrom returns the claims RequireUser verified for this request.
func ClaimsFrom(c *gin.Context) (domain.Claims, bool) {
	v, ok := c.Get(claimsKey)
	if !ok {
		return domain.Claims{}, false
	}
	claims, ok := v.(domain.Claims)
	return claims, ok
}
