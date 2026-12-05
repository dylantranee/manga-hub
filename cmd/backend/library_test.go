package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
)

// entryJSON is a library entry as the API returns it.
type entryJSON struct {
	MangaID        string `json:"manga_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	CurrentChapter int    `json:"current_chapter"`
	TotalChapters  int    `json:"total_chapters"`
	Version        int    `json:"version"`
	UpdatedAt      string `json:"updated_at"`
}

// signUp registers username through the router, logs in and returns the
// token and user ID, so library rows reference a real users row.
func (h harness) signUp(t *testing.T, username string) (token, userID string) {
	t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":"secret123"}`, username)
	if rec := h.do("POST", "/api/auth/register", "", body); rec.Code != http.StatusCreated {
		t.Fatalf("register %s: %d %s", username, rec.Code, rec.Body.String())
	}
	rec, login := h.login(t, username, "secret123")
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body.String())
	}
	return login.Token, login.User.ID
}

func decodeEntry(t *testing.T, rec *httptest.ResponseRecorder) entryJSON {
	t.Helper()
	var body struct {
		Entry *entryJSON `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Entry == nil {
		t.Fatalf("body %q has no entry", rec.Body.String())
	}
	return *body.Entry
}

// listLibrary returns GET /api/library's entries, failing unless it is 200.
// updated_at must be RFC 3339 and is blanked so entries compare as literals.
func (h harness) listLibrary(t *testing.T, token string) []entryJSON {
	t.Helper()
	rec := h.do("GET", "/api/library", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Entries []entryJSON `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Entries == nil {
		t.Fatalf("list body %q has no entries array", rec.Body.String())
	}
	for i := range body.Entries {
		body.Entries[i] = withoutTime(t, body.Entries[i])
	}
	return body.Entries
}

func withoutTime(t *testing.T, e entryJSON) entryJSON {
	t.Helper()
	if _, err := time.Parse(time.RFC3339, e.UpdatedAt); err != nil {
		t.Fatalf("updated_at %q is not RFC 3339", e.UpdatedAt)
	}
	e.UpdatedAt = ""
	return e
}

func TestLibraryAddReturns201AndAppearsInList(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")

	if got := h.listLibrary(t, tok); len(got) != 0 {
		t.Fatalf("new library = %+v, want empty", got)
	}

	rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s, want 201", rec.Code, rec.Body.String())
	}
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 0, TotalChapters: 1100, Version: 1}
	if e := withoutTime(t, decodeEntry(t, rec)); e != want {
		t.Fatalf("entry = %+v, want %+v", e, want)
	}

	// Status defaults to plan-to-read.
	rec = h.do("POST", "/api/library", tok, `{"manga_id":"naruto"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add without status: %d %s", rec.Code, rec.Body.String())
	}
	wantNaruto := entryJSON{MangaID: "naruto", Title: "Naruto", Status: "plan-to-read", CurrentChapter: 0, TotalChapters: 700, Version: 1}
	if e := withoutTime(t, decodeEntry(t, rec)); e != wantNaruto {
		t.Fatalf("entry = %+v, want %+v", e, wantNaruto)
	}

	// Listed in the order added.
	got := h.listLibrary(t, tok)
	if len(got) != 2 || got[0] != want || got[1] != wantNaruto {
		t.Fatalf("list = %+v, want [%+v %+v]", got, want, wantNaruto)
	}
}

func TestLibraryListKeepsEntryWhoseMangaLeftTheCatalog(t *testing.T) {
	var logs bytes.Buffer
	h := newHarness(t, harnessOpts{Logs: &logs})
	tok, _ := h.signUp(t, "alice")
	for _, body := range []string{`{"manga_id":"one-piece"}`, `{"manga_id":"naruto"}`} {
		if rec := h.do("POST", "/api/library", tok, body); rec.Code != http.StatusCreated {
			t.Fatalf("add %s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	h.catalog.mu.Lock()
	delete(h.catalog.records, "naruto")
	h.catalog.mu.Unlock()

	want := []entryJSON{
		{MangaID: "one-piece", Title: "One Piece", Status: "plan-to-read", TotalChapters: 1100, Version: 1},
		{MangaID: "naruto", Title: "", Status: "plan-to-read", TotalChapters: 0, Version: 1},
	}
	if got := h.listLibrary(t, tok); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("list = %+v, want %+v", got, want)
	}
	if !strings.Contains(logs.String(), "naruto") {
		t.Fatalf("missing manga not logged; logs: %s", logs.String())
	}
}

func TestLibraryAddRejectsDuplicate(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece"}`); rec.Code != http.StatusCreated {
		t.Fatalf("first add: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "already_in_library" {
		t.Fatalf("second add: %d %s, want 409 already_in_library", rec.Code, rec.Body.String())
	}
	// The first entry is unchanged.
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "plan-to-read", TotalChapters: 1100, Version: 1}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("list = %+v, want [%+v]", got, want)
	}
}

