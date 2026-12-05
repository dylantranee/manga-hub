package syncclient_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"testing"
	"time"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	synctransport "github.com/dylantranee/manga-hub/internal/sync/transport"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

var tokens = identityinfra.NewTokenService([]byte("test-secret"), time.Hour)

func token(t *testing.T, userID string) string {
	t.Helper()
	tok, err := tokens.Issue(identitydomain.Claims{UserID: userID, Username: userID})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return tok
}

// startServer runs the real progress-sync server on addr until stop is
// called or the test ends.
func startServer(t *testing.T, addr string) (srv *synctransport.TCPServer, stop func()) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv = synctransport.NewTCPServer(addr, tokens, log)
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Run(ctx); close(done) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return srv, stop
}

// runClient starts c and stops it when the test ends.
func runClient(t *testing.T, c *syncclient.Client) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() { done <- c.Run(ctx); close(finished) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("client did not stop")
		}
	})
	return done
}

// states collects state changes reported by the client.
func states(c *syncclient.Client) <-chan syncclient.State {
	ch := make(chan syncclient.State, 64)
	c.OnState = func(s syncclient.State) { ch <- s }
	return ch
}

// waitState returns the first reported state with the given status.
func waitState(t *testing.T, ch <-chan syncclient.State, want syncclient.Status) syncclient.State {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case s := <-ch:
			if s.Status == want {
				return s
			}
		case <-deadline:
			t.Fatalf("timed out waiting for status %v", want)
		}
	}
}

// events collects events delivered by the client.
func events(c *syncclient.Client) <-chan syncclient.Event {
	ch := make(chan syncclient.Event, 64)
	c.OnEvent = func(e syncclient.Event) { ch <- e }
	return ch
}

func waitEvent(t *testing.T, ch <-chan syncclient.Event) syncclient.Event {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for progress event")
	}
	return syncclient.Event{}
}

func publish(t *testing.T, srv *synctransport.TCPServer, userID string, chapter, version int) {
	t.Helper()
	err := srv.PublishProgress(context.Background(), librarydomain.ProgressUpdated{
		UserID: userID, MangaID: "one-piece", Chapter: chapter,
		Status: librarydomain.StatusReading, Version: version,
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
}

var sessionIDPattern = regexp.MustCompile(`^s_[0-9a-f]{32}$`)

func TestAuthRecordsSessionIDFromAuthOK(t *testing.T) {
	srv, _ := startServer(t, "127.0.0.1:0")
	c := syncclient.New(srv.Addr().String(), token(t, "u_alice"))
	ch := states(c)
	runClient(t, c)

	s := waitState(t, ch, syncclient.Connected)

	if !sessionIDPattern.MatchString(s.SessionID) {
		t.Fatalf("session ID %q does not look like the server's s_<hex>", s.SessionID)
	}
	if got := c.State(); got.Status != syncclient.Connected || got.SessionID != s.SessionID {
		t.Fatalf("State() = %+v, want Connected with %s", got, s.SessionID)
	}
}

func TestProgressUpdatedIsDeliveredToCallback(t *testing.T) {
	srv, _ := startServer(t, "127.0.0.1:0")
	c := syncclient.New(srv.Addr().String(), token(t, "u_alice"))
	ch := states(c)
	evs := events(c)
	runClient(t, c)
	waitState(t, ch, syncclient.Connected)

	publish(t, srv, "u_alice", 25, 2)

	got := waitEvent(t, evs)
	want := syncclient.Event{MangaID: "one-piece", Chapter: 25, Status: "reading", Version: 2}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestReconnectsAfterServerDropsConnection(t *testing.T) {
	srv, stop := startServer(t, "127.0.0.1:0")
	addr := srv.Addr().String()
	c := syncclient.New(addr, token(t, "u_alice"))
	c.MinBackoff, c.MaxBackoff = 50*time.Millisecond, 200*time.Millisecond
	ch := states(c)
	evs := events(c)
	runClient(t, c)
	first := waitState(t, ch, syncclient.Connected)

	stop() // closes every connection
	waitState(t, ch, syncclient.Disconnected)
	srv2, _ := startServer(t, addr)

	second := waitState(t, ch, syncclient.Connected)
	if second.SessionID == "" || second.SessionID == first.SessionID {
		t.Fatalf("session after reconnect = %q, first was %q; want a new one", second.SessionID, first.SessionID)
	}
	if got := c.SessionID(); got != second.SessionID {
		t.Fatalf("SessionID() = %q, want %q", got, second.SessionID)
	}
	publish(t, srv2, "u_alice", 30, 3)
	if got := waitEvent(t, evs); got.Chapter != 30 || got.Version != 3 {
		t.Fatalf("event after reconnect = %+v, want chapter 30 version 3", got)
	}
}

func TestRejectedTokenStopsWithAuthFailed(t *testing.T) {
	srv, _ := startServer(t, "127.0.0.1:0")
	c := syncclient.New(srv.Addr().String(), "not-a-jwt")
	ch := states(c)
	done := runClient(t, c)

	waitState(t, ch, syncclient.AuthFailed)
	select {
	case err := <-done:
		if !errors.Is(err, syncclient.ErrAuthRejected) {
			t.Fatalf("Run = %v, want ErrAuthRejected", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept going after auth_error")
	}
}
