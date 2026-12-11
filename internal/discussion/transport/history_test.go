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
	ev := readEvent(t, conn)
	if ev.Unix == nil || *ev.Unix < since || *ev.Unix > time.Now().Unix() {
		t.Fatalf("history event has an invalid timestamp: %+v", ev)
	}
	ev.Unix = nil
	if want := (testEvent{Type: "history", Room: room, User: user, Text: text}); ev != want {
		t.Fatalf("history = %+v, want %+v", ev, want)
	}
}

func TestDiscussionReplaysHistoryAndMembersToNewMember(t *testing.T) {
	f := setupDiscussion(t, defaultTiming(), nil)
	alice := f.connect(t, "alice")
	bob := f.connect(t, "bob")
	charlie := f.connect(t, "charlie")

	send(t, alice, `{"type":"join","room":"general"}`)
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "alice"})
	expectEvent(t, alice, testEvent{Type: "members", Room: "general", Users: ""})
	started := time.Now().Unix()
	expectNextChat(t, alice, "general", "alice", "first")
	expectNextChat(t, alice, "general", "alice", "second")

	send(t, bob, `{"type":"join","room":"general"}`)
	expectEvent(t, bob, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectHistory(t, bob, "general", "alice", "first", started)
	expectHistory(t, bob, "general", "alice", "second", started)
	expectEvent(t, bob, testEvent{Type: "members", Room: "general", Users: "alice"})

	// Existing members get only the joined event, not the replay.
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "bob"})
	expectNextChat(t, alice, "general", "alice", "after bob joined")
	expectChat(t, bob, "general", "alice", "after bob joined", started)

	// Another room has its own, empty history.
	send(t, charlie, `{"type":"join","room":"one-piece"}`)
	expectEvent(t, charlie, testEvent{Type: "joined", Room: "one-piece", User: "charlie"})
	expectEvent(t, charlie, testEvent{Type: "members", Room: "one-piece", Users: ""})

	// Members are distinct, sorted usernames of the other connections.
	alice2 := f.connect(t, "alice")
	join(t, charlie, "general", "charlie")
	expectEvent(t, alice, testEvent{Type: "joined", Room: "general", User: "charlie"})
	expectEvent(t, bob, testEvent{Type: "joined", Room: "general", User: "charlie"})
	send(t, alice2, `{"type":"join","room":"general"}`)
	expectEvent(t, alice2, testEvent{Type: "joined", Room: "general", User: "alice"})
	for _, text := range []string{"first", "second", "after bob joined"} {
		expectHistory(t, alice2, "general", "alice", text, started)
	}
	expectEvent(t, alice2, testEvent{Type: "members", Room: "general", Users: "alice,bob,charlie"})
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
	expectEvent(t, bob, testEvent{Type: "joined", Room: "general", User: "bob"})
	for i := 5; i < 55; i++ {
		expectHistory(t, bob, "general", "alice", fmt.Sprintf("message %d", i), 1)
	}
	expectEvent(t, bob, testEvent{Type: "members", Room: "general", Users: "alice"})
}
