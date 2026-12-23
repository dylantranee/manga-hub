package transport

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/identity/app"
	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type userJSON struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"is_admin"`
}

func toJSON(u domain.User) userJSON {
	return userJSON{ID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin}
}

// RegisterAuthRoutes mounts POST /api/auth/register and POST /api/auth/login
// (docs/CONTRACTS.md, Request and response bodies). Neither needs a token.
func RegisterAuthRoutes(r gin.IRoutes, accounts *app.Accounts) {
	r.POST("/api/auth/register", func(c *gin.Context) {
		var in credentials
		if err := httpx.DecodeJSON(c, &in); err != nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, "body must be one JSON object")
			return
		}
		u, err := accounts.Register(c.Request.Context(), in.Username, in.Password)
		switch {
		case errors.Is(err, domain.ErrInvalidInput):
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidInput, "username must be 1 to 32 characters; password at least 8 characters and at most 72 bytes")
		case errors.Is(err, domain.ErrUsernameTaken):
			httpx.Error(c, http.StatusConflict, httpx.CodeUsernameTaken, "username is already taken")
		case err != nil:
			_ = c.Error(err)
			httpx.Error(c, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
		default:
			c.JSON(http.StatusCreated, gin.H{"user": toJSON(u)})
		}
	})
	r.POST("/api/auth/login", func(c *gin.Context) {
		var in credentials
		if err := httpx.DecodeJSON(c, &in); err != nil {
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidBody, "body must be one JSON object")
			return
		}
		token, u, err := accounts.Login(c.Request.Context(), in.Username, in.Password)
		switch {
		case errors.Is(err, domain.ErrInvalidInput):
			httpx.Error(c, http.StatusBadRequest, httpx.CodeInvalidInput, "username and password are required")
		case errors.Is(err, domain.ErrInvalidCredentials):
			httpx.Error(c, http.StatusUnauthorized, httpx.CodeInvalidCredentials, "invalid username or password")
		case err != nil:
			_ = c.Error(err)
			httpx.Error(c, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
		default:
			c.JSON(http.StatusOK, gin.H{"token": token, "user": toJSON(u)})
		}
	})
}
