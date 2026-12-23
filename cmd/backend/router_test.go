package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	cataloginfra "github.com/dylantranee/manga-hub/internal/catalog/infra"
	discussiontransport "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identityapp "github.com/dylantranee/manga-hub/internal/identity/app"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
)

func init() { gin.SetMode(gin.TestMode) }

// fakeCatalog stands in for the gRPC catalog. It holds a fixed set of records
// and counts GetManga calls so cache tests can tell a HIT from a MISS.
type fakeCatalog struct {
	mu       sync.Mutex
	err      error
	records  map[string]catalogdomain.Manga
	getCalls int
	gotLimit int
	gotQuery string
	// afterRead, if set, runs once after GetManga has read its record and
	// before it returns, to interleave another request deterministically.
	afterRead func()
}

func newFakeCatalog(err error) *fakeCatalog {
	return &fakeCatalog{err: err, records: map[string]catalogdomain.Manga{
		"one-piece": {ID: "one-piece", Title: "One Piece", Author: "Eiichiro Oda", Genres: []string{"action", "adventure"},
			Status: "ongoing", TotalChapters: 1100, Description: "Pirates."},
		"naruto": {ID: "naruto", Title: "Naruto", Author: "Masashi Kishimoto", Genres: []string{"action"},
			Status: "completed", TotalChapters: 700, Description: "Ninjas."},
	}}
}

func (f *fakeCatalog) SearchManga(_ context.Context, query string, limit int) ([]catalogdomain.Manga, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotQuery, f.gotLimit = query, limit
	if f.err != nil {
		return nil, f.err
	}
	var out []catalogdomain.Manga
	for _, id := range []string{"naruto", "one-piece"} {
		m := f.records[id]
		if strings.Contains(strings.ToLower(m.Title), strings.ToLower(query)) && len(out) < limit {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeCatalog) GetManga(_ context.Context, id string) (catalogdomain.Manga, error) {
	f.mu.Lock()
	f.getCalls++
	m, ok := f.records[id]
	err := f.err
	hook := f.afterRead
	f.afterRead = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return catalogdomain.Manga{}, err
	}
	if !ok {
		return catalogdomain.Manga{}, catalogdomain.ErrNotFound
	}
	return m, nil
}

func (f *fakeCatalog) UpdateChapters(_ context.Context, id string, total int) (catalogdomain.Manga, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return catalogdomain.Manga{}, f.err
	}
	m, ok := f.records[id]
	if !ok {
		m = catalogdomain.Manga{ID: id, Title: "One Piece"}
	}
	m.TotalChapters = total
	f.records[id] = m
	return m, nil
}

func (f *fakeCatalog) gets() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getCalls
}

type fakeNotifier struct {
	events []catalogdomain.ChapterReleased
}

func (f *fakeNotifier) NotifyChapterReleased(_ context.Context, ev catalogdomain.ChapterReleased) error {
	f.events = append(f.events, ev)
	return nil
}

// recordingPublisher is the progress-publisher port; it records every event.
type recordingPublisher struct {
	mu     sync.Mutex
	events []librarydomain.ProgressUpdated
}

func (p *recordingPublisher) PublishProgress(_ context.Context, ev librarydomain.ProgressUpdated) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, ev)
	return nil
}

func (p *recordingPublisher) published() []librarydomain.ProgressUpdated {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]librarydomain.ProgressUpdated(nil), p.events...)
}

type harness struct {
	router    http.Handler
	tokens    *identityinfra.TokenService
	accounts  *identityapp.Accounts
	notifier  *fakeNotifier
	catalog   *fakeCatalog
	publisher *recordingPublisher
}

// harnessOpts varies the router harness. The zero value is a healthy fake
// catalog, no cache and discarded logs.
type harnessOpts struct {
	CatalogErr error                    // returned by every fake catalog call
	Cache      catalogdomain.MangaCache // nil disables caching
	Logs       io.Writer                // backend log output; nil discards it
	// Publisher receives library progress events; nil uses a
	// recordingPublisher, available as harness.publisher.
	Publisher librarydomain.ProgressPublisher
	// Discussion supplies the instance used by the production-style mount.
	Discussion *discussiontransport.Server
}

