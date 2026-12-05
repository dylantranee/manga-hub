package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeBackend accepts the admin login and records the release it receives.
type fakeBackend struct {
	releaseAuth, releasePath, releaseBody string
}

func (f *fakeBackend) start(t *testing.T) map[string]string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var c struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&c)
		if c.Username != "admin" || c.Password != "s3cret" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_credentials","message":"invalid username or password"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"admin-jwt","user":{"id":"u_1","username":"admin","is_admin":true}}`))
	})
	mux.HandleFunc("POST /api/admin/manga/{id}/release", func(w http.ResponseWriter, r *http.Request) {
		b := new(bytes.Buffer)
		_, _ = b.ReadFrom(r.Body)
		f.releaseAuth, f.releasePath, f.releaseBody = r.Header.Get("Authorization"), r.URL.Path, b.String()
		_, _ = w.Write([]byte(`{"manga":{"id":"berserk","title":"Berserk","total_chapters":387}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	return map[string]string{
		"BACKEND_HOST": host, "HTTP_ADDR": ":" + port,
		"ADMIN_USERNAME": "admin", "ADMIN_PASSWORD": "s3cret",
	}
}

func getenv(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

func TestReleaseLogsInAsConfiguredAdminAndReleases(t *testing.T) {
	f := &fakeBackend{}
	env := f.start(t)
	var out bytes.Buffer

	if err := run(context.Background(), []string{"berserk", "387"}, getenv(env), &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	if f.releasePath != "/api/admin/manga/berserk/release" || f.releaseAuth != "Bearer admin-jwt" {
		t.Errorf("release %s auth %q", f.releasePath, f.releaseAuth)
	}
	if f.releaseBody != `{"total_chapters":387}` {
		t.Errorf("body = %s", f.releaseBody)
	}
	if got := out.String(); got != "Released Berserk (berserk): 387 chapters\n" {
		t.Errorf("output = %q", got)
	}
}

func TestReleaseRejectsBadArgumentsWithoutCallingBackend(t *testing.T) {
	f := &fakeBackend{}
	env := f.start(t)
	for _, args := range [][]string{nil, {"berserk"}, {"berserk", "abc"}, {"berserk", "387", "x"}} {
		err := run(context.Background(), args, getenv(env), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("args %q: err = %v, want usage error", args, err)
		}
	}
	if f.releasePath != "" {
		t.Errorf("backend was called: %s", f.releasePath)
	}
}

func TestReleaseWithoutAdminPasswordFailsClearly(t *testing.T) {
	f := &fakeBackend{}
	env := f.start(t)
	delete(env, "ADMIN_PASSWORD")

	err := run(context.Background(), []string{"berserk", "387"}, getenv(env), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD") {
		t.Fatalf("err = %v, want ADMIN_PASSWORD error", err)
	}
	if f.releasePath != "" {
		t.Errorf("backend was called: %s", f.releasePath)
	}
}

func TestReleaseReportsWrongAdminPassword(t *testing.T) {
	f := &fakeBackend{}
	env := f.start(t)
	env["ADMIN_PASSWORD"] = "wrong"

	err := run(context.Background(), []string{"berserk", "387"}, getenv(env), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "invalid username or password") {
		t.Fatalf("err = %v, want login error", err)
	}
	if f.releasePath != "" {
		t.Errorf("release sent after failed login: %s", f.releasePath)
	}
}
