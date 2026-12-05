package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// creds is the token and session a logged-in TUI would hold.
type creds struct{ token, session string }

func (c creds) Token() string     { return c.token }
func (c creds) SessionID() string { return c.session }

// recorded is what the fake backend saw.
type recorded struct {
	method, path, query, auth, sessionID, body string
}

// backend answers every request with status, headers and body, and records it.
func backend(t *testing.T, status int, header map[string]string, body string) (*httptest.Server, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*rec = recorded{
			method: r.Method, path: r.URL.EscapedPath(), query: r.URL.RawQuery,
			auth: r.Header.Get("Authorization"), sessionID: r.Header.Get("X-Session-ID"),
			body: string(b),
		}
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func newClient(srv *httptest.Server, c creds) *api.Client {
	return api.New(srv.URL, c, 5*time.Second)
}

func TestLoginDecodesTokenAndUser(t *testing.T) {
	srv, rec := backend(t, 200, nil,
		`{"token":"jwt-abc","user":{"id":"u_1","username":"alice","is_admin":false}}`)

	got, err := newClient(srv, creds{}).Login(context.Background(), "alice", "secret123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	want := api.Session{Token: "jwt-abc", User: api.User{ID: "u_1", Username: "alice", IsAdmin: false}}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if rec.method != "POST" || rec.path != "/api/auth/login" {
		t.Errorf("request %s %s, want POST /api/auth/login", rec.method, rec.path)
	}
	if rec.body != `{"username":"alice","password":"secret123"}` {
		t.Errorf("body %s", rec.body)
	}
}

func TestErrorEnvelopeBecomesTypedError(t *testing.T) {
	srv, _ := backend(t, 401, nil,
		`{"error":{"code":"invalid_credentials","message":"invalid username or password"}}`)

	_, err := newClient(srv, creds{}).Login(context.Background(), "alice", "wrongpass1")

	var apiErr *api.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *api.Error", err)
	}
	want := api.Error{Status: 401, Code: "invalid_credentials", Message: "invalid username or password"}
	if *apiErr != want {
		t.Fatalf("got %+v, want %+v", *apiErr, want)
	}
	if err.Error() != "invalid username or password" {
		t.Errorf("Error() = %q, want the envelope message", err.Error())
	}
}

func TestSearchSendsBearerTokenAndDecodesManga(t *testing.T) {
	srv, rec := backend(t, 200, nil,
		`{"manga":[{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","genres":["Action","Adventure"],"status":"ongoing","total_chapters":1100,"description":"Pirates."}]}`)

	got, err := newClient(srv, creds{token: "jwt-abc"}).Search(context.Background(), "one piece")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d manga, want 1", len(got))
	}
	m := got[0]
	if m.ID != "one-piece" || m.Title != "One Piece" || m.Author != "Eiichiro Oda" ||
		len(m.Genres) != 2 || m.Genres[1] != "Adventure" || m.Status != "ongoing" ||
		m.TotalChapters != 1100 || m.Description != "Pirates." {
		t.Fatalf("decoded %+v", m)
	}
	if rec.auth != "Bearer jwt-abc" {
		t.Errorf("Authorization = %q, want Bearer jwt-abc", rec.auth)
	}
	if rec.method != "GET" || rec.path != "/api/manga" || rec.query != "q=one+piece" {
		t.Errorf("request %s %s?%s, want GET /api/manga?q=one+piece", rec.method, rec.path, rec.query)
	}
}

func TestSearchWithNoMatchesReturnsEmptyList(t *testing.T) {
	srv, _ := backend(t, 200, nil, `{"manga":[]}`)

	got, err := newClient(srv, creds{token: "jwt-abc"}).Search(context.Background(), "zzz")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d manga, want 0", len(got))
	}
}

func TestDetailsReturnsMangaAndXCache(t *testing.T) {
	srv, rec := backend(t, 200, map[string]string{"X-Cache": "HIT"},
		`{"manga":{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","genres":["Action"],"status":"ongoing","total_chapters":1100,"description":"Pirates."}}`)

	m, cache, err := newClient(srv, creds{token: "jwt-abc"}).Details(context.Background(), "one-piece")
	if err != nil {
		t.Fatalf("Details: %v", err)
	}
	if m.ID != "one-piece" || m.Title != "One Piece" || m.TotalChapters != 1100 {
		t.Fatalf("decoded %+v", m)
	}
	if cache != "HIT" {
		t.Errorf("cache = %q, want HIT", cache)
	}
	if rec.method != "GET" || rec.path != "/api/manga/one-piece" || rec.auth != "Bearer jwt-abc" {
		t.Errorf("request %s %s auth %q", rec.method, rec.path, rec.auth)
	}
}

