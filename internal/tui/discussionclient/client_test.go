package discussionclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	discussion "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identity "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
)

const waitTime = 5 * time.Second

func init() { gin.SetMode(gin.TestMode) }

type runningClient struct {
	*Client
	changed chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

func start(t *testing.T, c *Client, observe func()) runningClient {
	t.Helper()
	changed := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	c.OnChange = func() {
		if observe != nil {
			observe()
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	go func() {
		defer close(done)
		c.Run(ctx, func(f func()) { go f() })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(waitTime):
			t.Error("discussion worker did not stop")
		}
	})
	return runningClient{Client: c, changed: changed, cancel: cancel, done: done}
}

func await(t *testing.T, c runningClient, ready func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.NewTimer(waitTime)
	defer deadline.Stop()
	for {
		snap := c.Snapshot()
		if ready(snap) {
			return snap
		}
		select {
		case <-c.changed:
		case <-deadline.C:
			t.Fatalf("unexpected state: %+v, events: %+v", snap.State, snap.Events)
		}
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(waitTime):
		t.Fatal("timed out waiting for test event")
		var zero T
		return zero
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func signed(t *testing.T, tokens *identityinfra.TokenService, name string) string {
	t.Helper()
	token, err := tokens.Issue(identity.Claims{UserID: "user_" + name, Username: name})
	must(t, err)
	return token
}

func k03(t *testing.T) (string, *identityinfra.TokenService) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tokens := identityinfra.NewTokenService([]byte("discussion-client-test-secret"), time.Hour)
	r := gin.New()
	d := discussion.NewServer(log, nil)
	d.RegisterRoutes(r, identitytransport.RequireUser(tokens))
	httpServer := httptest.NewServer(r)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitTime)
		defer cancel()
		if err := d.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		httpServer.Close()
	})
	return "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws", tokens
}

func ready(t *testing.T, address, token, name string) runningClient {
	t.Helper()
	c := start(t, New(address, token, name), nil)
	await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
	return c
}

func join(t *testing.T, c runningClient, room string) {
	t.Helper()
	must(t, c.Join(room))
	await(t, c, func(s Snapshot) bool { return s.State.Membership == Joined && s.State.Room == room })
}

// onlyReplay reports whether every buffered event came from the server's
// join replay (history) or the client's own present line.
func onlyReplay(snapshot Snapshot) bool {
	for _, ev := range snapshot.Events {
		if ev.Type != "history" && ev.Type != "present" {
			return false
		}
	}
	return true
}

func hasChat(snapshot Snapshot, text string) bool {
	for _, ev := range snapshot.Events {
		if ev.Type == "chat" && ev.Text == text {
			return true
		}
	}
	return false
}

func TestK03RoomChatIsolationAndLateJoin(t *testing.T) {
	url, tokens := k03(t)
	alice := ready(t, url, signed(t, tokens, "alice"), "alice")
	bob := ready(t, url, signed(t, tokens, "bob"), "bob")
	charlie := ready(t, url, signed(t, tokens, "charlie"), "charlie")
	join(t, alice, "general")
	join(t, bob, "general")
	join(t, charlie, "one-piece")
	must(t, alice.Send("Chào [red]世界"))
	must(t, bob.Send("Reply"))
	for _, cli := range []runningClient{alice, bob} {
		snap := await(t, cli, func(s Snapshot) bool { return hasChat(s, "Chào [red]世界") && hasChat(s, "Reply") })
		count := 0
		for _, event := range snap.Events {
			if event.Text == "Chào [red]世界" {
				count++
				if event.User != "alice" || event.Unix == 0 {
					t.Fatalf("invalid chat event: %+v", event)
				}
			}
		}
		if count != 1 {
			t.Fatalf("echo count = %d, want 1", count)
		}
	}
	must(t, charlie.Send("manga marker"))
	snap := await(t, charlie, func(s Snapshot) bool { return hasChat(s, "manga marker") })
	if hasChat(snap, "Reply") || hasChat(snap, "Chào [red]世界") {
		t.Fatal("general chat reached the manga room")
	}
	join(t, charlie, "general")
	// Earlier general chat arrives only as replayed history, never as live chat.
	snap = await(t, charlie, func(s Snapshot) bool { return s.Members != nil })
	if !onlyReplay(snap) || hasChat(snap, "Reply") || hasChat(snap, "Chào [red]世界") {
		t.Fatalf("late join replayed earlier chat as live chat: %+v", snap.Events)
	}
	must(t, alice.Send("after late join"))
	await(t, charlie, func(s Snapshot) bool { return hasChat(s, "after late join") })
}

