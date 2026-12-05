package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/catalog/transport"
	idomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	itransport "github.com/dylantranee/manga-hub/internal/identity/transport"
)

type fakeReleaser struct {
	err      error
	gotID    string
	gotTotal *int
	calls    int
}

func (f *fakeReleaser) Release(_ context.Context, id string, total *int) (domain.Manga, error) {
	f.calls++
	f.gotID, f.gotTotal = id, total
	if f.err != nil {
		return domain.Manga{}, f.err
	}
	n := 1101
	if total != nil {
		n = *total
	}
	return domain.Manga{ID: id, Title: "One Piece", TotalChapters: n}, nil
}

type fakeVerifier struct{}

func (fakeVerifier) Verify(tok string) (idomain.Principal, error) {
	switch tok {
	case "admin":
		return idomain.Principal{UserID: "u_0", Username: "admin", IsAdmin: true}, nil
	case "user":
		return idomain.Principal{UserID: "u_1", Username: "alice"}, nil
	}
	return idomain.Principal{}, idomain.ErrInvalidToken
}

func serve(t *testing.T, rel *fakeReleaser, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	admin := r.Group("/api/admin", itransport.RequireUser(fakeVerifier{}), itransport.RequireAdmin())
	transport.RegisterAdminRoutes(admin, rel)

	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(http.MethodPost, "/api/admin/manga/one-piece/release", nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, "/api/admin/manga/one-piece/release", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code == "" || body.Error.Message == "" {
		t.Fatalf("body %q is not a complete error envelope (%v)", rec.Body.String(), err)
	}
	return body.Error.Code
}

func TestReleaseRequiresAdmin(t *testing.T) {
	cases := map[string]struct {
		token string
		want  int
	}{
		"no token":  {"", http.StatusUnauthorized},
		"bad token": {"zzz", http.StatusUnauthorized},
		"non-admin": {"user", http.StatusForbidden},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rel := &fakeReleaser{}
			if rec := serve(t, rel, tc.token, ""); rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if rel.calls != 0 {
				t.Fatal("releaser called without admin rights")
			}
		})
	}
}

func TestReleaseWithoutBodyUsesDefault(t *testing.T) {
	rel := &fakeReleaser{}
	rec := serve(t, rel, "admin", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rel.gotID != "one-piece" || rel.gotTotal != nil {
		t.Fatalf("id %q total %v", rel.gotID, rel.gotTotal)
	}
	var body map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %s: %v", rec.Body, err)
	}
	m := body["manga"]
	if m["id"] != "one-piece" || m["title"] != "One Piece" || m["total_chapters"] != float64(1101) {
		t.Fatalf("manga JSON = %v, want keys id/title/total_chapters", m)
	}
}

func TestReleaseWithExplicitTotal(t *testing.T) {
	rel := &fakeReleaser{}
	rec := serve(t, rel, "admin", `{"total_chapters":1105}`)
	if rec.Code != http.StatusOK || rel.gotTotal == nil || *rel.gotTotal != 1105 {
		t.Fatalf("status %d total %v body %s", rec.Code, rel.gotTotal, rec.Body)
	}
}

func TestReleaseRejectsMalformedBody(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      `{`,
		"wrong type":    `{"total_chapters":"ten"}`,
		"unknown only":  `{"chapters":5}`,
		"trailing data": `{"total_chapters":5} garbage`,
		"two objects":   `{"total_chapters":5}{"total_chapters":6}`,
	} {
		t.Run(name, func(t *testing.T) {
			rel := &fakeReleaser{}
			rec := serve(t, rel, "admin", body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if code := errorCode(t, rec); code != "invalid_input" {
				t.Fatalf("code = %q", code)
			}
			if rel.calls != 0 {
				t.Fatal("releaser called with malformed body")
			}
		})
	}
}

func TestReleaseMapsDomainErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrNotFound, http.StatusNotFound, "manga_not_found"},
		{domain.ErrInvalidRelease, http.StatusBadRequest, "invalid_release"},
		{domain.ErrUnavailable, http.StatusServiceUnavailable, "catalog_unavailable"},
		{errors.New("disk on fire"), http.StatusInternalServerError, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			wrapped := errors.Join(tc.err, errors.New("detail"))
			rec := serve(t, &fakeReleaser{err: wrapped}, "admin", "")
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Fatalf("code = %q, want %q", code, tc.code)
			}
			if tc.status == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "disk on fire") {
				t.Fatal("internal error details leaked to client")
			}
		})
	}
}

func TestReleaseTreatsWhitespaceBodyAsEmpty(t *testing.T) {
	rel := &fakeReleaser{}
	if rec := serve(t, rel, "admin", "  \n "); rec.Code != http.StatusOK || rel.gotTotal != nil {
		t.Fatalf("status %d total %v", rec.Code, rel.gotTotal)
	}
}
