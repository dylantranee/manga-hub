package transport

import (
	"fmt"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// expectHistory reads one replayed message and checks its stored timestamp.
func expectHistory(t *testing.T, conn *websocket.Conn, room, user, text string, since int64) {
	t.Helper()
	ev := readRaw(t, conn)
	if ev.Unix == nil || *ev.Unix < since || *ev.Unix > time.Now().Unix() {
		t.Fatalf("history event has an invalid timestamp: %+v", ev)
	}
	ev.Unix = nil
	if want := (testEvent{Type: "history", Room: room, User: user, Text: text}); ev != want {
		t.Fatalf("history = %+v, want %+v", ev, want)
	}
}

func expectRaw(t *testing.T, conn *websocket.Conn, want testEvent) {
	t.Helper()
	if got := readRaw(t, conn); got != want {
		t.Fatalf("event = %+v, want %+v", got, want)
	}
}

func members(room, users string) testEvent {
	return testEvent{Type: "members", Room: room, Users: users}
}

func TestDiscussionReplaysHistoryToNewMember(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	charlie := f.connect(t, "charlie")

	send(t, alice, `{"type":"join","room":"general"}`)
	expectRaw(t, alice, testEvent{Type: "joined", Room: "general", User: "alice"})
	expectRaw(t, alice, members("general", "alice"))
	started := time.Now().Unix()
	expectNextChat(t, alice, "general", "alice", "first")
	expectNextChat(t, alice, "general", "alice", "second")

	send(t, bob, `{"type":"join","room":"general"}`)
	expectRaw(t, bob, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectHistory(t, bob, "general", "alice", "first", started)
	expectHistory(t, bob, "general", "alice", "second", started)
	expectRaw(t, bob, members("general", "alice,bob"))

	// Existing members get the joined event and the new list, not the replay.
	expectRaw(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectRaw(t, alice, members("general", "alice,bob"))
	expectNextChat(t, alice, "general", "alice", "after bob joined")
	expectChat(t, bob, "general", "alice", "after bob joined", started)

	// Another room has its own, empty history and member list.
	send(t, charlie, `{"type":"join","room":"one-piece"}`)
	expectRaw(t, charlie, testEvent{Type: "joined", Room: "one-piece", User: "charlie"})
	expectRaw(t, charlie, members("one-piece", "charlie"))
}

func TestDiscussionMemberListFollowsJoinsLeavesAndDisconnects(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	join(t, alice, "general", "alice")

	// Two connections of one account appear once, and stay listed until both go.
	bob1 := f.connect(t, "bob")
	join(t, bob1, "general", "bob")
	expectRaw(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectRaw(t, alice, members("general", "alice,bob"))
	bob2 := f.connect(t, "bob")
	join(t, bob2, "general", "bob")
	expectRaw(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectRaw(t, alice, members("general", "alice,bob"))
	expectRaw(t, bob1, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectRaw(t, bob1, members("general", "alice,bob"))

	send(t, bob1, `{"type":"leave","room":"general"}`)
	expectRaw(t, bob1, testEvent{Type: "left", Room: "general", User: "bob"})
	expectRaw(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	expectRaw(t, alice, members("general", "alice,bob"))
	expectRaw(t, bob2, testEvent{Type: "left", Room: "general", User: "bob"})
	expectRaw(t, bob2, members("general", "alice,bob"))

	// The leaver gets no member list: its next event is its own chat error.
	send(t, bob1, `{"type":"chat","room":"general","text":"gone"}`)
	expectRaw(t, bob1, testEvent{Type: "error", Message: "not a member of room general"})

	if err := bob2.Close(); err != nil {
		t.Fatal(err)
	}
	expectRaw(t, alice, testEvent{Type: "left", Room: "general", User: "bob"})
	expectRaw(t, alice, members("general", "alice"))
}

func TestDiscussionHistoryKeepsLatestFifty(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	join(t, alice, "general", "alice")
	for i := range 55 {
		expectNextChat(t, alice, "general", "alice", fmt.Sprintf("message %d", i))
	}
	bob := f.connect(t, "bob")
	send(t, bob, `{"type":"join","room":"general"}`)
	expectRaw(t, bob, testEvent{Type: "joined", Room: "general", User: "bob"})
	for i := 5; i < 55; i++ {
		expectHistory(t, bob, "general", "alice", fmt.Sprintf("message %d", i), 1)
	}
	expectRaw(t, bob, members("general", "alice,bob"))
}