func TestK03SameJWTLeaveSwitchAndRejoin(t *testing.T) {
	url, tokens := k03(t)
	token := signed(t, tokens, "alice")
	first := ready(t, url, token, "alice")
	second := ready(t, url, token, "alice")
	join(t, first, "general")
	if err := second.Send("outside"); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("unjoined connection send = %v", err)
	}
	join(t, second, "general")
	must(t, first.Send("before switch"))
	await(t, second, func(s Snapshot) bool { return hasChat(s, "before switch") })
	must(t, first.Join("one-piece"))
	snap := await(t, second, func(s Snapshot) bool {
		for _, ev := range s.Events {
			if ev.Type == "left" && ev.User == "alice" {
				return true
			}
		}
		return false
	})
	if snap.State.Membership != Joined || !hasChat(snap, "before switch") {
		t.Fatalf("same-username left changed the other client: %+v", snap)
	}
	await(t, first, func(s Snapshot) bool { return s.State.Membership == Joined && s.State.Room == "one-piece" })
	must(t, first.Send("manga only"))
	await(t, first, func(s Snapshot) bool { return hasChat(s, "manga only") })
	must(t, second.Leave())
	snap = await(t, second, func(s Snapshot) bool { return s.State.Membership == NoRoom })
	if len(snap.Events) != 0 || snap.State.Err != "" {
		t.Fatalf("leave did not clear state or exposed its barrier: %+v", snap)
	}
	join(t, second, "general")
	if snap := second.Snapshot(); !onlyReplay(snap) {
		t.Fatalf("rejoin retained live events from the old membership: %+v", snap)
	}
}

type wirePeer struct {
	conn *websocket.Conn
}

func (p wirePeer) send(t *testing.T, v any) {
	t.Helper()
	must(t, p.conn.WriteJSON(v))
}

func (p wirePeer) recv(t *testing.T, kind, room string) request {
	t.Helper()
	must(t, p.conn.SetReadDeadline(time.Now().Add(waitTime)))
	var req request
	must(t, p.conn.ReadJSON(&req))
	if req.Type != kind || req.Room != room {
		t.Fatalf("command = %+v, want %s %s", req, kind, room)
	}
	return req
}

