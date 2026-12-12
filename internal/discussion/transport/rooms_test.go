package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
)

const testWait = 5 * time.Second

func init() { gin.SetMode(gin.TestMode) }

type testEvent struct {
	Type    string `json:"type"`
	Room    string `json:"room"`
	User    string `json:"user"`
	Text    string `json:"text"`
	Unix    *int64 `json:"ts"`
	Message string `json:"message"`
	// Users is the members array joined with commas; nil array is "<nil>".
	Users string `json:"-"`
}

type discussionFixture struct {
	server *Server
	http   *httptest.Server
	tokens *identityinfra.TokenService
}

func setupDiscussion(t *testing.T, limits timing, decorate func(*httptest.Server)) *discussionFixture {
	t.Helper()
	server := newServer(slog.New(slog.NewTextHandler(io.Discard, nil)), limits, nil)
	tokens := identityinfra.NewTokenService([]byte("discussion-test-secret"), time.Hour)
	router := gin.New()
	server.RegisterRoutes(router, identitytransport.RequireUser(tokens))
	testHTTP := httptest.NewUnstartedServer(router)
	if decorate != nil {
		decorate(testHTTP)
	}
	testHTTP.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testWait)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("discussion cleanup: %v", err)
		}
		testHTTP.Close()
	})
	return &discussionFixture{server: server, http: testHTTP, tokens: tokens}
}

func (f *discussionFixture) issueToken(user string) (string, error) {
	return f.tokens.Issue(identitydomain.Claims{UserID: "id_" + user, Username: user})
}

func (f *discussionFixture) dial(ctx context.Context, user string) (*websocket.Conn, *http.Response, error) {
	token, err := f.issueToken(user)
	if err != nil {
		return nil, nil, err
	}
	return f.dialToken(ctx, token)
}

func (f *discussionFixture) dialToken(ctx context.Context, token string) (*websocket.Conn, *http.Response, error) {
	d := websocket.Dialer{HandshakeTimeout: testWait}
	return d.DialContext(ctx, "ws"+strings.TrimPrefix(f.http.URL, "http")+"/ws", http.Header{
		"Authorization": []string{"Bearer " + token},
	})
}

func (f *discussionFixture) connect(t *testing.T, user string) *websocket.Conn {
	t.Helper()
	token, err := f.issueToken(user)
	if err != nil {
		t.Fatal(err)
	}
	return f.connectToken(t, token)
}