// newHarness builds the real router with the real identity stack on a
// temp-dir SQLite database, and the real library on the same database; only
// the catalog, the notifier and (unless given) the progress publisher are fakes.
func newHarness(t *testing.T, o harnessOpts) harness {
	t.Helper()
	logs := o.Logs
	if logs == nil {
		logs = io.Discard
	}
	log := slog.New(slog.NewTextHandler(logs, nil))
	tokens := identityinfra.NewTokenService([]byte("test-secret"), time.Hour)
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	accounts, err := newAccounts(db, tokens, bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	n := &fakeNotifier{}
	cat := newFakeCatalog(o.CatalogErr)
	rec := &recordingPublisher{}
	var pub librarydomain.ProgressPublisher = rec
	if o.Publisher != nil {
		pub = o.Publisher
	}
	library, err := newLibrary(db, cat, pub, log)
	if err != nil {
		t.Fatal(err)
	}
	r := newRouter(routerDeps{
		Verifier:   tokens,
		Accounts:   accounts,
		Release:    catalogapp.NewReleaseChapters(cat, n, o.Cache, log),
		Discovery:  catalogapp.NewDiscovery(cat, o.Cache, log),
		Library:    library,
		Discussion: o.Discussion,
		Log:        log,
	})
	return harness{router: r, tokens: tokens, accounts: accounts, notifier: n, catalog: cat, publisher: rec}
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
	rec := newHarness(t, harnessOpts{}).do("GET", "/api/health", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

const releasePath = "/api/admin/manga/one-piece/release"

func TestReleaseRejectsMissingOrBadToken(t *testing.T) {
	h := newHarness(t, harnessOpts{})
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
	h := newHarness(t, harnessOpts{})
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
	h := newHarness(t, harnessOpts{})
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
		"int32 max+1": {`{"total_chapters":2147483648}`, "invalid_chapter"},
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

// Decoder errors name Go types and struct fields; clients get fixed text.
func TestMalformedBodyDoesNotExposeGoTypes(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok := h.token(t, true)
	const want = `{"error":{"code":"invalid_body","message":"body must be one JSON object with valid field types, at most 1 MiB"}}`
	for _, tc := range []struct{ method, path, body string }{
		{"POST", releasePath, `[]`},
		{"POST", releasePath, `{"total_chapters":"1101"}`},
		{"POST", releasePath, `{"total_chapters":1101} garbage`},
		{"POST", "/api/library", `[]`},
		{"PUT", "/api/library/one-piece/progress", `{"current_chapter":"5"}`},
	} {
		t.Run(tc.path+" "+tc.body, func(t *testing.T) {
			rec := h.do(tc.method, tc.path, tok, tc.body)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != want {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body.String(), want)
			}
		})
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
			h := newHarness(t, harnessOpts{CatalogErr: fmt.Errorf("wrapped: %w", tc.err)})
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
	h := newHarness(t, harnessOpts{})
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
	if body.Manga.ID != "one-piece" || body.Manga.TotalChapters != 1101 || !strings.Contains(rec.Body.String(), `"genres":["action","adventure"]`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
	want := catalogdomain.ChapterReleased{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}
	if len(h.notifier.events) != 1 || h.notifier.events[0] != want {
		t.Fatalf("events = %+v", h.notifier.events)
	}
}

func TestWebSocketRouteRequiresAuthBeforeUpgrade(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	// A real HTTP server supports hijacking and exposes the actual handshake.
	httpServer := httptest.NewServer(h.router)
	t.Cleanup(httpServer.Close)
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	dial := func(token string) (*websocket.Conn, *http.Response, error) {
		headers := make(http.Header)
		if token != "" {
			headers.Set("Authorization", "Bearer "+token)
		}
		dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
		return dialer.DialContext(t.Context(), url, headers)
	}

	rejected := []struct {
		name   string
		issuer *identityinfra.TokenService
	}{
		{name: "missing"},
		{name: "wrong signing key", issuer: identityinfra.NewTokenService([]byte("wrong-key"), time.Hour)},
		{name: "expired", issuer: identityinfra.NewTokenService([]byte("test-secret"), -time.Hour)},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			var token string
			if tc.issuer != nil {
				var err error
				token, err = tc.issuer.Issue(identitydomain.Claims{UserID: "u_1", Username: "alice"})
				if err != nil {
					t.Fatal(err)
				}
			}
			conn, res, err := dial(token)
			if conn != nil {
				conn.Close()
			}
			if res != nil {
				defer res.Body.Close()
			}
			if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
				t.Fatalf("handshake response = %v, error = %v, want 401", res, err)
			}
			var env struct {
				Error struct{ Code string }
			}
			if err := json.NewDecoder(res.Body).Decode(&env); err != nil || env.Error.Code != "unauthorized" {
				t.Fatalf("unauthorized envelope = %+v, error = %v", env, err)
			}
		})
	}

	conn, res, err := dial(h.token(t, false))
	if err != nil {
		if res != nil {
			res.Body.Close()
		}
		t.Fatal(err)
	}
	defer conn.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", res.StatusCode)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"join","room":"general"}`)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var event struct{ Type, Room, User string }
	if err := conn.ReadJSON(&event); err != nil || event.Type != "joined" || event.Room != "general" || event.User != "alice" {
		t.Fatalf("join event = %+v, error = %v", event, err)
	}
	if err := conn.ReadJSON(&event); err != nil || event.Type != "members" {
		t.Fatalf("members event = %+v, error = %v", event, err)
	}
}

// discussionCleanupLog pauses the handler just before its deferred cleanup.
// The log sink lets the test observe shutdown without inspecting the hub.
type discussionCleanupLog struct {
	reached chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (l *discussionCleanupLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("discussion connection ended")) {
		l.once.Do(func() { close(l.reached) })
		<-l.resume
	}
	return len(p), nil
}

func TestWebSocketInjectedServerShutsDownWithBackend(t *testing.T) {
	gate := &discussionCleanupLog{reached: make(chan struct{}), resume: make(chan struct{})}
	discussionLog := slog.New(slog.NewTextHandler(gate, &slog.HandlerOptions{Level: slog.LevelDebug}))
	discussion := discussiontransport.NewServer(discussionLog, nil)
	h := newHarness(t, harnessOpts{Discussion: discussion})
	httpServer := httptest.NewServer(h.router)
	t.Cleanup(httpServer.Close)
	var release sync.Once
	resume := func() { release.Do(func() { close(gate.resume) }) }
	t.Cleanup(func() {
		resume()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := discussion.Shutdown(ctx); err != nil {
			t.Errorf("discussion cleanup: %v", err)
		}
	})

	health, err := httpServer.Client().Get(httpServer.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var status struct{ Status string }
	err = json.NewDecoder(health.Body).Decode(&status)
	health.Body.Close()
	if err != nil || health.StatusCode != http.StatusOK || status.Status != "ok" {
		t.Fatalf("public HTTP health = %d %+v, error = %v", health.StatusCode, status, err)
	}
	if rec := h.do("GET", "/api/library", "", ""); rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
		t.Fatalf("protected HTTP response = %d %s, want unauthorized", rec.Code, rec.Body)
	}

	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	dial := func(headers http.Header) (*websocket.Conn, int, error) {
		conn, res, err := dialer.DialContext(t.Context(), url, headers)
		if res == nil {
			return conn, 0, err
		}
		res.Body.Close()
		return conn, res.StatusCode, err
	}
	unauthenticated, code, err := dial(nil)
	if unauthenticated != nil {
		unauthenticated.Close()
	}
	if err == nil || code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated handshake = %d, error = %v, want 401", code, err)
	}
	conn, code, err := dial(http.Header{"Authorization": []string{"Bearer " + h.token(t, false)}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("authenticated handshake = %d, want 101", code)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"join","room":"general"}`)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var event struct{ Type, Room, User string }
	if err := conn.ReadJSON(&event); err != nil || event.Type != "joined" || event.Room != "general" || event.User != "alice" {
		t.Fatalf("join event = %+v, error = %v", event, err)
	}
	if err := conn.ReadJSON(&event); err != nil || event.Type != "members" {
		t.Fatalf("members event = %+v, error = %v", event, err)
	}

	done := make(chan struct{})
	go func() {
		shutdown(httpServer.Config, discussion, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()
	select {
	case <-gate.reached:
	case <-done:
		t.Fatal("backend shutdown completed before the injected server began connection cleanup")
	case <-time.After(5 * time.Second):
		t.Fatal("backend shutdown did not close the injected server's connection")
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _, err = conn.ReadMessage()
	var netErr net.Error
	if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("active WebSocket read = %v, want a closed connection", err)
	}
	select {
	case <-done:
		t.Fatal("backend shutdown returned before the admitted handler could clean up")
	default:
	}
	resume()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("backend shutdown did not finish after releasing connection cleanup")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := discussion.Shutdown(canceled); err != nil {
		t.Fatalf("injected discussion server still has work after backend shutdown: %v", err)
	}
}

func TestUnknownRouteUsesErrorEnvelope(t *testing.T) {
	rec := newHarness(t, harnessOpts{}).do("GET", "/api/nope", "", "")
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestPanicUsesErrorEnvelope(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	// A nil Release use case panics inside the handler.
	r := newRouter(routerDeps{Verifier: h.tokens, Accounts: h.accounts, Release: nil, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	req := httptest.NewRequest("POST", releasePath, strings.NewReader(`{"total_chapters":1101}`))
	req.Header.Set("Authorization", "Bearer "+h.token(t, true))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || errorCode(t, rec) != "internal" {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

// userJSON is the user object in register and login responses.
type userJSON struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"is_admin"`
}

func TestRegisterCreatesAccount(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"secret123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s, want 201", rec.Code, rec.Body.String())
	}
	var body struct {
		User userJSON `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.User.ID, "u_") || body.User.Username != "alice" || body.User.IsAdmin {
		t.Fatalf("user = %+v", body.User)
	}
	if strings.Contains(rec.Body.String(), "secret123") || strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("response leaks the password: %s", rec.Body.String())
	}
}

type loginJSON struct {
	Token string   `json:"token"`
	User  userJSON `json:"user"`
}

func (h harness) login(t *testing.T, username, password string) (*httptest.ResponseRecorder, loginJSON) {
	t.Helper()
	rec := h.do("POST", "/api/auth/login", "", fmt.Sprintf(`{"username":%q,"password":%q}`, username, password))
	var body loginJSON
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}
	return rec, body
}

func TestRegisterThenLoginReturnsUsableToken(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"secret123"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	rec, body := h.login(t, "alice", "secret123")
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status = %d, body %s, want 200", rec.Code, rec.Body.String())
	}
	if body.Token == "" || !strings.HasPrefix(body.User.ID, "u_") || body.User.Username != "alice" || body.User.IsAdmin {
		t.Fatalf("login body = %s", rec.Body.String())
	}
	claims, err := h.tokens.Verify(body.Token)
	if err != nil {
		t.Fatalf("token does not verify: %v", err)
	}
	if claims != (identitydomain.Claims{UserID: body.User.ID, Username: "alice", IsAdmin: false}) {
		t.Fatalf("claims = %+v", claims)
	}
	// RequireUser accepts the token; the release route then refuses a non-admin.
	if rec := h.do("POST", releasePath, body.Token, `{"total_chapters":1101}`); rec.Code != http.StatusForbidden {
		t.Fatalf("protected route: status = %d, want 403 (authenticated, not admin)", rec.Code)
	}
}

func TestLoginRejectsWrongPasswordAndUnknownUserAlike(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"secret123"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	wrong, _ := h.login(t, "alice", "wrongpass1")
	unknown, _ := h.login(t, "bob", "secret123")
	for name, rec := range map[string]*httptest.ResponseRecorder{"wrong password": wrong, "unknown user": unknown} {
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
			t.Fatalf("%s: got %d %s, want 401 invalid_credentials", name, rec.Code, rec.Body.String())
		}
	}
	if wrong.Body.String() != unknown.Body.String() {
		t.Fatalf("responses differ: %s vs %s", wrong.Body.String(), unknown.Body.String())
	}
}

func TestLoginRejectsPasswordOverBcryptLimit(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	pw72 := strings.Repeat("p", 72)
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"`+pw72+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register with 72-byte password: %d %s", rec.Code, rec.Body.String())
	}
	if rec, _ := h.login(t, "alice", pw72); rec.Code != http.StatusOK {
		t.Fatalf("login with 72-byte password: %d, want 200", rec.Code)
	}
	// bcrypt ignores bytes past 72, so this would match if passed through.
	rec, _ := h.login(t, "alice", pw72+"x")
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
		t.Fatalf("73-byte password: got %d %s, want 401 invalid_credentials", rec.Code, rec.Body.String())
	}
}

