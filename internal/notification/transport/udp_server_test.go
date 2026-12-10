package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/notification/transport"
)

const (
	// udpTestWait bounds startup, shutdown, and reads expecting a packet.
	udpTestWait    = 3 * time.Second
	subscribed     = `{"type":"subscribed"}`
	unsubscribed   = `{"type":"unsubscribed"}`
	invalidToken   = `{"type":"error","message":"invalid token"}`
	chapterMessage = `{"type":"new_chapter","manga_id":"one-piece","title":"One Piece","chapter":1101}`
)

var chapterRelease = catalogdomain.ChapterReleased{MangaID: "one-piece", Title: "One Piece", TotalChapters: 1101}

// udpLogs captures the listener's ephemeral address and destinations with
// reported socket write errors.
type udpLogs struct {
	ready chan string
	mu    sync.Mutex
	errs  []string
}

// Write consumes a slog JSON record. Readiness is signaled without blocking
// the listener on the test's receiver.
func (l *udpLogs) Write(data []byte) (int, error) {
	var record struct {
		Message string `json:"msg"`
		Addr    string `json:"addr"`
		Err     string `json:"err"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return 0, err
	}
	switch record.Message {
	case "udp notifications listening":
		select {
		case l.ready <- record.Addr:
		default:
		}
	case "udp notification send failed":
		if record.Err != "" {
			l.mu.Lock()
			l.errs = append(l.errs, record.Addr)
			l.mu.Unlock()
		}
	}
	return len(data), nil
}

// udpFixture supplies a loopback server and a token service that signs JWTs
// accepted by that server.
type udpFixture struct {
	tokens *identityinfra.TokenService
	server *transport.UDPServer
	logs   *udpLogs
}

func newUDPFixture() *udpFixture {
	tokens := identityinfra.NewTokenService([]byte("notification-test-key"), time.Hour)
	logs := &udpLogs{ready: make(chan string, 1)}
	server := transport.NewUDPServer("127.0.0.1:0", tokens, slog.New(slog.NewJSONHandler(logs, nil)))
	return &udpFixture{tokens: tokens, server: server, logs: logs}
}

// run waits for the real listener's readiness log and returns the bound
// address and a stop function that waits for Run to exit.
func (f *udpFixture) run(t *testing.T) (*net.UDPAddr, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = f.server.Run(ctx)
	}()
	stop := func() {
		t.Helper()
		cancel()
		select {
		case <-done:
			if runErr != nil {
				t.Errorf("Run after cancellation: %v", runErr)
			}
		case <-time.After(udpTestWait):
			t.Error("Run did not stop after cancellation")
		}
	}
	t.Cleanup(stop)

	select {
	case addr := <-f.logs.ready:
		resolved, err := net.ResolveUDPAddr("udp4", addr)
		if err != nil || resolved.Port == 0 {
			t.Fatalf("invalid listener address %q: %v", addr, err)
		}
		return resolved, stop
	case <-done:
		t.Fatalf("Run exited before readiness: %v", runErr)
	case <-time.After(udpTestWait):
		t.Fatal("timed out waiting for UDP readiness")
	}
	return nil, nil
}

func issueUDPToken(t *testing.T, tokens *identityinfra.TokenService, claims identitydomain.Claims) string {
	t.Helper()
	token, err := tokens.Issue(claims)
	if err != nil {
		t.Fatalf("issue test JWT: %v", err)
	}
	return token
}

func (f *udpFixture) token(t *testing.T, user string) string {
	t.Helper()
	return issueUDPToken(t, f.tokens, identitydomain.Claims{UserID: user, Username: user})
}

func (f *udpFixture) publish(t *testing.T, event catalogdomain.ChapterReleased) {
	t.Helper()
	if err := f.server.NotifyChapterReleased(t.Context(), event); err != nil {
		t.Fatalf("NotifyChapterReleased: %v", err)
	}
}

func dialUDP(t *testing.T, addr *net.UDPAddr) *net.UDPConn {
	t.Helper()
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		t.Fatalf("dial UDP: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func writeUDP(t *testing.T, conn *net.UDPConn, data string) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(udpTestWait)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte(data)); err != nil {
		t.Fatalf("write UDP: %v", err)
	}
}

// expectUDP compares decoded JSON within one read deadline. During concurrent
// broadcasts, skipChapters lets a test wait for an interleaved acknowledgment.
func expectUDP(t *testing.T, conn *net.UDPConn, expected string, skipChapters bool) {
	t.Helper()
	var want map[string]any
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(udpTestWait)); err != nil {
		t.Fatal(err)
	}
	var buf [2048]byte
	for {
		n, _, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			t.Fatalf("read UDP waiting for %s: %v", expected, err)
		}
		var got map[string]any
		if json.Unmarshal(buf[:n], &got) != nil {
			t.Fatalf("received invalid JSON, want %s", expected)
		}
		if skipChapters && got["type"] == "new_chapter" {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected UDP payload, want %s", expected)
		}
		return
	}
}

func expectUDPQuiet(t *testing.T, conn *net.UDPConn) {
	t.Helper()
	expectNoUDPExcept(t, conn, "")
}

// expectNoUDPExcept allows only queuedMessage during the observation window.
// An empty queuedMessage requires silence until the read deadline.
func expectNoUDPExcept(t *testing.T, conn *net.UDPConn, queuedMessage string) {
	t.Helper()
	var queued map[string]any
	if queuedMessage != "" {
		if err := json.Unmarshal([]byte(queuedMessage), &queued); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var buf [2048]byte
	for {
		n, _, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				return
			}
			t.Fatalf("expected a UDP read timeout, got %v", err)
		}
		var got map[string]any
		if queued == nil || json.Unmarshal(buf[:n], &got) != nil || !reflect.DeepEqual(got, queued) {
			t.Fatal("received an unexpected UDP packet")
		}
	}
}

func subscribeUDP(t *testing.T, conn *net.UDPConn, token string) {
	t.Helper()
	writeUDP(t, conn, fmt.Sprintf(`{"type":"subscribe","token":%q}`, token))
	expectUDP(t, conn, subscribed, false)
}

// TestUDPListenerStartsAndStops publishes outside the listener's lifetime and
// checks that another socket can bind to the same address after shutdown.
func TestUDPListenerStartsAndStops(t *testing.T) {
	f := newUDPFixture()
	f.publish(t, chapterRelease) // No listener yet.
	addr, stop := f.run(t)
	subscribeUDP(t, dialUDP(t, addr), f.token(t, "alice"))
	stop()
	f.publish(t, chapterRelease) // Listener has stopped.

	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatalf("bind after shutdown: %v", err)
	}
	conn.Close()
}

// TestUDPListenerReportsBindFailure uses the active server's address to check
// that a second server reports its bind failure before its context expires.
func TestUDPListenerReportsBindFailure(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	server := transport.NewUDPServer(addr.String(), f.tokens, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithTimeout(t.Context(), udpTestWait)
	defer cancel()
	if err := server.Run(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("Run on an occupied address: got %v, want a startup error", err)
	}
}

// TestUDPShutdownClearsSubscriberState keeps the old subscriber socket open
// across a restart. An unconnected socket can receive from either server port.
func TestUDPShutdownClearsSubscriberState(t *testing.T) {
	f := newUDPFixture()
	addr, stop := f.run(t)
	old, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { old.Close() })
	if err := old.SetWriteDeadline(time.Now().Add(udpTestWait)); err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"type":"subscribe","token":%q}`, f.token(t, "alice"))
	if _, err := old.WriteToUDP([]byte(req), addr); err != nil {
		t.Fatal(err)
	}
	expectUDP(t, old, subscribed, false)
	stop()

	addr, _ = f.run(t)
	current := dialUDP(t, addr)
	subscribeUDP(t, current, f.token(t, "bob"))
	f.publish(t, chapterRelease)
	expectUDP(t, current, chapterMessage, false)
	expectUDPQuiet(t, old)
}