func TestLibraryAddRejectsUnknownMangaAndBadInput(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"manga_id":"no-such-manga"}`, http.StatusNotFound, "manga_not_found"},
		{`{"manga_id":"one-piece","status":"dropped"}`, http.StatusBadRequest, "invalid_status"},
		{`{"manga_id":""}`, http.StatusBadRequest, "invalid_body"},
		{`{"manga_id":"one-piece"} {}`, http.StatusBadRequest, "invalid_body"},
		{`not json`, http.StatusBadRequest, "invalid_body"},
	} {
		rec := h.do("POST", "/api/library", tok, tc.body)
		if rec.Code != tc.status || errorCode(t, rec) != tc.code {
			t.Errorf("body %s: got %d %s, want %d %s", tc.body, rec.Code, rec.Body.String(), tc.status, tc.code)
		}
	}
	if got := h.listLibrary(t, tok); len(got) != 0 {
		t.Fatalf("list = %+v, want empty", got)
	}
}

// putProgress sends PUT /api/library/:mangaId/progress with an optional X-Session-ID.
func (h harness) putProgress(token, mangaID, sessionID, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PUT", "/api/library/"+mangaID+"/progress", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if sessionID != "" {
		req.Header.Set("X-Session-ID", sessionID)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func TestLibraryProgressSavesChapterBoundsAndBumpsVersion(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}

	for _, step := range []struct {
		body string
		want entryJSON
	}{
		{`{"current_chapter":0,"status":"reading"}`,
			entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 0, TotalChapters: 1100, Version: 2}},
		{`{"current_chapter":1100,"status":"completed"}`,
			entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "completed", CurrentChapter: 1100, TotalChapters: 1100, Version: 3}},
	} {
		rec := h.putProgress(tok, "one-piece", "", step.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("put %s: %d %s, want 200", step.body, rec.Code, rec.Body.String())
		}
		if got := withoutTime(t, decodeEntry(t, rec)); got != step.want {
			t.Fatalf("put %s: entry = %+v, want %+v", step.body, got, step.want)
		}
		if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != step.want {
			t.Fatalf("after put %s: list = %+v, want [%+v]", step.body, got, step.want)
		}
	}
}

func TestLibraryProgressWithoutStatusKeepsCurrentStatus(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, userID := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"completed"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.putProgress(tok, "one-piece", "", `{"current_chapter":40}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s, want 200", rec.Code, rec.Body.String())
	}
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "completed", CurrentChapter: 40, TotalChapters: 1100, Version: 2}
	if got := withoutTime(t, decodeEntry(t, rec)); got != want {
		t.Fatalf("entry = %+v, want %+v", got, want)
	}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("list = %+v, want [%+v]", got, want)
	}
	wantEv := librarydomain.ProgressUpdated{UserID: userID, MangaID: "one-piece", Chapter: 40, Status: "completed", Version: 2}
	if got := h.publisher.published(); len(got) != 1 || got[0] != wantEv {
		t.Fatalf("published %+v, want [%+v]", got, wantEv)
	}
}

