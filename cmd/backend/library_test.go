package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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

	got := h.listLibrary(t, tok)
	byID := map[string]entryJSON{}
	for _, e := range got {
		byID[e.MangaID] = e
	}
	if len(got) != 2 || byID["one-piece"] != want || byID["naruto"] != wantNaruto {
		t.Fatalf("list = %+v, want one-piece and naruto", got)
	}
}