// TestUDPRejectsInvalidJWT uses a token signed with the wrong key for the same
// user and checks that both rejected requests leave membership intact.
func TestUDPRejectsInvalidJWT(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	client := dialUDP(t, addr)
	otherKey := identityinfra.NewTokenService([]byte("other-notification-test-key"), time.Hour)
	badToken := issueUDPToken(t, otherKey, identitydomain.Claims{UserID: "alice", Username: "alice"})
	writeUDP(t, client, fmt.Sprintf(`{"type":"subscribe","token":%q}`, badToken))
	expectUDP(t, client, invalidToken, false)
	f.publish(t, chapterRelease)
	expectUDPQuiet(t, client)

	subscribeUDP(t, client, f.token(t, "alice"))
	writeUDP(t, client, fmt.Sprintf(`{"type":"unsubscribe","token":%q}`, badToken))
	expectUDP(t, client, invalidToken, false)
	f.publish(t, chapterRelease)
	expectUDP(t, client, chapterMessage, false)
}

// TestUDPIgnoresMalformedDatagrams checks that malformed inputs leave both an
// unsubscribed address and an existing subscription in their original states.
func TestUDPIgnoresMalformedDatagrams(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	client := dialUDP(t, addr)
	token := f.token(t, "alice")
	subscribe := fmt.Sprintf(`{"type":"subscribe","token":%q}`, token)
	for _, data := range []string{
		"",
		"null",
		"[" + subscribe + "]",
		`{"type":`,
		`{"type":"subscribe","token":123}`,
		subscribe + " {}",
		subscribe + " trailing",
		fmt.Sprintf(`{"type":"unknown","token":%q}`, token),
	} {
		writeUDP(t, client, data)
	}
	expectUDPQuiet(t, client)
	f.publish(t, chapterRelease)
	expectUDPQuiet(t, client)

	subscribeUDP(t, client, token)
	writeUDP(t, client, fmt.Sprintf(`{"type":"unsubscribe","token":%q} {}`, token))
	writeUDP(t, client, `{"type":"unsubscribe"}`)
	expectUDP(t, client, invalidToken, false)
	f.publish(t, chapterRelease)
	expectUDP(t, client, chapterMessage, false)
}

