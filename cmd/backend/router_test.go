package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
)

func init() { gin.SetMode(gin.TestMode) }

type fakeCatalog struct {
	catalogdomain.Catalog
	err error
}

func (f *fakeCatalog) UpdateChapters(_ context.Context, id string, total int) (catalogdomain.Manga, error) {
	if f.err != nil {
		return catalogdomain.Manga{}, f.err
	}
	return catalogdomain.Manga{ID: id, Title: "One Piece", TotalChapters: total}, nil
}

type fakeNotifier struct {
	events []catalogdomain.ChapterReleased
}

func (f *fakeNotifier) NotifyChapterReleased(_ context.Context, ev catalogdomain.ChapterReleased) error {
	f.events = append(f.events, ev)
	return nil
}

type harness struct {
	router   http.Handler
	tokens   *identityinfra.TokenService
	notifier *fakeNotifier
}

func newHarness(catalogErr error) harness {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tokens := identityinfra.NewTokenService([]byte("test-secret"), time.Hour)
	n := &fakeNotifier{}
	r := newRouter(routerDeps{
		Verifier: tokens,
		Release:  catalogapp.NewReleaseChapters(&fakeCatalog{err: catalogErr}, n, log),
		Log:      log,
	})
	return harness{router: r, tokens: tokens, notifier: n}
}

func (h harness) token(t *testing.T, admin bool) string {
	t.Helper()
	tok, err := h.tokens.Issue(identitydomain.Claims{UserID: "u_1", Username: "alice", IsAdmin: admin})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (h harness) do(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

// errorCode decodes the {"error":{"code","message"}} envelope.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code == "" || env.Error.Message == "" {
		t.Fatalf("body %q is not an error envelope", rec.Body.String())
	}
	return env.Error.Code
}

func TestHealthNeedsNoAuth(t *testing.T) {
	rec := newHarness(nil).do("GET", "/api/health", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

const releasePath = "/api/admin/manga/one-piece/release"

func TestReleaseRejectsMissingOrBadToken(t *testing.T) {
	h := newHarness(nil)
	for name, header := range map[string]string{
		"no header":  "",
		"bad token":  "Bearer not-a-jwt",
		"not bearer": "Basic dXNlcjpwYXNz",
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("POST", releasePath, strings.NewReader(`{"total_chapters":1101}`))
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			rec := httptest.NewRecorder()
			h.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			errorCode(t, rec)
		})
	}
	if len(h.notifier.events) != 0 {
		t.Fatal("notifier called for unauthenticated request")
	}
}

func TestReleaseForbiddenForNonAdmin(t *testing.T) {
	h := newHarness(nil)
	// The admin check comes before body validation, so an invalid body is 403 too.
	for _, body := range []string{`{"total_chapters":1101}`, `{}`} {
		rec := h.do("POST", releasePath, h.token(t, false), body)
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "forbidden" {
			t.Fatalf("body %s: got %d %s, want 403 forbidden", body, rec.Code, rec.Body.String())
		}
	}
	if len(h.notifier.events) != 0 {
		t.Fatal("notifier called for non-admin")
	}
}

func TestReleaseRejectsBadBody(t *testing.T) {
	h := newHarness(nil)
	cases := map[string]struct{ body, code string }{
		"empty":         {"", "invalid_body"},
		"not json":      {"chapters please", "invalid_body"},
		"string":        {`{"total_chapters":"1101"}`, "invalid_body"},
		"trailing data": {`{"total_chapters":1101} garbage`, "invalid_body"},
		"missing field": {`{}`, "invalid_chapter"},
		"zero":          {`{"total_chapters":0}`, "invalid_chapter"},
		"negative":      {`{"total_chapters":-5}`, "invalid_chapter"},
		// 2^32 + 1101 would wrap to 1101 in the int32 proto field.
		"above int32": {`{"total_chapters":4294968397}`, "invalid_chapter"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := h.do("POST", releasePath, h.token(t, true), tc.body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != tc.code {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body.String(), tc.code)
			}
		})
	}
	if len(h.notifier.events) != 0 {
		t.Fatal("notifier called for invalid body")
	}
}

func TestReleaseMapsCatalogErrors(t *testing.T) {
	cases := []struct {
		err  error
		want int
		code string
	}{
		{catalogdomain.ErrNotFound, http.StatusNotFound, "manga_not_found"},
		{catalogdomain.ErrInvalidArgument, http.StatusBadRequest, "invalid_argument"},
		{catalogdomain.ErrUnavailable, http.StatusServiceUnavailable, "catalog_unavailable"},
		{errors.New("something else"), http.StatusInternalServerError, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			h := newHarness(fmt.Errorf("wrapped: %w", tc.err))
			rec := h.do("POST", releasePath, h.token(t, true), `{"total_chapters":1101}`)
			if rec.Code != tc.want || errorCode(t, rec) != tc.code {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body.String(), tc.want, tc.code)
			}
			if len(h.notifier.events) != 0 {
				t.Fatal("notifier called although catalog failed")
			}
		})
	}
}

func TestReleaseSucceedsAndNotifies(t *testing.T) {
	h := newHarness(nil)
	rec := h.do("POST", releasePath, h.token(t, true), `{"total_chapters":1101}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Manga struct {
			ID            string `json:"id"`
			Title         string `json:"title"`
			TotalChapters int    `json:"total_chapters"`
		} `json:"manga"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Manga.ID != "one-piece" || body.Manga.TotalChapters != 1101 || !strings.Contains(rec.Body.String(), `"genres":[]`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
	want := catalogdomain.ChapterReleased{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}
	if len(h.notifier.events) != 1 || h.notifier.events[0] != want {
		t.Fatalf("events = %+v", h.notifier.events)
	}
}

func TestWebSocketRouteRequiresAuthBeforeUpgrade(t *testing.T) {
	h := newHarness(nil)
	upgrade := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/ws", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		return rec
	}

	if rec := upgrade(""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d, want 401", rec.Code)
	}
	// With a valid token the request reaches the discussion handler: the
	// placeholder answers 501. Partner: update this to expect 101 Switching Protocols.
	if rec := upgrade(h.token(t, false)); rec.Code != http.StatusNotImplemented {
		t.Fatalf("valid token: status = %d, want 501 from the discussion placeholder", rec.Code)
	}
}

func TestUnknownRouteUsesErrorEnvelope(t *testing.T) {
	rec := newHarness(nil).do("GET", "/api/nope", "", "")
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestPanicUsesErrorEnvelope(t *testing.T) {
	h := newHarness(nil)
	// A nil Release use case panics inside the handler.
	r := newRouter(routerDeps{Verifier: h.tokens, Release: nil, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	req := httptest.NewRequest("POST", releasePath, strings.NewReader(`{"total_chapters":1101}`))
	req.Header.Set("Authorization", "Bearer "+h.token(t, true))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || errorCode(t, rec) != "internal" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}
