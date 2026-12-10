package transport_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	"github.com/dylantranee/manga-hub/internal/sync/transport"
)

var testSecret = []byte("test-secret")

func newTokens() *identityinfra.TokenService {
	return identityinfra.NewTokenService(testSecret, time.Hour)
}

// startServer runs a server on 127.0.0.1:0 and stops it when the test ends.
func startServer(t *testing.T, opts ...func(*transport.TCPServer)) *transport.TCPServer {
	t.Helper()
	return startServerWithLog(t, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
}

// startServerWithLog is startServer with the server's logger supplied.
func startServerWithLog(t *testing.T, log *slog.Logger, opts ...func(*transport.TCPServer)) *transport.TCPServer {
	t.Helper()
	srv := transport.NewTCPServer("127.0.0.1:0", newTokens(), log)
	for _, o := range opts {
		o(srv)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return srv
}

type client struct {
	t    *testing.T
	conn net.Conn
	sc   *bufio.Scanner
}

func dial(t *testing.T, srv *transport.TCPServer) *client {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return &client{t: t, conn: conn, sc: bufio.NewScanner(conn)}
}

func (c *client) send(line string) {
	c.t.Helper()
	if _, err := c.conn.Write([]byte(line + "\n")); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

// readLine returns the next line, failing the test after 2 seconds.
func (c *client) readLine() string {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !c.sc.Scan() {
		c.t.Fatalf("read line: %v", c.sc.Err())
	}
	return c.sc.Text()
}

func (c *client) readJSON() map[string]any {
	c.t.Helper()
	line := c.readLine()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		c.t.Fatalf("decode %q: %v", line, err)
	}
	return m
}

// expectClosed asserts the server closes the connection within wait.
func (c *client) expectClosed(wait time.Duration) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(wait))
	if c.sc.Scan() {
		c.t.Fatalf("expected close, got line %q", c.sc.Text())
	}
	if ne, ok := c.sc.Err().(net.Error); ok && ne.Timeout() {
		c.t.Fatal("connection still open")
	}
}

// expectNothing asserts no line arrives within wait.
func (c *client) expectNothing(wait time.Duration) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(wait))
	if c.sc.Scan() {
		c.t.Fatalf("expected nothing, got %q", c.sc.Text())
	}
	ne, ok := c.sc.Err().(net.Error)
	if !ok || !ne.Timeout() {
		c.t.Fatalf("expected read timeout, got %v", c.sc.Err())
	}
}

func token(t *testing.T, userID string) string {
	t.Helper()
	tok, err := newTokens().Issue(identitydomain.Claims{UserID: userID, Username: "name-" + userID})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return tok
}

// login connects, authenticates as userID and returns the client and its session_id.
func login(t *testing.T, srv *transport.TCPServer, userID string) (*client, string) {
	t.Helper()
	c := dial(t, srv)
	c.send(`{"type":"auth","token":"` + token(t, userID) + `"}`)
	m := c.readJSON()
	if m["type"] != "auth_ok" {
		t.Fatalf("auth reply = %v, want auth_ok", m)
	}
	return c, m["session_id"].(string)
}

var sessionIDPattern = regexp.MustCompile(`^s_[A-Za-z0-9]+$`)

func TestTCPAuthValidTokenRepliesAuthOK(t *testing.T) {
	srv := startServer(t)
	c := dial(t, srv)

	c.send(`{"type":"auth","token":"` + token(t, "u_1") + `"}`)
	m := c.readJSON()

	if m["type"] != "auth_ok" || m["user_id"] != "u_1" {
		t.Fatalf("reply = %v, want type auth_ok, user_id u_1", m)
	}
	sid, _ := m["session_id"].(string)
	if !sessionIDPattern.MatchString(sid) {
		t.Fatalf("session_id = %q, want s_<alnum>", sid)
	}
	if len(m) != 3 {
		t.Fatalf("reply has fields %v, want exactly type, user_id, session_id", m)
	}

	_, other := login(t, srv, "u_1")
	if other == sid {
		t.Fatalf("two sessions share session_id %q", sid)
	}
}

// F03-10
func TestTCPAuthBadTokenGetsAuthErrorThenClosed(t *testing.T) {
	srv := startServer(t)
	c := dial(t, srv)

	c.send(`{"type":"auth","token":"not-a-jwt"}`)

	if got := c.readLine(); got != `{"type":"auth_error","message":"invalid token"}` {
		t.Fatalf("reply = %s", got)
	}
	c.expectClosed(2 * time.Second)
}