func TestRegisterRejectsDuplicateUsername(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"secret123"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	// Surrounding spaces are trimmed, so this is the same username.
	rec := h.do("POST", "/api/auth/register", "", `{"username":"  alice ","password":"another123"}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "username_taken" {
		t.Fatalf("got %d %s, want 409 username_taken", rec.Code, rec.Body.String())
	}
	// The original password still works.
	if rec, _ := h.login(t, "alice", "secret123"); rec.Code != http.StatusOK {
		t.Fatalf("login after duplicate: %d", rec.Code)
	}
}

func TestUsernamesAreCaseInsensitive(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"alice","password":"secret123"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.do("POST", "/api/auth/register", "", `{"username":"Alice","password":"another123"}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "username_taken" {
		t.Fatalf("register Alice: got %d %s, want 409 username_taken", rec.Code, rec.Body.String())
	}
	rec, body := h.login(t, "ALICE", "secret123")
	if rec.Code != http.StatusOK {
		t.Fatalf("login ALICE: got %d %s, want 200", rec.Code, rec.Body.String())
	}
	// The stored username keeps the case it was registered with.
	if body.User.Username != "alice" {
		t.Fatalf("username = %q, want alice", body.User.Username)
	}
}

func TestRegisterRejectsInvalidInput(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	cases := map[string]struct{ body, code string }{
		"empty username":      {`{"username":"","password":"secret123"}`, "invalid_input"},
		"whitespace username": {`{"username":"   ","password":"secret123"}`, "invalid_input"},
		"missing username":    {`{"password":"secret123"}`, "invalid_input"},
		"33-char username":    {`{"username":"abcdefghijabcdefghijabcdefghijabc","password":"secret123"}`, "invalid_input"},
		"7-char password":     {`{"username":"alice","password":"secret1"}`, "invalid_input"},
		// bcrypt only accepts up to 72 bytes.
		"73-byte password": {`{"username":"alice","password":"` + strings.Repeat("p", 73) + `"}`, "invalid_input"},
		"trailing data":    {`{"username":"alice","password":"secret123"} {}`, "invalid_body"},
		"not json":         {`username=alice`, "invalid_body"},
		"empty body":       {``, "invalid_body"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := h.do("POST", "/api/auth/register", "", tc.body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != tc.code {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body.String(), tc.code)
			}
		})
	}
	// Boundaries that are accepted: a 32-character username and an 8-character password.
	rec := h.do("POST", "/api/auth/register", "", `{"username":"abcdefghijabcdefghijabcdefghijab","password":"secret12"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("32-char username, 8-char password: got %d %s, want 201", rec.Code, rec.Body.String())
	}
}

func TestSeededAdminCanLogInAndRelease(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if err := h.accounts.EnsureAdmin(context.Background(), "admin", "adminpass1"); err != nil {
		t.Fatal(err)
	}
	rec, body := h.login(t, "admin", "adminpass1")
	if rec.Code != http.StatusOK || !body.User.IsAdmin {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	if claims, err := h.tokens.Verify(body.Token); err != nil || !claims.IsAdmin {
		t.Fatalf("claims = %+v, %v; want is_admin", claims, err)
	}
	if rec := h.do("POST", releasePath, body.Token, `{"total_chapters":1101}`); rec.Code != http.StatusOK {
		t.Fatalf("release with seeded admin: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminSeedNeverOverwritesExistingUser(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	ctx := context.Background()
	if err := h.accounts.EnsureAdmin(ctx, "admin", "adminpass1"); err != nil {
		t.Fatal(err)
	}
	// Seeding again, also with a different case, keeps the first account.
	if err := h.accounts.EnsureAdmin(ctx, "admin", "otherpass2"); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if err := h.accounts.EnsureAdmin(ctx, "ADMIN", "otherpass3"); err != nil {
		t.Fatalf("seed with other case: %v", err)
	}
	if rec, _ := h.login(t, "admin", "adminpass1"); rec.Code != http.StatusOK {
		t.Fatalf("original password: %d, want 200", rec.Code)
	}
	for _, pw := range []string{"otherpass2", "otherpass3"} {
		if rec, _ := h.login(t, "admin", pw); rec.Code != http.StatusUnauthorized {
			t.Fatalf("later seed password %s: %d, want 401", pw, rec.Code)
		}
	}

	// Invalid seed settings are reported even when the admin exists, so main stops.
	if err := h.accounts.EnsureAdmin(ctx, "admin", "short"); !errors.Is(err, identitydomain.ErrInvalidInput) {
		t.Fatalf("seed with 5-char password: err = %v, want ErrInvalidInput", err)
	}

	// A regular account with the admin username is reported and left as is, not promoted.
	if rec := h.do("POST", "/api/auth/register", "", `{"username":"root","password":"userpass1"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register: %d", rec.Code)
	}
	if err := h.accounts.EnsureAdmin(ctx, "Root", "adminpass1"); !errors.Is(err, identityapp.ErrAdminNameHeldByUser) {
		t.Fatalf("seed over regular account: err = %v, want ErrAdminNameHeldByUser", err)
	}
	rec, body := h.login(t, "root", "userpass1")
	if rec.Code != http.StatusOK || body.User.IsAdmin {
		t.Fatalf("existing user after seed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAuthRejectsBodyOverOneMiB(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	// Valid JSON just over 1 MiB (1<<20 bytes).
	huge := `{"username":"alice","password":"` + strings.Repeat("p", 1<<20) + `"}`
	for _, path := range []string{"/api/auth/register", "/api/auth/login"} {
		rec := h.do("POST", path, "", huge)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_body" {
			t.Fatalf("%s: got %d %s, want 400 invalid_body", path, rec.Code, rec.Body.String())
		}
	}
}

func TestLoginRejectsInvalidBody(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	cases := map[string]struct{ body, code string }{
		"empty username": {`{"username":" ","password":"secret123"}`, "invalid_input"},
		"empty password": {`{"username":"alice","password":""}`, "invalid_input"},
		"trailing data":  {`{"username":"alice","password":"secret123"}x`, "invalid_body"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := h.do("POST", "/api/auth/login", "", tc.body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != tc.code {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body.String(), tc.code)
			}
		})
	}
}

// mangaList decodes {"manga":[...]} into the ids it lists.
func mangaList(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Manga []struct {
			ID string `json:"id"`
		} `json:"manga"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	ids := make([]string, 0, len(body.Manga))
	for _, m := range body.Manga {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestSearchReturnsMatches(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	rec := h.do("GET", "/api/manga?q=piece", h.token(t, false), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if ids := mangaList(t, rec); len(ids) != 1 || ids[0] != "one-piece" {
		t.Fatalf("ids = %v, want [one-piece]", ids)
	}
	if !strings.Contains(rec.Body.String(), `"author":"Eiichiro Oda"`) || !strings.Contains(rec.Body.String(), `"total_chapters":1100`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestSearchWithNoMatchesReturnsEmptyArray(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	rec := h.do("GET", "/api/manga?q=zzz-no-such-title", h.token(t, false), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"manga":[]}` {
		t.Fatalf("body = %s, want {\"manga\":[]}", got)
	}
}

func TestSearchLimit(t *testing.T) {
	cases := map[string]int{
		"/api/manga?q=one":          20,
		"/api/manga?q=one&limit=1":  1,
		"/api/manga?q=one&limit=50": 50,
	}
	for path, want := range cases {
		h := newHarness(t, harnessOpts{})
		rec := h.do("GET", path, h.token(t, false), "")
		if rec.Code != http.StatusOK || h.catalog.gotLimit != want {
			t.Fatalf("%s: got %d, catalog limit %d, want 200 with limit %d", path, rec.Code, h.catalog.gotLimit, want)
		}
	}
}

func TestSearchRejectsBadLimit(t *testing.T) {
	for _, limit := range []string{"0", "-1", "51", "abc", "1.5", ""} {
		h := newHarness(t, harnessOpts{})
		rec := h.do("GET", "/api/manga?q=one&limit="+limit, h.token(t, false), "")
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
			t.Fatalf("limit %q: got %d %s, want 400 invalid_input", limit, rec.Code, rec.Body.String())
		}
		if h.catalog.gotLimit != 0 {
			t.Fatalf("limit %q: catalog called", limit)
		}
	}
}