// TestUDPSameUserSessionsAreIndependent uses one JWT on two sockets and checks
// duplicate requests and delivery after one socket unsubscribes.
func TestUDPSameUserSessionsAreIndependent(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	first := dialUDP(t, addr)
	second := dialUDP(t, addr)
	neverSubscribed := dialUDP(t, addr)
	token := f.token(t, "alice")
	subscribeUDP(t, first, token)
	subscribeUDP(t, first, token)
	subscribeUDP(t, second, token)

	f.publish(t, chapterRelease)
	expectUDP(t, first, chapterMessage, false)
	expectUDP(t, second, chapterMessage, false)
	expectUDPQuiet(t, first) // Duplicate subscribe must not duplicate sends.

	unsubscribe := fmt.Sprintf(`{"type":"unsubscribe","token":%q}`, token)
	writeUDP(t, first, unsubscribe)
	expectUDP(t, first, unsubscribed, false)
	writeUDP(t, first, unsubscribe)
	expectUDP(t, first, unsubscribed, false)
	f.publish(t, chapterRelease)
	expectUDP(t, second, chapterMessage, false)
	expectUDPQuiet(t, first)
	expectUDPQuiet(t, neverSubscribed)
}

// TestUDPUnsubscribeChecksOwner checks a claimed user ID in the payload and a
// later subscription by a different verified user on the same socket.
func TestUDPUnsubscribeChecksOwner(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	client := dialUDP(t, addr)
	alice, bob := f.token(t, "alice"), f.token(t, "bob")
	subscribeUDP(t, client, alice)

	writeUDP(t, client, fmt.Sprintf(`{"type":"unsubscribe","token":%q,"user_id":"alice"}`, bob))
	expectUDP(t, client, unsubscribed, false)
	f.publish(t, chapterRelease)
	expectUDP(t, client, chapterMessage, false)

	subscribeUDP(t, client, bob) // A valid subscribe can take over a reused address.
	writeUDP(t, client, fmt.Sprintf(`{"type":"unsubscribe","token":%q}`, alice))
	expectUDP(t, client, unsubscribed, false)
	f.publish(t, chapterRelease)
	expectUDP(t, client, chapterMessage, false)
	writeUDP(t, client, fmt.Sprintf(`{"type":"unsubscribe","token":%q}`, bob))
	expectUDP(t, client, unsubscribed, false)
	f.publish(t, chapterRelease)
	expectUDPQuiet(t, client)
}

