// Package api is the TUI's HTTP client for the backend (docs/CONTRACTS.md,
// HTTP). Every call has a per-request timeout so a dead backend never hangs
// the UI; screens run calls off the UI goroutine and apply results through
// tui.Dispatcher.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Credentials supplies the logged-in user's token and TCP session ID. Either
// may be empty; empty values are not sent.
type Credentials interface {
	Token() string
	SessionID() string
}

// Client calls the backend HTTP API. It is safe for concurrent use.
type Client struct {
	base  string
	creds Credentials
	http  *http.Client
}

// New returns a client for baseURL (for example http://localhost:8080). Each
// request, including reading its body, is bounded by timeout.
func New(baseURL string, creds Credentials, timeout time.Duration) *Client {
	return &Client{
		base:  strings.TrimRight(baseURL, "/"),
		creds: creds,
		http:  &http.Client{Timeout: timeout},
	}
}

// User is the contract user object.
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"is_admin"`
}

// Session is a successful login.
type Session struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// ErrUnavailable wraps every failure to get a response: the backend is
// down, unreachable, or did not answer within the client timeout.
var ErrUnavailable = errors.New("backend unavailable")

// Error is a non-2xx response. Code and Message come from the contract error
// envelope; Code is empty when the body was not an envelope.
type Error struct {
	Status  int
	Code    string
	Message string
}

// Error returns the server's message, suitable for showing to the user.
func (e *Error) Error() string { return e.Message }

// maxResponse caps how much of a response body is read.
const maxResponse = 8 << 20

func decodeError(resp *http.Response) error {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(b, &env) == nil && env.Error.Code != "" {
		return &Error{Status: resp.StatusCode, Code: env.Error.Code, Message: env.Error.Message}
	}
	return &Error{Status: resp.StatusCode, Message: fmt.Sprintf("server returned %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))}
}

// Register creates an account.
func (c *Client) Register(ctx context.Context, username, password string) (User, error) {
	var out struct {
		User User `json:"user"`
	}
	_, err := c.do(ctx, http.MethodPost, "/api/auth/register", credentials{username, password}, &out, nil)
	return out.User, err
}

// Login exchanges a username and password for a JWT.
func (c *Client) Login(ctx context.Context, username, password string) (Session, error) {
	var out Session
	_, err := c.do(ctx, http.MethodPost, "/api/auth/login", credentials{username, password}, &out, nil)
	return out, err
}

// Manga is the contract manga object.
type Manga struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Author        string   `json:"author"`
	Genres        []string `json:"genres"`
	Status        string   `json:"status"`
	TotalChapters int      `json:"total_chapters"`
	Description   string   `json:"description"`
}

// Search returns catalog manga matching query (title or author), up to the
// backend's default limit.
func (c *Client) Search(ctx context.Context, query string) ([]Manga, error) {
	return c.search(ctx, url.Values{"q": {query}})
}

// SearchLimit is Search with an explicit result limit (1..50 per CONTRACTS.md).
func (c *Client) SearchLimit(ctx context.Context, query string, limit int) ([]Manga, error) {
	return c.search(ctx, url.Values{"q": {query}, "limit": {strconv.Itoa(limit)}})
}

func (c *Client) search(ctx context.Context, params url.Values) ([]Manga, error) {
	var out struct {
		Manga []Manga `json:"manga"`
	}
	_, err := c.do(ctx, http.MethodGet, "/api/manga?"+params.Encode(), nil, &out, nil)
	return out.Manga, err
}

// Details returns one manga and the backend's X-Cache header (HIT or MISS,
// empty if absent).
func (c *Client) Details(ctx context.Context, id string) (Manga, string, error) {
	var out struct {
		Manga Manga `json:"manga"`
	}
	h, err := c.do(ctx, http.MethodGet, "/api/manga/"+url.PathEscape(id), nil, &out, nil)
	if err != nil {
		return Manga{}, "", err
	}
	return out.Manga, h.Get("X-Cache"), nil
}

// Entry is the contract library entry.
type Entry struct {
	MangaID        string `json:"manga_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	CurrentChapter int    `json:"current_chapter"`
	TotalChapters  int    `json:"total_chapters"`
	Version        int    `json:"version"`
	UpdatedAt      string `json:"updated_at"`
}

// Library lists the logged-in user's entries.
func (c *Client) Library(ctx context.Context) ([]Entry, error) {
	var out struct {
		Entries []Entry `json:"entries"`
	}
	_, err := c.do(ctx, http.MethodGet, "/api/library", nil, &out, nil)
	return out.Entries, err
}

type addBody struct {
	MangaID string `json:"manga_id"`
	Status  string `json:"status,omitempty"`
}

// AddToLibrary adds mangaID with status; an empty status lets the backend
// default to plan-to-read.
func (c *Client) AddToLibrary(ctx context.Context, mangaID, status string) (Entry, error) {
	var out struct {
		Entry Entry `json:"entry"`
	}
	_, err := c.do(ctx, http.MethodPost, "/api/library", addBody{mangaID, status}, &out, nil)
	return out.Entry, err
}

type progressBody struct {
	CurrentChapter int    `json:"current_chapter"`
	Status         string `json:"status"`
}

// UpdateProgress saves the chapter and status for mangaID. It sends the TCP
// session ID as X-Session-ID, when there is one, so the backend does not
// echo the change back to this session.
func (c *Client) UpdateProgress(ctx context.Context, mangaID string, chapter int, status string) (Entry, error) {
	var h http.Header
	if sid := c.creds.SessionID(); sid != "" {
		h = http.Header{}
		h.Set("X-Session-ID", sid)
	}
	var out struct {
		Entry Entry `json:"entry"`
	}
	_, err := c.do(ctx, http.MethodPut, "/api/library/"+url.PathEscape(mangaID)+"/progress",
		progressBody{chapter, status}, &out, h)
	return out.Entry, err
}

type releaseBody struct {
	TotalChapters int `json:"total_chapters"`
}

// Release sets mangaID's total chapter count to total (admin only) and
// returns the updated manga. A non-admin token gets a 403 *Error.
func (c *Client) Release(ctx context.Context, mangaID string, total int) (Manga, error) {
	var out struct {
		Manga Manga `json:"manga"`
	}
	_, err := c.do(ctx, http.MethodPost, "/api/admin/manga/"+url.PathEscape(mangaID)+"/release",
		releaseBody{total}, &out, nil)
	return out.Manga, err
}

// do sends one request. body, when non-nil, is sent as JSON; a 2xx response
// is decoded into out. extra headers are added to the request.
func (c *Client) do(ctx context.Context, method, path string, body, out any, extra http.Header) (http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := c.creds.Token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, vs := range extra {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.Header, decodeError(resp)
	}
	// Read the whole body first: a timeout or dropped connection while
	// reading is the backend being unavailable, not a malformed reply.
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %w", ErrUnavailable, err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return resp.Header, nil
}