// onePieceDetails is the exact details body for the fake catalog's one-piece.
const onePieceDetails = `{"manga":{"id":"one-piece","title":"One Piece","author":"Eiichiro Oda","genres":["action","adventure"],"status":"ongoing","total_chapters":1100,"description":"Pirates."}}`

func TestDetailsReturnsRecord(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	rec := h.do("GET", "/api/manga/one-piece", h.token(t, false), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	want := onePieceDetails
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
	if got := rec.Header().Get("X-Cache"); got != "MISS" {
		t.Fatalf("X-Cache = %q, want MISS without a cache", got)
	}
}

func TestDetailsUnknownIDIsNotFound(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	rec := h.do("GET", "/api/manga/unknown-id", h.token(t, false), "")
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "manga_not_found" {
		t.Fatalf("got %d %s, want 404 manga_not_found", rec.Code, rec.Body.String())
	}
}

// redisCache connects to the Redis at REDIS_ADDR (default localhost:6379) and
// skips the test when none is reachable. Keys get a per-test prefix and are
// deleted afterwards so parallel runs do not interfere.
func redisCache(t *testing.T) *cataloginfra.RedisCache {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("Redis not reachable at %s (%v); set REDIS_ADDR or start redis-server to run this test", addr, err)
	}
	prefix := fmt.Sprintf("test:%s:%d:manga:", t.Name(), time.Now().UnixNano())
	cache := cataloginfra.NewRedisCache(addr, prefix, time.Minute)
	t.Cleanup(func() {
		_ = cache.Close()
		ctx := context.Background()
		iter := rdb.Scan(ctx, 0, prefix+"*", 100).Iterator()
		for iter.Next(ctx) {
			rdb.Del(ctx, iter.Val())
		}
		_ = rdb.Close()
	})
	return cache
}