// F03-10
func TestTCPAuthTokenSignedWithOtherSecretGetsAuthError(t *testing.T) {
	srv := startServer(t)
	c := dial(t, srv)
	forged, err := identityinfra.NewTokenService([]byte("other-secret"), time.Hour).
		Issue(identitydomain.Claims{UserID: "u_1"})
	if err != nil {
		t.Fatal(err)
	}

	c.send(`{"type":"auth","token":"` + forged + `"}`)

	if got := c.readLine(); got != `{"type":"auth_error","message":"invalid token"}` {
		t.Fatalf("reply = %s", got)
	}
	c.expectClosed(2 * time.Second)
}

// F03-10
func TestTCPSilentClientClosedAfterAuthTimeout(t *testing.T) {
	srv := startServer(t, func(s *transport.TCPServer) { s.AuthTimeout = 200 * time.Millisecond })
	c := dial(t, srv)

	start := time.Now()
	c.expectClosed(2 * time.Second)
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
		t.Fatalf("closed after %v, before the auth timeout", elapsed)
	}
}

func publish(t *testing.T, srv *transport.TCPServer, ev librarydomain.ProgressUpdated) {
	t.Helper()
	if err := srv.PublishProgress(context.Background(), ev); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

const onePiece25 = `{"type":"progress_updated","manga_id":"one-piece","chapter":25,"status":"reading","version":2}`

func onePieceEvent(userID, origin string) librarydomain.ProgressUpdated {
	return librarydomain.ProgressUpdated{
		UserID: userID, MangaID: "one-piece", Chapter: 25,
		Status: librarydomain.StatusReading, Version: 2, OriginSessionID: origin,
	}
}

// F03-7
func TestTCPPublishReachesEverySessionOfTheUser(t *testing.T) {
	srv := startServer(t)
	a, _ := login(t, srv, "u_1")
	b, _ := login(t, srv, "u_1")

	publish(t, srv, onePieceEvent("u_1", ""))

	if got := a.readLine(); got != onePiece25 {
		t.Fatalf("session A got %s, want %s", got, onePiece25)
	}
	if got := b.readLine(); got != onePiece25 {
		t.Fatalf("session B got %s, want %s", got, onePiece25)
	}
}

// F03-8
func TestTCPPublishNeverReachesOtherUsers(t *testing.T) {
	srv := startServer(t)
	a, _ := login(t, srv, "u_1")
	c, _ := login(t, srv, "u_2")

	publish(t, srv, onePieceEvent("u_1", ""))

	if got := a.readLine(); got != onePiece25 {
		t.Fatalf("owner got %s, want %s", got, onePiece25)
	}
	c.expectNothing(300 * time.Millisecond)
}

// F03-9
func TestTCPPublishSkipsOriginSession(t *testing.T) {
	srv := startServer(t)
	a, aID := login(t, srv, "u_1")
	b, _ := login(t, srv, "u_1")

	publish(t, srv, onePieceEvent("u_1", aID))

	if got := b.readLine(); got != onePiece25 {
		t.Fatalf("other session got %s, want %s", got, onePiece25)
	}
	a.expectNothing(300 * time.Millisecond)
}

// F03-11
func TestTCPDisconnectedSessionDoesNotStopDelivery(t *testing.T) {
	srv := startServer(t)
	a, _ := login(t, srv, "u_1")
	b, _ := login(t, srv, "u_1")
	gone, _ := login(t, srv, "u_1")

	gone.conn.Close()
	publish(t, srv, onePieceEvent("u_1", ""))

	if got := a.readLine(); got != onePiece25 {
		t.Fatalf("session A got %s, want %s", got, onePiece25)
	}
	if got := b.readLine(); got != onePiece25 {
		t.Fatalf("session B got %s, want %s", got, onePiece25)
	}

	publish(t, srv, onePieceEvent("u_1", ""))
	if got := a.readLine(); got != onePiece25 {
		t.Fatalf("session A second event = %s", got)
	}

	late, _ := login(t, srv, "u_1")
	publish(t, srv, onePieceEvent("u_1", ""))
	if got := late.readLine(); got != onePiece25 {
		t.Fatalf("new session got %s, want %s", got, onePiece25)
	}
}

func TestTCPSlowSessionDoesNotBlockPublishOrOthers(t *testing.T) {
	srv := startServer(t, func(s *transport.TCPServer) { s.WriteTimeout = 200 * time.Millisecond })
	fast, fastID := login(t, srv, "u_1")
	_, _ = login(t, srv, "u_1") // never reads after auth_ok

	// Flood only the slow session (the fast one is the origin, so it is skipped)
	// until its socket buffers and queue are full.
	start := time.Now()
	for i := 0; i < 20000; i++ {
		publish(t, srv, onePieceEvent("u_1", fastID))
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("publishing took %v; a slow session blocked the publisher", elapsed)
	}

	publish(t, srv, onePieceEvent("u_1", ""))
	if got := fast.readLine(); got != onePiece25 {
		t.Fatalf("fast session got %s, want %s", got, onePiece25)
	}
}

// F03-11
func TestTCPSessionThatStopsReadingIsClosedAfterWriteTimeout(t *testing.T) {
	drops := &dropRecorder{dropped: make(chan string, 8)}
	srv := startServerWithLog(t, slog.New(drops), func(s *transport.TCPServer) { s.WriteTimeout = 200 * time.Millisecond })
	slow, slowID := login(t, srv, "u_1")
	fast, fastID := login(t, srv, "u_1")

	// Feed the slow session 1 MiB events until the server drops it. However
	// large the OS socket buffers are, they fill and a write blocks. One event
	// per 20ms queues at most about 10 during one 200ms write, far below the
	// 64-line queue, so only the write timeout can close the session.
	big := onePieceEvent("u_1", fastID)
	big.MangaID = strings.Repeat("x", 1<<20)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	giveUp := time.After(15 * time.Second)
	for dropped := false; !dropped; {
		select {
		case reason := <-drops.dropped:
			if reason != slowID {
				t.Fatalf("server dropped session %s, want slow session %s", reason, slowID)
			}
			dropped = true
		case <-tick.C:
			publish(t, srv, big)
		case <-giveUp:
			t.Fatal("slow session never dropped after WriteTimeout")
		}
	}

	// The client sees the close: it drains what was buffered, then gets EOF
	// or a reset, not a read timeout.
	_ = slow.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := io.Copy(io.Discard, slow.conn)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("slow session still open after the server dropped it")
	}

	publish(t, srv, onePieceEvent("u_1", ""))
	if got := fast.readLine(); got != onePiece25 {
		t.Fatalf("fast session got %s, want %s", got, onePiece25)
	}
}

