package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	timer := time.NewTimer(testWait)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		t.Fatal("timed out waiting for test event")
		var zero T
		return zero
	}
}

func TestDiscussionConcurrentMembershipAndChat(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	observer := f.connect(t, "observer")
	join(t, observer, "general", "observer")

	const workers = 5
	start := make(chan struct{})
	finished := make(chan error, workers)
	wantOrder := make(map[string][]string)
	for i := range workers {
		user := fmt.Sprintf("participant%d", i)
		conn := f.connect(t, user)
		wantOrder[user] = []string{"joined", "chat", "left"}
		go func() {
			<-start
			for _, msg := range []string{
				`{"type":"join","room":"general"}`,
				`{"type":"chat","room":"general","text":"hi"}`,
				`{"type":"leave","room":"general"}`,
			} {
				if err := writeText(conn, msg); err != nil {
					finished <- err
					return
				}
			}
			finished <- nil
		}()
	}
	close(start)
	for range workers {
		if err := await(t, finished); err != nil {
			t.Fatal(err)
		}
	}
	for range workers * 3 {
		ev := readEvent(t, observer)
		order := wantOrder[ev.User]
		if ev.Room != "general" || len(order) == 0 || ev.Type != order[0] {
			t.Fatalf("unexpected event %+v, remaining order for user = %v", ev, order)
		}
		wantOrder[ev.User] = order[1:]
	}
	expectNextChat(t, observer, "general", "observer", "no duplicate events")
}

func TestDiscussionConcurrentDisconnectAndChat(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	start := make(chan struct{})
	finished := make(chan error, 2)
	go func() {
		<-start
		finished <- bob.Close()
	}()
	go func() {
		<-start
		finished <- writeText(alice, `{"type":"chat","room":"general","text":"hello"}`)
	}()
	close(start)
	for range 2 {
		if err := await(t, finished); err != nil {
			t.Fatal(err)
		}
	}

	got := make(map[string]testEvent)
	for range 2 {
		ev := readEvent(t, alice)
		got[ev.Type] = ev
	}
	if got["left"] != (testEvent{Type: "left", Room: "general", User: "bob"}) {
		t.Fatalf("left event = %+v", got["left"])
	}
	chat := got["chat"]
	if chat.Room != "general" || chat.User != "alice" || chat.Text != "hello" || chat.Unix == nil {
		t.Fatalf("chat event = %+v", chat)
	}
	expectNextChat(t, alice, "general", "alice", "no duplicate left")
}