func TestDetailsCachedInRedis(t *testing.T) {
	h := newHarness(t, harnessOpts{Cache: redisCache(t)})
	tok := h.token(t, false)

	first := h.do("GET", "/api/manga/one-piece", tok, "")
	second := h.do("GET", "/api/manga/one-piece", tok, "")

	if first.Code != http.StatusOK || first.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("first: %d X-Cache=%q, want 200 MISS", first.Code, first.Header().Get("X-Cache"))
	}
	if second.Code != http.StatusOK || second.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("second: %d X-Cache=%q, want 200 HIT", second.Code, second.Header().Get("X-Cache"))
	}
	if got := strings.TrimSpace(second.Body.String()); got != onePieceDetails {
		t.Fatalf("cached body = %s, want %s", got, onePieceDetails)
	}
	if got := h.catalog.gets(); got != 1 {
		t.Fatalf("catalog GetManga called %d times, want 1", got)
	}
}

func TestReleaseInvalidatesCachedDetails(t *testing.T) {
	h := newHarness(t, harnessOpts{Cache: redisCache(t)})
	tok := h.token(t, false)

	h.do("GET", "/api/manga/one-piece", tok, "") // MISS, now cached
	if rec := h.do("GET", "/api/manga/one-piece", tok, ""); rec.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("before release: X-Cache=%q, want HIT", rec.Header().Get("X-Cache"))
	}
	if rec := h.do("POST", releasePath, h.token(t, true), `{"total_chapters":1101}`); rec.Code != http.StatusOK {
		t.Fatalf("release: %d %s", rec.Code, rec.Body.String())
	}

	rec := h.do("GET", "/api/manga/one-piece", tok, "")
	if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("after release: %d X-Cache=%q, want 200 MISS", rec.Code, rec.Header().Get("X-Cache"))
	}
	if !strings.Contains(rec.Body.String(), `"total_chapters":1101`) {
		t.Fatalf("after release: body %s, want total_chapters 1101", rec.Body.String())
	}
}