// dropRecorder is a slog.Handler that reports the session_id of every
// session the server drops after a failed write. A drop for being too slow
// (queue full) is reported as "too slow: <id>" so the test can tell them apart.
type dropRecorder struct {
	dropped chan string
}

func (*dropRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (d *dropRecorder) WithAttrs([]slog.Attr) slog.Handler     { return d }
func (d *dropRecorder) WithGroup(string) slog.Handler          { return d }

func (d *dropRecorder) Handle(_ context.Context, r slog.Record) error {
	var prefix string
	switch r.Message {
	case "tcp write failed, dropping session":
	case "tcp session too slow, dropping":
		prefix = "too slow: "
	default:
		return nil
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "session_id" {
			select {
			case d.dropped <- prefix + a.Value.String():
			default:
			}
			return false
		}
		return true
	})
	return nil
}

func TestTCPShutdownClosesSessionsAndReturns(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := transport.NewTCPServer("127.0.0.1:0", newTokens(), log)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	authed, _ := login(t, srv, "u_1")
	pending := dial(t, srv)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	authed.expectClosed(time.Second)
	pending.expectClosed(time.Second)
}

func TestTCPRunFailsWhenAddressIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := transport.NewTCPServer(ln.Addr().String(), newTokens(), log)

	if err := srv.Run(context.Background()); err == nil {
		t.Fatal("Run returned nil on a taken address")
	}
}

func TestTCPBackToBackEventsArriveAsSeparateLines(t *testing.T) {
	srv := startServer(t)
	a, _ := login(t, srv, "u_1")

	publish(t, srv, onePieceEvent("u_1", ""))
	publish(t, srv, librarydomain.ProgressUpdated{
		UserID: "u_1", MangaID: "naruto", Chapter: 700, Status: librarydomain.StatusCompleted, Version: 5,
	})

	if got := a.readLine(); got != onePiece25 {
		t.Fatalf("first line = %s", got)
	}
	if got := a.readLine(); got != `{"type":"progress_updated","manga_id":"naruto","chapter":700,"status":"completed","version":5}` {
		t.Fatalf("second line = %s", got)
	}
}