// TestUDPContinuesAfterReceiverCloses checks delivery and new subscriptions
// with a stale address in the registry. UDP can report a successful send to it.
func TestUDPContinuesAfterReceiverCloses(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	closed := dialUDP(t, addr)
	remaining := dialUDP(t, addr)
	subscribeUDP(t, closed, f.token(t, "alice"))
	subscribeUDP(t, remaining, f.token(t, "bob"))
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	f.publish(t, chapterRelease)
	expectUDP(t, remaining, chapterMessage, false)
	another := dialUDP(t, addr)
	subscribeUDP(t, another, f.token(t, "charlie"))
	f.publish(t, chapterRelease)
	expectUDP(t, remaining, chapterMessage, false)
	expectUDP(t, another, chapterMessage, false)
}

// TestUDPWriteErrorsTryEverySubscriberAndKeepServing forces real write errors
// with an oversized datagram. A later valid release verifies that the socket
// can still deliver to both recipients.
func TestUDPWriteErrorsTryEverySubscriberAndKeepServing(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	first := dialUDP(t, addr)
	second := dialUDP(t, addr)
	subscribeUDP(t, first, f.token(t, "alice"))
	subscribeUDP(t, second, f.token(t, "bob"))

	oversized := chapterRelease
	oversized.Title = strings.Repeat("x", 70<<10)
	f.publish(t, oversized)
	f.logs.mu.Lock()
	failed := slices.Clone(f.logs.errs)
	f.logs.mu.Unlock()
	want := []string{first.LocalAddr().String(), second.LocalAddr().String()}
	slices.Sort(failed)
	slices.Sort(want)
	if !slices.Equal(failed, want) {
		t.Fatalf("destinations with logged write errors: got %v, want %v", failed, want)
	}

	f.publish(t, chapterRelease)
	expectUDP(t, first, chapterMessage, false)
	expectUDP(t, second, chapterMessage, false)
}

// TestUDPConcurrentSubscriptionsAndBroadcasts runs two publishers while a
// client changes subscriptions, then uses a distinct release to check final membership.
func TestUDPConcurrentSubscriptionsAndBroadcasts(t *testing.T) {
	f := newUDPFixture()
	addr, _ := f.run(t)
	stable := dialUDP(t, addr)
	changing := dialUDP(t, addr)
	subscribeUDP(t, stable, f.token(t, "alice"))
	bob := f.token(t, "bob")
	const eventsPerPublisher = 8
	t.Run("concurrent", func(t *testing.T) {
		for n := range 2 {
			t.Run(fmt.Sprintf("publisher%d", n), func(t *testing.T) {
				t.Parallel()
				for range eventsPerPublisher {
					f.publish(t, chapterRelease)
				}
			})
		}
		t.Run("subscriptions", func(t *testing.T) {
			t.Parallel()
			for range 8 {
				writeUDP(t, changing, fmt.Sprintf(`{"type":"subscribe","token":%q}`, bob))
				expectUDP(t, changing, subscribed, true)
				writeUDP(t, changing, fmt.Sprintf(`{"type":"unsubscribe","token":%q}`, bob))
				expectUDP(t, changing, unsubscribed, true)
			}
		})
	})
	for range 2 * eventsPerPublisher {
		expectUDP(t, stable, chapterMessage, false)
	}

	finalRelease := chapterRelease
	finalRelease.TotalChapters = 1102
	f.publish(t, finalRelease)
	expectUDP(t, stable, `{"type":"new_chapter","manga_id":"one-piece","title":"One Piece","chapter":1102}`, false)
	// The unsubscribed socket may still have chapter 1101 packets queued from
	// broadcasts that overlapped its subscription changes.
	expectNoUDPExcept(t, changing, chapterMessage)
}