func TestLibraryProgressSavesEachStatusAndRejectsDropped(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"naruto"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	for i, status := range []string{"plan-to-read", "reading", "completed"} {
		rec := h.putProgress(tok, "naruto", "", `{"current_chapter":10,"status":"`+status+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %s: %d %s", status, rec.Code, rec.Body.String())
		}
		want := entryJSON{MangaID: "naruto", Title: "Naruto", Status: status, CurrentChapter: 10, TotalChapters: 700, Version: []int{2, 3, 4}[i]}
		if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
			t.Fatalf("status %s: list = %+v, want [%+v]", status, got, want)
		}
	}

	rec := h.putProgress(tok, "naruto", "", `{"current_chapter":11,"status":"dropped"}`)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_status" {
		t.Fatalf("dropped: %d %s, want 400 invalid_status", rec.Code, rec.Body.String())
	}
	want := entryJSON{MangaID: "naruto", Title: "Naruto", Status: "completed", CurrentChapter: 10, TotalChapters: 700, Version: 4}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("after dropped: list = %+v, want [%+v]", got, want)
	}
	if n := len(h.publisher.published()); n != 3 {
		t.Fatalf("published %d events, want 3 (none for dropped)", n)
	}
}

func TestLibraryProgressPublishesCommittedChangeWithSessionID(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, userID := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	if n := len(h.publisher.published()); n != 0 {
		t.Fatalf("add published %d events, want 0", n)
	}

	if rec := h.putProgress(tok, "one-piece", "s_tui1", `{"current_chapter":25,"status":"reading"}`); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.putProgress(tok, "one-piece", "", `{"current_chapter":26,"status":"reading"}`); rec.Code != http.StatusOK {
		t.Fatalf("put without session: %d %s", rec.Code, rec.Body.String())
	}
	want := []librarydomain.ProgressUpdated{
		{UserID: userID, MangaID: "one-piece", Chapter: 25, Status: "reading", Version: 2, OriginSessionID: "s_tui1"},
		{UserID: userID, MangaID: "one-piece", Chapter: 26, Status: "reading", Version: 3, OriginSessionID: ""},
	}
	got := h.publisher.published()
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("published = %+v, want %+v", got, want)
	}
}

func TestLibraryProgressRejectsChapterOutOfRange(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"current_chapter":-1,"status":"reading"}`, `{"current_chapter":1101,"status":"reading"}`} {
		rec := h.putProgress(tok, "one-piece", "s_tui1", body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_chapter" {
			t.Fatalf("put %s: %d %s, want 400 invalid_chapter", body, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "between 0 and 1100") {
			t.Fatalf("put %s: message %s does not give the range", body, rec.Body.String())
		}
	}
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 0, TotalChapters: 1100, Version: 1}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("list = %+v, want unchanged [%+v]", got, want)
	}
	if got := h.publisher.published(); len(got) != 0 {
		t.Fatalf("published %+v, want nothing", got)
	}
}

func TestLibraryProgressRejectsBadBody(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"status":"reading"}`, `{"current_chapter":"5"}`, `{"current_chapter":5} {}`} {
		rec := h.putProgress(tok, "one-piece", "", body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_body" {
			t.Errorf("put %s: %d %s, want 400 invalid_body", body, rec.Code, rec.Body.String())
		}
	}
	if got := h.publisher.published(); len(got) != 0 {
		t.Fatalf("published %+v, want nothing", got)
	}
}

func TestLibraryProgressForMangaNotInLibraryIsEntryNotFound(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	for _, id := range []string{"one-piece", "no-such-manga"} {
		rec := h.putProgress(tok, id, "", `{"current_chapter":1,"status":"reading"}`)
		if rec.Code != http.StatusNotFound || errorCode(t, rec) != "entry_not_found" {
			t.Fatalf("put %s: %d %s, want 404 entry_not_found", id, rec.Code, rec.Body.String())
		}
	}
	if got := h.publisher.published(); len(got) != 0 {
		t.Fatalf("published %+v, want nothing", got)
	}
}