func TestReleaseDuringDetailsReadDoesNotLeaveStaleCache(t *testing.T) {
	h := newHarness(t, harnessOpts{Cache: redisCache(t)})
	tok := h.token(t, false)
	// The details request reads 1100 from the catalog, then the release to
	// 1101 completes (and invalidates) before that request writes the cache.
	h.catalog.afterRead = func() {
		if rec := h.do("POST", releasePath, h.token(t, true), `{"total_chapters":1101}`); rec.Code != http.StatusOK {
			t.Errorf("release: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := h.do("GET", "/api/manga/one-piece", tok, ""); rec.Code != http.StatusOK {
		t.Fatalf("racing GET: %d %s", rec.Code, rec.Body.String())
	}

	rec := h.do("GET", "/api/manga/one-piece", tok, "")
	if rec.Header().Get("X-Cache") != "MISS" || !strings.Contains(rec.Body.String(), `"total_chapters":1101`) {
		t.Fatalf("after release: X-Cache=%q body %s, want MISS with total_chapters 1101", rec.Header().Get("X-Cache"), rec.Body.String())
	}
}

func TestDetailsServedFromCatalogWhenRedisDown(t *testing.T) {
	// Reserve a port, then close it: nothing listens there.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := l.Addr().String()
	l.Close()

	cache := cataloginfra.NewRedisCache(deadAddr, "manga:", time.Minute)
	t.Cleanup(func() { _ = cache.Close() })
	var logs bytes.Buffer
	h := newHarness(t, harnessOpts{Cache: cache, Logs: &logs})
	tok := h.token(t, false)

	for i := range 2 {
		start := time.Now()
		rec := h.do("GET", "/api/manga/one-piece", tok, "")
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("request %d took %v with Redis down, want under 1s", i, elapsed)
		}
		if rec.Code != http.StatusOK || rec.Header().Get("X-Cache") != "MISS" {
			t.Fatalf("request %d: %d X-Cache=%q, want 200 MISS", i, rec.Code, rec.Header().Get("X-Cache"))
		}
		if !strings.Contains(rec.Body.String(), `"total_chapters":1100`) {
			t.Fatalf("request %d: body %s", i, rec.Body.String())
		}
	}
	if got := h.catalog.gets(); got != 2 {
		t.Fatalf("catalog GetManga called %d times, want 2", got)
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("no warning logged; logs:\n%s", logs.String())
	}

	// A release still succeeds; only the invalidation fails.
	if rec := h.do("POST", releasePath, h.token(t, true), `{"total_chapters":1101}`); rec.Code != http.StatusOK {
		t.Fatalf("release with Redis down: %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestDiscoveryRoutesRequireToken(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	for _, path := range []string{"/api/manga?q=one", "/api/manga/one-piece"} {
		rec := h.do("GET", path, "", "")
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
			t.Fatalf("%s: got %d %s, want 401 unauthorized", path, rec.Code, rec.Body.String())
		}
	}
	if h.catalog.gets() != 0 || h.catalog.gotQuery != "" {
		t.Fatal("catalog called for unauthenticated request")
	}
}

func TestDiscoveryReportsUnavailableCatalog(t *testing.T) {
	h := newHarness(t, harnessOpts{CatalogErr: fmt.Errorf("rpc: %w", catalogdomain.ErrUnavailable)})
	for _, path := range []string{"/api/manga?q=one", "/api/manga/one-piece"} {
		rec := h.do("GET", path, h.token(t, false), "")
		if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "catalog_unavailable" {
			t.Fatalf("%s: got %d %s, want 503 catalog_unavailable", path, rec.Code, rec.Body.String())
		}
	}
}

func TestEveryRequestIsLoggedWithItsStatus(t *testing.T) {
	var logs bytes.Buffer
	h := newHarness(t, harnessOpts{Logs: &logs})
	tok := h.token(t, false)
	h.do("GET", "/api/library", "", "")
	h.do("POST", "/api/auth/login", "", `{"username":"alice","password":"secret-pass"}`)
	h.do("GET", "/api/manga?q=one", tok, "")
	out := logs.String()
	for _, want := range []string{
		"msg=request method=GET path=/api/library status=401",
		"msg=request method=POST path=/api/auth/login status=401",
		"msg=request method=GET path=/api/manga status=200",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in logs:\n%s", want, out)
		}
	}
	// Credentials and query text stay out of the log.
	for _, secret := range []string{tok, "secret-pass", "q=one"} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q:\n%s", secret, out)
		}
	}
}
