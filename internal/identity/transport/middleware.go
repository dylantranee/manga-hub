package transport

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

const principalKey = "identity.principal"

// RequireUser rejects requests without a valid "Authorization: Bearer <token>"
// header (401) and stores the verified Principal for later handlers.
func RequireUser(v domain.TokenVerifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			httpx.Abort(c, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
			return
		}
		p, err := v.Verify(token)
		if err != nil {
			httpx.Abort(c, http.StatusUnauthorized, "unauthenticated", "invalid or expired token")
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}

// RequireAdmin must run after RequireUser. It rejects non-admin users (403).
func RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := PrincipalFrom(c)
		if !ok {
			httpx.Abort(c, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
			return
		}
		if !p.IsAdmin {
			httpx.Abort(c, http.StatusForbidden, "forbidden", "admin rights required")
			return
		}
		c.Next()
	}
}

// PrincipalFrom returns the identity verified by RequireUser.
func PrincipalFrom(c *gin.Context) (domain.Principal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return domain.Principal{}, false
	}
	p, ok := v.(domain.Principal)
	return p, ok
}

func bearerToken(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}