func TestDiscussionHeartbeatRemovesUnresponsivePeer(t *testing.T) {
	limits := defaultTiming()
	limits.ping = 20 * time.Millisecond
	limits.pong = 400 * time.Millisecond
	f := setupDiscussion(t, limits, nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	// Only Alice keeps reading, so Gorilla answers Ping frames for her.
	pongs := 0
	answer := alice.PingHandler()
	alice.SetPingHandler(func(data string) error {
		pongs++
		return answer(data)
	})
	expectEvent(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	if pongs == 0 {
		t.Fatal("the healthy connection received no heartbeat")
	}
	expectNextChat(t, alice, "general", "alice", "responsive peer remains")
}

// writeGate stalls a network write without depending on TCP buffer sizes.
// Closing the real connection also wakes the stalled writer.
type writeGate struct {
	entered  chan struct{}
	resume   chan struct{}
	returned chan struct{}
	started  sync.Once
	ended    sync.Once
	fail     bool
}

func newWriteGate(fail bool) *writeGate {
	return &writeGate{entered: make(chan struct{}), resume: make(chan struct{}), returned: make(chan struct{}), fail: fail}
}

type gatedConn struct {
	net.Conn
	gate   atomic.Pointer[writeGate]
	closed chan struct{}
	once   sync.Once
}

func (c *gatedConn) Write(b []byte) (int, error) {
	if gate := c.gate.Load(); gate != nil {
		gate.started.Do(func() { close(gate.entered) })
		defer gate.ended.Do(func() { close(gate.returned) })
		select {
		case <-c.closed:
			return 0, net.ErrClosed
		case <-gate.resume:
			if gate.fail {
				return 0, net.ErrClosed
			}
		}
	}
	return c.Conn.Write(b)
}

func (c *gatedConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

type gatedListener struct {
	net.Listener
	nextGate atomic.Pointer[writeGate]
	accepted chan *gatedConn
}

func (l *gatedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	wrapped := &gatedConn{Conn: conn, closed: make(chan struct{})}
	wrapped.gate.Store(l.nextGate.Swap(nil))
	select {
	case l.accepted <- wrapped:
	default:
	}
	return wrapped, nil
}

func setupGatedDiscussion(t *testing.T) (*discussionFixture, *gatedListener) {
	t.Helper()
	var l *gatedListener
	f := setupDiscussion(t, defaultTiming(), func(server *httptest.Server) {
		l = &gatedListener{Listener: server.Listener, accepted: make(chan *gatedConn, 8)}
		server.Listener = l
	})
	return f, l
}

func TestDiscussionEvictsSlowClient(t *testing.T) {
	f, listener := setupGatedDiscussion(t)
	alice := f.connect(t, "alice")
	await(t, listener.accepted)
	bob := f.connect(t, "bob")
	slow := await(t, listener.accepted)
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	gate := newWriteGate(false)
	slow.gate.Store(gate)
	expectNextChat(t, alice, "general", "alice", "starts the blocked write")
	await(t, gate.entered)
	// One write is stalled, then 128 more fill Bob's queue. Alice reads each
	// echo so only Bob, whose writes are gated, can run out of room.
	for i := range 129 {
		expectNextChat(t, alice, "general", "alice", fmt.Sprintf("message %d", i))
	}
	expectEvent(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	await(t, gate.returned)
	expectNextChat(t, alice, "general", "alice", "healthy peer still receives")
}

func TestDiscussionWriterFailureUnblocksReader(t *testing.T) {
	f, listener := setupGatedDiscussion(t)
	alice := f.connect(t, "alice")
	await(t, listener.accepted)
	bob := f.connect(t, "bob")
	bobSocket := await(t, listener.accepted)
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	gate := newWriteGate(true)
	bobSocket.gate.Store(gate)
	expectNextChat(t, alice, "general", "alice", "triggers a write failure")
	await(t, gate.entered)
	close(gate.resume)
	expectEvent(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	await(t, bobSocket.closed)
	expectNextChat(t, alice, "general", "alice", "no duplicate cleanup")
}

func TestDiscussionShutdownClosesActiveConnections(t *testing.T) {
	f, listener := setupGatedDiscussion(t)
	alice := f.connect(t, "alice")
	socket := await(t, listener.accepted)
	join(t, alice, "general", "alice")
	gate := newWriteGate(false)
	socket.gate.Store(gate)
	send(t, alice, `{"type":"chat","room":"general","text":"writer is active"}`)
	await(t, gate.entered)

	ctx, cancel := context.WithTimeout(t.Context(), testWait)
	defer cancel()
	if err := f.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.returned:
	default:
		t.Fatal("shutdown returned while the writer was blocked")
	}
	expectConnectionClosed(t, alice)
	expectShutdownRejection(t, f)
	if err := f.server.Shutdown(ctx); err != nil {
		t.Fatalf("second shutdown: %v", err)
	}
}

func TestDiscussionShutdownWaitsForConcurrentUpgrade(t *testing.T) {
	f, listener := setupGatedDiscussion(t)
	gate := newWriteGate(false)
	listener.nextGate.Store(gate)
	var release sync.Once
	unblock := func() { release.Do(func() { close(gate.resume) }) }
	t.Cleanup(unblock)
	handshake := make(chan error, 1)
	go func() {
		conn, res, err := f.dial(t.Context(), "alice")
		if res != nil {
			defer res.Body.Close()
		}
		if err != nil {
			handshake <- err
			return
		}
		defer conn.Close()
		handshake <- connectionClosed(conn)
	}()
	await(t, gate.entered)

	// The handler is already admitted but cannot finish the handshake yet.
	// An expired budget must report that the handler has not drained.
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if err := f.server.Shutdown(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown during handshake = %v, want deadline exceeded", err)
	}
	expectShutdownRejection(t, f)
	unblock()

	ctx, finish := context.WithTimeout(t.Context(), testWait)
	defer finish()
	if err := f.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := await(t, handshake); err != nil {
		t.Fatal(err)
	}
}

func expectShutdownRejection(t *testing.T, f *discussionFixture) {
	t.Helper()
	conn, res, err := f.dial(t.Context(), "late")
	if conn != nil {
		conn.Close()
	}
	if res != nil {
		defer res.Body.Close()
	}
	if err == nil || res == nil || res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("late handshake response = %v, error = %v, want 503", res, err)
	}
}

func expectConnectionClosed(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	if err := connectionClosed(conn); err != nil {
		t.Fatal(err)
	}
}

func connectionClosed(conn *websocket.Conn) error {
	if err := conn.SetReadDeadline(time.Now().Add(testWait)); err != nil {
		return err
	}
	_, _, err := conn.ReadMessage()
	var networkErr net.Error
	if err == nil || (errors.As(err, &networkErr) && networkErr.Timeout()) {
		return fmt.Errorf("read error = %v, want a closed connection", err)
	}
	return nil
}