func TestDetailsUnknownMangaIsNotFound(t *testing.T) {
	srv, _ := backend(t, 404, nil, `{"error":{"code":"manga_not_found","message":"manga not found"}}`)

	_, _, err := newClient(srv, creds{token: "jwt-abc"}).Details(context.Background(), "nope")

	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "manga_not_found" {
		t.Fatalf("err = %v, want api.Error with code manga_not_found", err)
	}
}

const entryJSON = `{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":25,"total_chapters":1100,"version":2,"updated_at":"2026-12-07T10:00:00Z"}`

func TestUpdateProgressSendsSessionIDAndDecodesEntry(t *testing.T) {
	srv, rec := backend(t, 200, nil, `{"entry":`+entryJSON+`}`)

	got, err := newClient(srv, creds{token: "jwt-abc", session: "s_abc"}).
		UpdateProgress(context.Background(), "one-piece", 25, "reading")
	if err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	want := api.Entry{MangaID: "one-piece", Title: "One Piece", Status: "reading",
		CurrentChapter: 25, TotalChapters: 1100, Version: 2, UpdatedAt: "2026-12-07T10:00:00Z"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if rec.method != "PUT" || rec.path != "/api/library/one-piece/progress" {
		t.Errorf("request %s %s, want PUT /api/library/one-piece/progress", rec.method, rec.path)
	}
	if rec.sessionID != "s_abc" {
		t.Errorf("X-Session-ID = %q, want s_abc", rec.sessionID)
	}
	if rec.auth != "Bearer jwt-abc" {
		t.Errorf("Authorization = %q", rec.auth)
	}
	if rec.body != `{"current_chapter":25,"status":"reading"}` {
		t.Errorf("body %s", rec.body)
	}
}

func TestUpdateProgressWithoutSessionOmitsHeader(t *testing.T) {
	srv, rec := backend(t, 200, nil, `{"entry":`+entryJSON+`}`)

	if _, err := newClient(srv, creds{token: "jwt-abc"}).
		UpdateProgress(context.Background(), "one-piece", 25, "reading"); err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	if rec.sessionID != "" {
		t.Errorf("X-Session-ID = %q, want none", rec.sessionID)
	}
}

func TestUpdateProgressInvalidChapterCarriesCode(t *testing.T) {
	srv, _ := backend(t, 400, nil,
		`{"error":{"code":"invalid_chapter","message":"chapter must be between 0 and 1100"}}`)

	_, err := newClient(srv, creds{token: "jwt-abc"}).
		UpdateProgress(context.Background(), "one-piece", 1101, "reading")

	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != "invalid_chapter" ||
		apiErr.Message != "chapter must be between 0 and 1100" {
		t.Fatalf("err = %v, want invalid_chapter envelope", err)
	}
}

func TestLibraryListsEntries(t *testing.T) {
	srv, rec := backend(t, 200, nil, `{"entries":[`+entryJSON+`]}`)

	got, err := newClient(srv, creds{token: "jwt-abc"}).Library(context.Background())
	if err != nil {
		t.Fatalf("Library: %v", err)
	}
	if len(got) != 1 || got[0].MangaID != "one-piece" || got[0].Version != 2 || got[0].CurrentChapter != 25 {
		t.Fatalf("got %+v", got)
	}
	if rec.method != "GET" || rec.path != "/api/library" || rec.auth != "Bearer jwt-abc" {
		t.Errorf("request %s %s auth %q", rec.method, rec.path, rec.auth)
	}
}

func TestAddToLibrarySendsMangaAndStatus(t *testing.T) {
	srv, rec := backend(t, 201, nil,
		`{"entry":{"manga_id":"one-piece","title":"One Piece","status":"plan-to-read","current_chapter":0,"total_chapters":1100,"version":1,"updated_at":"2026-12-07T10:00:00Z"}}`)

	got, err := newClient(srv, creds{token: "jwt-abc"}).AddToLibrary(context.Background(), "one-piece", "plan-to-read")
	if err != nil {
		t.Fatalf("AddToLibrary: %v", err)
	}
	if got.MangaID != "one-piece" || got.Version != 1 || got.Status != "plan-to-read" {
		t.Fatalf("got %+v", got)
	}
	if rec.method != "POST" || rec.path != "/api/library" {
		t.Errorf("request %s %s, want POST /api/library", rec.method, rec.path)
	}
	if rec.body != `{"manga_id":"one-piece","status":"plan-to-read"}` {
		t.Errorf("body %s", rec.body)
	}
}

func TestAddToLibraryTwiceIsConflict(t *testing.T) {
	srv, _ := backend(t, 409, nil,
		`{"error":{"code":"already_in_library","message":"manga already in library"}}`)

	_, err := newClient(srv, creds{token: "jwt-abc"}).AddToLibrary(context.Background(), "one-piece", "plan-to-read")

	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Status != 409 || apiErr.Code != "already_in_library" {
		t.Fatalf("err = %v, want 409 already_in_library", err)
	}
}

func TestRegisterSendsCredentialsAndDecodesUser(t *testing.T) {
	srv, rec := backend(t, 201, nil, `{"user":{"id":"u_1","username":"alice","is_admin":false}}`)

	got, err := newClient(srv, creds{}).Register(context.Background(), "alice", "secret123")
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got != (api.User{ID: "u_1", Username: "alice"}) {
		t.Fatalf("got %+v", got)
	}
	if rec.method != "POST" || rec.path != "/api/auth/register" || rec.auth != "" {
		t.Errorf("request %s %s auth %q", rec.method, rec.path, rec.auth)
	}
	if rec.body != `{"username":"alice","password":"secret123"}` {
		t.Errorf("body %s", rec.body)
	}
}

func TestHangingBackendTimesOutAsUnavailable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := api.New(srv.URL, creds{token: "jwt-abc"}, 200*time.Millisecond)
	start := time.Now()
	_, err := c.Search(context.Background(), "one")
	elapsed := time.Since(start)

	if !errors.Is(err, api.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("took %v, want about 200ms", elapsed)
	}
}

