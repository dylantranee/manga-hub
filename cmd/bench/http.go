package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// httpClient speaks the backend HTTP API directly, so the timing covers one
// request and its body and nothing else.
type httpClient struct {
	base string
	c    *http.Client
}

func newHTTP(base string, conns int) *httpClient {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = conns + 2 // keep-alive for every reader
	return &httpClient{base: base, c: &http.Client{Transport: tr, Timeout: 10 * time.Second}}
}

type user struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Token    string `json:"-"`
}

type manga struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	TotalChapters int    `json:"total_chapters"`
}

// do sends one JSON request and decodes a 2xx body into out. A non-2xx
// status is an error carrying the body.
func (h *httpClient) do(ctx context.Context, method, path, token string, body, out any, hdr http.Header) (http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, vs := range hdr {
		req.Header[k] = vs
	}
	resp, err := h.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return resp.Header, fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return resp.Header, fmt.Errorf("%s %s: decode: %w", method, path, err)
		}
	}
	return resp.Header, nil
}

func (h *httpClient) login(ctx context.Context, username, password string) (user, error) {
	var out struct {
		Token string `json:"token"`
		User  user   `json:"user"`
	}
	in := map[string]string{"username": username, "password": password}
	if _, err := h.do(ctx, http.MethodPost, "/api/auth/login", "", in, &out, nil); err != nil {
		return user{}, err
	}
	out.User.Token = out.Token
	return out.User, nil
}

// newUser registers username with a fixed password and logs it in.
func (h *httpClient) newUser(ctx context.Context, username string) (user, error) {
	const password = "bench-password"
	in := map[string]string{"username": username, "password": password}
	if _, err := h.do(ctx, http.MethodPost, "/api/auth/register", "", in, nil, nil); err != nil {
		return user{}, fmt.Errorf("register %s: %w", username, err)
	}
	return h.login(ctx, username, password)
}

// catalog returns the first page of the catalog (up to 50 titles, the
// contract's limit), the title pool of the read workload.
func (h *httpClient) catalog(ctx context.Context, u user) ([]manga, error) {
	var out struct {
		Manga []manga `json:"manga"`
	}
	_, err := h.do(ctx, http.MethodGet, "/api/manga?limit=50", u.Token, nil, &out, nil)
	return out.Manga, err
}

func (h *httpClient) details(ctx context.Context, u user, id string) (cache string, err error) {
	hdr, err := h.do(ctx, http.MethodGet, "/api/manga/"+url.PathEscape(id), u.Token, nil, nil, nil)
	if err != nil {
		return "", err
	}
	return hdr.Get("X-Cache"), nil
}

// releaser raises chapter counts as the admin. A release must exceed the
// current count, so it tracks each title's count and serializes releases.
type releaser struct {
	h      *httpClient
	admin  user
	mu     sync.Mutex
	totals map[string]int
}

func newReleaser(h *httpClient, admin user, titles []manga) *releaser {
	r := &releaser{h: h, admin: admin, totals: make(map[string]int, len(titles))}
	for _, m := range titles {
		r.totals[m.ID] = m.TotalChapters
	}
	return r
}

// release adds one chapter to id and returns the new count.
func (r *releaser) release(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := r.totals[id] + 1
	in := map[string]int{"total_chapters": next}
	if _, err := r.h.do(ctx, http.MethodPost, "/api/admin/manga/"+url.PathEscape(id)+"/release",
		r.admin.Token, in, nil, nil); err != nil {
		return 0, err
	}
	r.totals[id] = next
	return next, nil
}
