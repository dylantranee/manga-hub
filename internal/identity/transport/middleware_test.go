package transport_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/identity/transport"
)

type fakeVerifier map[string]domain.Principal

func (f fakeVerifier) Verify(token string) (domain.Principal, error) {
	if p, ok := f[token]; ok {
		return p, nil
	}
	return domain.Principal{}, domain.ErrInvalidToken
}

var verifier = fakeVerifier{
	"user-token":  {UserID: "u_1", Username: "alice"},
	"admin-token": {UserID: "u_0", Username: "admin", IsAdmin: true},
}

func newRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/me", transport.RequireUser(verifier), func(c *gin.Context) {
		p, ok := transport.PrincipalFrom(c)
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"user_id": p.UserID, "username": p.Username})
	})
	r.GET("/admin", transport.RequireUser(verifier), transport.RequireAdmin(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	return r
}

func do(t *testing.T, path, auth string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	newRouter().ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the error envelope: %v", rec.Body.String(), err)
	}
	if body.Error.Message == "" {
		t.Errorf("error envelope has empty message: %s", rec.Body.String())
	}
	return body.Error.Code
}

func TestRequireUserRejectsMissingOrInvalidAuth(t *testing.T) {
	cases := map[string]string{
		"no header":     "",
		"wrong scheme":  "Basic dXNlcjpwYXNz",
		"empty bearer":  "Bearer ",
		"unknown token": "Bearer nope",
	}
	for name, auth := range cases {
		t.Run(name, func(t *testing.T) {
			rec := do(t, "/me", auth)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if code := errorCode(t, rec); code != "unauthenticated" {
				t.Fatalf("code = %q, want unauthenticated", code)
			}
		})
	}
}

func TestRequireUserPassesPrincipalToHandler(t *testing.T) {
	for _, scheme := range []string{"Bearer", "bearer"} {
		rec := do(t, "/me", scheme+" user-token")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200; body %s", scheme, rec.Code, rec.Body)
		}
		var got map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if got["user_id"] != "u_1" || got["username"] != "alice" {
			t.Fatalf("%s: body = %v", scheme, got)
		}
	}
}

func TestRequireAdminForbidsNonAdmin(t *testing.T) {
	rec := do(t, "/admin", "Bearer user-token")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec); code != "forbidden" {
		t.Fatalf("code = %q, want forbidden", code)
	}
}

func TestRequireAdminAllowsAdmin(t *testing.T) {
	if rec := do(t, "/admin", "Bearer admin-token"); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}

func TestRequireAdminWithoutRequireUserIsUnauthorized(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/x", transport.RequireAdmin(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestPrincipalFromWithoutMiddleware(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if _, ok := transport.PrincipalFrom(c); ok {
		t.Fatal("expected no principal")
	}
}

func TestRejectedRequestsNeverReachHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reached := 0
	r := gin.New()
	r.GET("/user", transport.RequireUser(verifier), func(*gin.Context) { reached++ })
	r.GET("/admin", transport.RequireUser(verifier), transport.RequireAdmin(), func(*gin.Context) { reached++ })
	r.GET("/bare-admin", transport.RequireAdmin(), func(*gin.Context) { reached++ })

	for _, tc := range []struct{ path, auth, code string }{
		{"/user", "", "unauthenticated"},
		{"/user", "Bearer nope", "unauthenticated"},
		{"/admin", "Bearer user-token", "forbidden"},
		{"/bare-admin", "", "unauthenticated"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if got := errorCode(t, rec); got != tc.code {
			t.Errorf("%s %q: code = %q, want %q", tc.path, tc.auth, got, tc.code)
		}
	}
	if reached != 0 {
		t.Fatalf("handler ran %d times for rejected requests", reached)
	}
}