func TestBackendHangingMidBodyTimesOutAsUnavailable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"manga":[`)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := api.New(srv.URL, creds{token: "jwt-abc"}, 200*time.Millisecond)
	start := time.Now()
	_, err := c.Search(context.Background(), "one")

	if !errors.Is(err, api.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("took %v, want about 200ms", elapsed)
	}
}

func TestUnreachableBackendIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	_, err := api.New(url, creds{}, time.Second).Login(context.Background(), "alice", "secret123")

	if !errors.Is(err, api.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestNonEnvelopeErrorStillTyped(t *testing.T) {
	srv, _ := backend(t, 502, nil, `<html>bad gateway</html>`)

	_, err := newClient(srv, creds{}).Login(context.Background(), "alice", "secret123")

	var apiErr *api.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *api.Error", err)
	}
	if apiErr.Status != 502 || apiErr.Code != "" {
		t.Fatalf("got %+v, want status 502 and empty code", *apiErr)
	}
}

func TestIDsAndQueriesAreEscaped(t *testing.T) {
	srv, rec := backend(t, 200, nil, `{"manga":[],"entry":`+entryJSON+`}`)
	c := newClient(srv, creds{token: "jwt-abc"})

	if _, err := c.Search(context.Background(), "x&limit=1"); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if rec.path != "/api/manga" || rec.query != "q=x%26limit%3D1" {
		t.Errorf("search sent %s?%s, want /api/manga?q=x%%26limit%%3D1", rec.path, rec.query)
	}

	_, _, _ = c.Details(context.Background(), "a/b")
	if rec.path != "/api/manga/a%2Fb" {
		t.Errorf("details path %s, want /api/manga/a%%2Fb", rec.path)
	}

	if _, err := c.UpdateProgress(context.Background(), "a/b", 1, "reading"); err != nil {
		t.Fatalf("UpdateProgress: %v", err)
	}
	if rec.path != "/api/library/a%2Fb/progress" {
		t.Errorf("progress path %s, want /api/library/a%%2Fb/progress", rec.path)
	}
}

func TestReleaseSendsTotalChaptersAndDecodesManga(t *testing.T) {
	srv, rec := backend(t, 200, nil,
		`{"manga":{"id":"berserk","title":"Berserk","total_chapters":387}}`)

	m, err := newClient(srv, creds{token: "admin-jwt"}).Release(context.Background(), "berserk", 387)
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if m.ID != "berserk" || m.TotalChapters != 387 {
		t.Fatalf("decoded %+v", m)
	}
	if rec.method != "POST" || rec.path != "/api/admin/manga/berserk/release" || rec.auth != "Bearer admin-jwt" {
		t.Errorf("request %s %s auth %q", rec.method, rec.path, rec.auth)
	}
	if rec.body != `{"total_chapters":387}` {
		t.Errorf("body = %s", rec.body)
	}
}

func TestReleaseByNonAdminIsForbidden(t *testing.T) {
	srv, _ := backend(t, 403, nil, `{"error":{"code":"forbidden","message":"admin only"}}`)

	_, err := newClient(srv, creds{token: "user-jwt"}).Release(context.Background(), "berserk", 387)
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Status != 403 || apiErr.Code != "forbidden" {
		t.Fatalf("err = %v, want 403 forbidden", err)
	}
}