func (f *discussionFixture) connectToken(t *testing.T, token string) *websocket.Conn {
	t.Helper()
	conn, res, err := f.dialToken(t.Context(), token)
	if err != nil {
		if res != nil {
			res.Body.Close()
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func writeText(conn *websocket.Conn, data string) error {
	if err := conn.SetWriteDeadline(time.Now().Add(testWait)); err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, []byte(data))
}

func send(t *testing.T, conn *websocket.Conn, data string) {
	t.Helper()
	if err := writeText(conn, data); err != nil {
		t.Fatal(err)
	}
}

// readEvent returns the next event other than members, which every join,
// leave and disconnect sends to the room; tests of the member list use readRaw.
func readEvent(t *testing.T, conn *websocket.Conn) testEvent {
	t.Helper()
	for {
		if ev := readRaw(t, conn); ev.Type != "members" {
			return ev
		}
	}
}

func readRaw(t *testing.T, conn *websocket.Conn) testEvent {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(testWait)); err != nil {
		t.Fatal(err)
	}
	var raw struct {
		testEvent
		Users *[]string `json:"users"`
	}
	if err := conn.ReadJSON(&raw); err != nil {
		t.Fatal(err)
	}
	ev := raw.testEvent
	if raw.Users != nil {
		ev.Users = strings.Join(*raw.Users, ",")
	} else if raw.Type == "members" {
		ev.Users = "<nil>"
	}
	return ev
}

func expectEvent(t *testing.T, conn *websocket.Conn, want testEvent) {
	t.Helper()
	got := readEvent(t, conn)
	if got != want {
		t.Fatalf("event = %+v, want %+v", got, want)
	}
}

func expectChat(t *testing.T, conn *websocket.Conn, room, user, message string, since int64) {
	t.Helper()
	ev := readEvent(t, conn)
	if ev.Unix == nil || *ev.Unix < since || *ev.Unix > time.Now().Unix() {
		t.Fatalf("chat event has an invalid server timestamp: %+v", ev)
	}
	ev.Unix = nil
	if want := (testEvent{Type: "chat", Room: room, User: user, Text: message}); ev != want {
		t.Fatalf("chat = %+v, want %+v", ev, want)
	}
}

// join joins room and consumes the replay a new member receives: any history
// events, then the members event.
func join(t *testing.T, conn *websocket.Conn, room, user string) {
	t.Helper()
	send(t, conn, `{"type":"join","room":`+quote(room)+`}`)
	expectEvent(t, conn, testEvent{Type: "joined", Room: room, User: user})
	for {
		ev := readRaw(t, conn)
		if ev.Type == "members" && ev.Room == room {
			return
		}
		if ev.Type != "history" || ev.Room != room {
			t.Fatalf("event during join replay = %+v", ev)
		}
	}
}

func quote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func expectNextChat(t *testing.T, conn *websocket.Conn, room, user, message string) {
	t.Helper()
	started := time.Now().Unix()
	send(t, conn, `{"type":"chat","room":`+quote(room)+`,"text":`+quote(message)+`}`)
	expectChat(t, conn, room, user, message, started)
}

func TestDiscussionChatWithinRoom(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	since := time.Now().Unix()
	send(t, alice, `{"type":"chat","room":"general","text":"Chapter 26 is out!","user":"bob","ts":1}`)
	expectChat(t, alice, "general", "alice", "Chapter 26 is out!", since)
	expectChat(t, bob, "general", "alice", "Chapter 26 is out!", since)
	since = time.Now().Unix()
	send(t, bob, `{"type":"chat","room":"general","text":"Thanks!"}`)
	expectChat(t, bob, "general", "bob", "Thanks!", since)
	expectChat(t, alice, "general", "bob", "Thanks!", since)
}

func TestDiscussionIsolatesRooms(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	charlie := f.connect(t, "charlie")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	join(t, charlie, "other", "charlie")

	since := time.Now().Unix()
	send(t, alice, `{"type":"chat","room":"general","text":"general only"}`)
	expectChat(t, alice, "general", "alice", "general only", since)
	expectChat(t, bob, "general", "alice", "general only", since)
	expectNextChat(t, charlie, "other", "charlie", "other room marker")
	expectNextChat(t, alice, "general", "alice", "general marker")
}

func TestDiscussionRejectsChatFromNonMember(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	send(t, bob, `{"type":"chat","room":"general","text":"outside the room"}`)
	expectEvent(t, bob, testEvent{Type: "error", Message: "not a member of room general"})
	expectNextChat(t, alice, "general", "alice", "marker after rejection")
}

func TestDiscussionJoinAndLeave(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	send(t, bob, `{"type":"join","room":" general "}`)
	expectEvent(t, bob, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectNextChat(t, alice, "general", "alice", "no repeat join")
	expectChat(t, bob, "general", "alice", "no repeat join", 1)

	send(t, bob, `{"type":"leave","room":"general"}`)
	left := testEvent{Type: "left", Room: "general", User: "bob"}
	expectEvent(t, bob, left)
	expectEvent(t, alice, left)
	expectNextChat(t, alice, "general", "alice", "after leave")
	send(t, bob, `{"type":"chat","room":"general","text":"no longer a member"}`)
	expectEvent(t, bob, testEvent{Type: "error", Message: "not a member of room general"})
	send(t, bob, `{"type":"leave","room":"general"}`)
	expectEvent(t, bob, testEvent{Type: "error", Message: "not a member of room general"})
	expectNextChat(t, alice, "general", "alice", "no repeat leave")
}

func TestDiscussionDisconnectCleansUpRooms(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	charlie := f.connect(t, "charlie")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, charlie, "other", "charlie")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	join(t, bob, "other", "bob")
	expectEvent(t, charlie, testEvent{Type: "joined", Room: "other", User: "bob"})
	if err := bob.Close(); err != nil {
		t.Fatal(err)
	}
	expectEvent(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	expectEvent(t, charlie, testEvent{Type: "left", Room: "other", User: "bob"})
	expectNextChat(t, alice, "general", "alice", "general still open")
	expectNextChat(t, charlie, "other", "charlie", "other still open")
}

func TestDiscussionSameUserConnectionsAreIndependent(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	token, err := f.issueToken("alice")
	if err != nil {
		t.Fatal(err)
	}
	first := f.connectToken(t, token)
	second := f.connectToken(t, token)
	bob := f.connect(t, "bob")
	join(t, first, "general", "alice")
	send(t, second, `{"type":"chat","room":"general","text":"not joined on this connection"}`)
	expectEvent(t, second, testEvent{Type: "error", Message: "not a member of room general"})
	join(t, second, "general", "alice")
	expectEvent(t, first, testEvent{Type: "joined", Room: "general", User: "alice"})
	join(t, bob, "general", "bob")
	joined := testEvent{Type: "joined", Room: "general", User: "bob"}
	expectEvent(t, first, joined)
	expectEvent(t, second, joined)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	left := testEvent{Type: "left", Room: "general", User: "alice"}
	expectEvent(t, second, left)
	expectEvent(t, bob, left)
	since := time.Now().Unix()
	send(t, second, `{"type":"chat","room":"general","text":"second connection still joined"}`)
	expectChat(t, second, "general", "alice", "second connection still joined", since)
	expectChat(t, bob, "general", "alice", "second connection still joined", since)
	send(t, bob, `{"type":"chat","room":"general","text":"reply to the remaining connection"}`)
	expectChat(t, bob, "general", "bob", "reply to the remaining connection", since)
	expectChat(t, second, "general", "bob", "reply to the remaining connection", since)
}

func TestDiscussionRejectsMalformedMessages(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	conn := f.connect(t, "alice")
	for _, tc := range []struct{ data, message string }{
		{`{"type":`, "expected one JSON object"},
		{`null`, "expected one JSON object"},
		{`[]`, "expected one JSON object"},
		{`"join"`, "expected one JSON object"},
		{`{"type":"join","room":"general"} {}`, "expected one JSON object"},
		{`{"type":"join","room":80}`, "expected one JSON object"},
		{`{"type":"mute","room":"general"}`, "unsupported message type"},
		{`{"type":"join","room":" "}`, "invalid room name"},
		{`{"type":"join","room":"hello\nthere"}`, "invalid room name"},
		{`{"type":"join","room":` + quote(strings.Repeat("a", 65)) + `}`, "invalid room name"},
		{`{"type":"chat","room":"general","text":"  "}`, "invalid chat text"},
		{`{"type":"chat","room":"general","text":` + quote(strings.Repeat("a", 4097)) + `}`, "invalid chat text"},
	} {
		send(t, conn, tc.data)
		expectEvent(t, conn, testEvent{Type: "error", Message: tc.message})
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	expectEvent(t, conn, testEvent{Type: "error", Message: "expected a text message"})
	join(t, conn, "general", "alice")
}

func TestDiscussionClosesInvalidUTF8(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})

	send(t, bob, `{"type":"chat","room":"general","text":"`+string([]byte{0xff})+`"}`)
	if err := bob.SetReadDeadline(time.Now().Add(testWait)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bob.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseInvalidFramePayloadData) {
		t.Fatalf("read error = %v, want close code 1007", err)
	}
	expectEvent(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	expectNextChat(t, alice, "general", "alice", "after invalid text")
}

func TestDiscussionClosesOversizedMessage(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	conn := f.connect(t, "alice")
	send(t, conn, strings.Repeat("a", 32769))
	if err := conn.SetReadDeadline(time.Now().Add(testWait)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		t.Fatalf("read error = %v, want close code 1009", err)
	}
}

func TestDiscussionInstancesAreIndependent(t *testing.T) {
	first := setupDiscussion(t, defaultTiming(), nil)
	second := setupDiscussion(t, defaultTiming(), nil)
	alice := first.connect(t, "alice")
	bob := second.connect(t, "bob")
	join(t, alice, "general", "alice")
	join(t, bob, "general", "bob")
	expectNextChat(t, alice, "general", "alice", "first server")
	expectNextChat(t, bob, "general", "bob", "second server")
}

func TestDiscussionCapsRoomsPerConnection(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	for i := range 16 {
		join(t, alice, "room-"+strconv.Itoa(i), "alice")
	}
	send(t, alice, `{"type":"join","room":"room-16"}`)
	expectEvent(t, alice, testEvent{Type: "error", Message: "room limit of 16 reached"})

	// A repeat join of a room already held is still confirmed at the cap,
	// without a replay.
	send(t, alice, `{"type":"join","room":"room-0"}`)
	expectEvent(t, alice, testEvent{Type: "joined", Room: "room-0", User: "alice"})
	send(t, alice, `{"type":"leave","room":"room-0"}`)
	expectEvent(t, alice, testEvent{Type: "left", Room: "room-0", User: "alice"})
	join(t, alice, "room-16", "alice")
}