func testWire(t *testing.T) (string, <-chan wirePeer) {
	t.Helper()
	peers := make(chan wirePeer, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		select {
		case peers <- wirePeer{conn: conn}:
		case <-t.Context().Done():
			conn.Close()
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http"), peers
}

func takePeer(t *testing.T, peers <-chan wirePeer) wirePeer {
	t.Helper()
	p := receive(t, peers)
	t.Cleanup(func() { p.conn.Close() })
	return p
}

func ownJoin(t *testing.T, c runningClient, p wirePeer, room string) {
	t.Helper()
	must(t, c.Join(room))
	p.recv(t, "join", room)
	p.send(t, response{Type: "joined", User: "alice", Room: room})
	await(t, c, func(s Snapshot) bool { return s.State.Membership == Joined })
}

func TestLeaveBarrierIgnoresSameNameAndOldEvents(t *testing.T) {
	url, peers := testWire(t)
	client := New(url, "test", "alice")
	var holding, premature atomic.Bool
	c := start(t, client, func() {
		state := client.State()
		if holding.Load() && state.Connection == Connected && state.Membership != Leaving {
			premature.Store(true)
		}
	})
	p := takePeer(t, peers)
	await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
	ownJoin(t, c, p, "general")
	for _, target := range []string{"one-piece", "", "withheld"} {
		room := c.State().Room
		if target == "" {
			must(t, c.Leave())
		} else {
			must(t, c.Join(target))
		}
		p.recv(t, "leave", room)
		p.recv(t, "leave", room)
		holding.Store(true)
		stamp := int64(1)
		p.send(t, response{Type: "left", Room: room, User: "alice"})
		p.send(t, response{Type: "chat", Room: room, User: "alice", Text: "stale", Unix: &stamp})
		if state := c.State(); state.Membership != Leaving {
			t.Fatalf("state before private leave evidence: %+v", state)
		}
		if !errors.Is(c.Send("too late"), ErrBusy) || !errors.Is(c.Join("general"), ErrBusy) {
			t.Fatal("accepted a conflicting command while leaving")
		}
		if target == "withheld" {
			// The public disconnect reason proves the coordinator processed
			// this marker after the left and stale chat without confirming them.
			p.send(t, response{Type: "error", Message: "no private reply"})
			await(t, c, func(s Snapshot) bool {
				return s.State.Connection == Disconnected &&
					strings.Contains(s.State.Err, "room change was not confirmed: no private reply")
			})
			if premature.Load() {
				t.Fatal("client accepted a broadcast as departure evidence")
			}
			return
		}
		holding.Store(false)
		p.send(t, response{Type: "error", Message: "not a member of room " + room})
		if target == "" {
			await(t, c, func(s Snapshot) bool { return s.State.Membership == NoRoom })
			ownJoin(t, c, p, room)
		} else {
			p.recv(t, "join", target)
			p.send(t, response{Type: "joined", User: "alice", Room: target})
			await(t, c, func(s Snapshot) bool { return s.State.Membership == Joined && s.State.Room == target })
		}
		if s := c.Snapshot(); len(s.Events) != 0 || s.State.Err != "" {
			t.Fatalf("stale event or internal error reached a new room: %+v", s)
		}
	}
}

func TestCommandAdmissionAndFIFOAcrossLeave(t *testing.T) {
	url, peers := testWire(t)
	client := New(url, "test", "alice")
	entered := make(chan struct{})
	resume := make(chan struct{})
	var armed atomic.Bool
	c := start(t, client, func() {
		if armed.CompareAndSwap(true, false) {
			close(entered)
			<-resume
		}
	})
	// Release the deliberately blocked observer before waiting for the worker.
	t.Cleanup(func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	})
	p := takePeer(t, peers)
	await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
	ownJoin(t, c, p, "general")
	armed.Store(true)
	p.send(t, response{Type: "joined", Room: "general", User: "bob"})
	receive(t, entered)
	for i := range 16 {
		must(t, c.Send(fmt.Sprintf("queued %d", i)))
	}
	if err := c.Leave(); !errors.Is(err, ErrQueueFull) || c.State().Membership != Joined {
		t.Fatalf("leave on full queue = %v, state = %+v", err, c.State())
	}
	close(resume)
	got := p.recv(t, "chat", "general")
	if got.Text != "queued 0" {
		t.Fatalf("first queued command: %+v", got)
	}
	must(t, c.Leave())
	if err := c.Send("blocked"); !errors.Is(err, ErrBusy) {
		t.Fatalf("send after leave accepted = %v", err)
	}
	for i := 1; i < 16; i++ {
		got = p.recv(t, "chat", "general")
		if got.Text != fmt.Sprintf("queued %d", i) {
			t.Fatalf("queued command %d: %+v", i, got)
		}
	}
	p.recv(t, "leave", "general")
	p.recv(t, "leave", "general")
	p.send(t, response{Type: "error", Message: "not a member of room general"})
	await(t, c, func(s Snapshot) bool { return s.State.Membership == NoRoom })
}

func TestValidationAndIndependentBufferSnapshot(t *testing.T) {
	url, tokens := k03(t)
	c := ready(t, url, signed(t, tokens, "alice"), "alice")
	for _, bad := range []string{"", " general", "a\n", strings.Repeat("界", 22), "\xff"} {
		if err := c.Join(bad); !errors.Is(err, ErrRoom) {
			t.Fatalf("join %q = %v", bad, err)
		}
	}
	join(t, c, "general")
	for _, bad := range []string{" ", "\xff", strings.Repeat("界", 1366)} {
		if err := c.Send(bad); !errors.Is(err, ErrChat) {
			t.Fatalf("invalid text send = %v", err)
		}
	}
	valid := strings.Repeat("界", 1365) + "x"
	must(t, c.Send(valid))
	first := await(t, c, func(s Snapshot) bool { return hasChat(s, valid) })
	last := len(first.Events) - 1
	first.Events[last].User = "mutated"
	if c.Snapshot().Events[last].User != "alice" {
		t.Fatal("snapshot exposed client-owned data")
	}
	for i := range 110 {
		text := fmt.Sprintf("event %d", i)
		must(t, c.Send(text))
		await(t, c, func(s Snapshot) bool { return hasChat(s, text) })
	}
	snap := c.Snapshot()
	if len(snap.Events) != 100 || snap.Events[0].Text != "event 10" || snap.Events[99].Text != "event 109" {
		t.Fatal("buffer does not hold the last 100 events")
	}
}

func TestReconnectClearsRoomAfterBadEventOrTimeout(t *testing.T) {
	for _, tc := range []string{"malformed", "timeout", "unexpected error", "disconnect"} {
		t.Run(tc, func(t *testing.T) {
			url, peers := testWire(t)
			client := New(url, "test", "alice")
			client.timing.transition = 250 * time.Millisecond
			client.timing.minBackoff = 10 * time.Millisecond
			c := start(t, client, nil)
			p := takePeer(t, peers)
			await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
			ownJoin(t, c, p, "general")
			before := c.State().SocketGen
			must(t, c.Join("one-piece"))
			p.recv(t, "leave", "general")
			p.recv(t, "leave", "general")
			switch tc {
			case "malformed":
				p.send(t, json.RawMessage(`null`))
			case "unexpected error":
				p.send(t, response{Type: "error", Message: "not a member of room other"})
			case "disconnect":
				must(t, p.conn.Close())
			}
			next := takePeer(t, peers)
			snap := await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected && s.State.SocketGen > before })
			if snap.State.Membership != NoRoom || len(snap.Events) != 0 || snap.State.Target != "" {
				t.Fatalf("new connection inherited old membership: %+v", snap)
			}
			ownJoin(t, c, next, "general")
			c.cancel()
			receive(t, c.done)
		})
	}
}

func TestHandshakeAuthFailureAndDialCancellation(t *testing.T) {
	url, _ := k03(t)
	c := start(t, New(url, "invalid", "alice"), nil)
	await(t, c, func(s Snapshot) bool { return s.State.Connection == AuthFailed })
	if c.State().Retry {
		t.Fatal("auth failure retries")
	}
	c.cancel()
	receive(t, c.done)

	entered, canceled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(canceled)
	}))
	defer server.Close()
	client := start(t, New("ws"+strings.TrimPrefix(server.URL, "http"), "test", "alice"), nil)
	receive(t, entered)
	client.cancel()
	receive(t, client.done)
	receive(t, canceled)
}
