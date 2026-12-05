package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	synctransport "github.com/dylantranee/manga-hub/internal/sync/transport"
)

// startTCP runs the real progress-sync server on 127.0.0.1:0, verifying
// tokens signed with the harness's secret.
func startTCP(t *testing.T) *synctransport.TCPServer {
	t.Helper()
	srv := synctransport.NewTCPServer("127.0.0.1:0", identityinfra.NewTokenService([]byte("test-secret"), time.Hour),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("tcp run: %v", err)
		}
	})
	return srv
}

type tcpSession struct {
	conn net.Conn
	sc   *bufio.Scanner
	id   string
}

// openSession connects, authenticates with token and returns the session ID
// from auth_ok.
func openSession(t *testing.T, srv *synctransport.TCPServer, token string) *tcpSession {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Write([]byte(`{"type":"auth","token":"` + token + `"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	s := &tcpSession{conn: conn, sc: bufio.NewScanner(conn)}
	line, err := s.read(2 * time.Second)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	var ok struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(line), &ok); err != nil || ok.Type != "auth_ok" || ok.SessionID == "" {
		t.Fatalf("auth reply %q, want auth_ok", line)
	}
	s.id = ok.SessionID
	return s
}

func (s *tcpSession) read(wait time.Duration) (string, error) {
	_ = s.conn.SetReadDeadline(time.Now().Add(wait))
	if !s.sc.Scan() {
		if err := s.sc.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	return s.sc.Text(), nil
}

func TestLibraryProgressReachesOtherSessionOverTCPButNotOrigin(t *testing.T) {
	tcp := startTCP(t)
	h := newHarness(t, harnessOpts{Publisher: tcp})
	tok, _ := h.signUp(t, "alice")
	if rec := h.do("POST", "/api/library", tok, `{"manga_id":"one-piece","status":"reading"}`); rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	origin := openSession(t, tcp, tok)
	other := openSession(t, tcp, tok)

	if rec := h.putProgress(tok, "one-piece", origin.id, `{"current_chapter":25,"status":"reading"}`); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}

	line, err := other.read(2 * time.Second)
	if err != nil {
		t.Fatalf("other session: %v", err)
	}
	if want := `{"type":"progress_updated","manga_id":"one-piece","chapter":25,"status":"reading","version":2}`; line != want {
		t.Fatalf("other session got %s, want %s", line, want)
	}
	// The event was queued to every recipient before PUT returned, so a
	// short wait is enough to show the origin session gets nothing.
	if line, err := origin.read(200 * time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("origin session got %q (err %v), want nothing", line, err)
	}
}