func TestLibraryIsPerUserAndIgnoresBodyUserID(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	aliceTok, aliceID := h.signUp(t, "alice")
	bobTok, bobID := h.signUp(t, "bob")
	if rec := h.do("POST", "/api/library", aliceTok, `{"manga_id":"one-piece","status":"reading"}`); rec.Code != http.StatusCreated {
		t.Fatalf("alice add: %d %s", rec.Code, rec.Body.String())
	}

	if got := h.listLibrary(t, bobTok); len(got) != 0 {
		t.Fatalf("bob sees %+v, want empty", got)
	}

	// Bob cannot update Alice's entry, even naming her in the body.
	rec := h.putProgress(bobTok, "one-piece", "", fmt.Sprintf(`{"user_id":%q,"current_chapter":50,"status":"reading"}`, aliceID))
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "entry_not_found" {
		t.Fatalf("bob put on alice's manga: %d %s, want 404 entry_not_found", rec.Code, rec.Body.String())
	}

	// A user_id in Bob's add body is ignored: the entry is Bob's.
	rec = h.do("POST", "/api/library", bobTok, fmt.Sprintf(`{"user_id":%q,"manga_id":"naruto"}`, aliceID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("bob add: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.putProgress(bobTok, "naruto", "", fmt.Sprintf(`{"user_id":%q,"current_chapter":3,"status":"reading"}`, aliceID))
	if rec.Code != http.StatusOK {
		t.Fatalf("bob put: %d %s", rec.Code, rec.Body.String())
	}

	wantAlice := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 0, TotalChapters: 1100, Version: 1}
	if got := h.listLibrary(t, aliceTok); len(got) != 1 || got[0] != wantAlice {
		t.Fatalf("alice sees %+v, want [%+v]", got, wantAlice)
	}
	wantBob := entryJSON{MangaID: "naruto", Title: "Naruto", Status: "reading", CurrentChapter: 3, TotalChapters: 700, Version: 2}
	if got := h.listLibrary(t, bobTok); len(got) != 1 || got[0] != wantBob {
		t.Fatalf("bob sees %+v, want [%+v]", got, wantBob)
	}
	wantEv := librarydomain.ProgressUpdated{UserID: bobID, MangaID: "naruto", Chapter: 3, Status: "reading", Version: 2}
	if got := h.publisher.published(); len(got) != 1 || got[0] != wantEv {
		t.Fatalf("published %+v, want [%+v]", got, wantEv)
	}
}

func TestLibraryReturns503WhenCatalogUnavailable(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	h.catalog.mu.Lock()
	h.catalog.err = catalogdomain.ErrUnavailable
	h.catalog.mu.Unlock()

	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/library", ""},
		{"POST", "/api/library", `{"manga_id":"naruto"}`},
		{"PUT", "/api/library/one-piece/progress", `{"current_chapter":1,"status":"reading"}`},
	} {
		rec := h.do(r.method, r.path, tok, r.body)
		if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "catalog_unavailable" {
			t.Errorf("%s %s: %d %s, want 503 catalog_unavailable", r.method, r.path, rec.Code, rec.Body.String())
		}
	}
	if got := h.publisher.published(); len(got) != 0 {
		t.Fatalf("published %+v, want nothing", got)
	}

	// Nothing was saved while the catalog was down.
	h.catalog.mu.Lock()
	h.catalog.err = nil
	h.catalog.mu.Unlock()
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "plan-to-read", TotalChapters: 1100, Version: 1}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("list = %+v, want [%+v]", got, want)
	}
}

type failingPublisher struct{}

func (failingPublisher) PublishProgress(context.Context, librarydomain.ProgressUpdated) error {
	return errors.New("tcp down")
}

func TestLibraryProgressSucceedsWhenPublishFails(t *testing.T) {
	var logs bytes.Buffer
	h := newHarness(t, harnessOpts{Publisher: failingPublisher{}, Logs: &logs})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.putProgress(tok, "one-piece", "", `{"current_chapter":7,"status":"reading"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s, want 200", rec.Code, rec.Body.String())
	}
	want := entryJSON{MangaID: "one-piece", Title: "One Piece", Status: "reading", CurrentChapter: 7, TotalChapters: 1100, Version: 2}
	if got := h.listLibrary(t, tok); len(got) != 1 || got[0] != want {
		t.Fatalf("list = %+v, want [%+v]", got, want)
	}
	if !strings.Contains(logs.String(), "tcp down") {
		t.Fatalf("publish error not logged; logs: %s", logs.String())
	}
}

func TestLibraryRequiresToken(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/library", ""},
		{"POST", "/api/library", `{"manga_id":"one-piece"}`},
		{"PUT", "/api/library/one-piece/progress", `{"current_chapter":1}`},
	} {
		rec := h.do(r.method, r.path, "", r.body)
		if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
			t.Errorf("%s %s: got %d %s, want 401", r.method, r.path, rec.Code, rec.Body.String())
		}
	}
}
