package discussionclient

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestK03JoinShowsHistoryAndLiveMembers(t *testing.T) {
	url, tokens := k03(t)
	alice := ready(t, url, signed(t, tokens, "alice"), "alice")
	join(t, alice, "general")
	must(t, alice.Send("said before bob"))
	await(t, alice, func(s Snapshot) bool { return hasChat(s, "said before bob") })

	bob := ready(t, url, signed(t, tokens, "bob"), "bob")
	join(t, bob, "general")
	snap := await(t, bob, func(s Snapshot) bool { return len(s.Events) == 2 && len(s.Members) == 2 })
	events := snap.Events
	if events[1].Unix == 0 {
		t.Fatalf("history has no timestamp: %+v", events[1])
	}
	events[1].Unix = 0
	want := []Event{
		{Type: "joined", Room: "general", User: "bob"},
		{Type: "history", Room: "general", User: "alice", Text: "said before bob"},
	}
	if !reflect.DeepEqual(events, want) || !reflect.DeepEqual(snap.Members, []string{"alice", "bob"}) {
		t.Fatalf("events = %+v, members = %v", events, snap.Members)
	}

	// The list follows the room: alice sees bob arrive and leave.
	await(t, alice, func(s Snapshot) bool { return reflect.DeepEqual(s.Members, []string{"alice", "bob"}) })
	must(t, bob.Leave())
	await(t, alice, func(s Snapshot) bool { return reflect.DeepEqual(s.Members, []string{"alice"}) })
	if left := await(t, bob, func(s Snapshot) bool { return s.State.Membership == NoRoom }); left.Members != nil {
		t.Fatalf("members kept after leaving: %v", left.Members)
	}
}

func TestMalformedMembersOrHistoryDropsTheSocket(t *testing.T) {
	for name, raw := range map[string]string{
		"members without users":   `{"type":"members","room":"general"}`,
		"members with empty name": `{"type":"members","room":"general","users":[""]}`,
		"history without time":    `{"type":"history","room":"general","user":"bob","text":"hi"}`,
	} {
		t.Run(name, func(t *testing.T) {
			url, peers := testWire(t)
			c := start(t, New(url, "test", "alice"), nil)
			p := takePeer(t, peers)
			await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
			ownJoin(t, c, p, "general")
			p.send(t, json.RawMessage(raw))
			await(t, c, func(s Snapshot) bool { return s.State.Connection == Disconnected })
		})
	}
}

func TestUnreachableServerShowsPlainMessage(t *testing.T) {
	// Nothing listens on port 1 of the loopback address.
	c := start(t, New("ws://127.0.0.1:1/ws", "test", "alice"), nil)
	snap := await(t, c, func(s Snapshot) bool { return s.State.Connection == Disconnected })
	if snap.State.Err != "Can't reach the server." || !snap.State.Retry {
		t.Fatalf("state = %+v", snap.State)
	}
}

func TestChatValidationMessagesAreSentences(t *testing.T) {
	url, tokens := k03(t)
	c := ready(t, url, signed(t, tokens, "alice"), "alice")
	join(t, c, "general")
	for text, want := range map[string]string{
		"   ":                     "Type a message first.",
		strings.Repeat("a", 4097): "Message is too long.",
		"\xff":                    "Message contains invalid text.",
	} {
		if err := c.Send(text); err == nil || err.Error() != want || !errors.Is(err, ErrChat) {
			t.Errorf("Send(%q) = %v, want %q", text, err, want)
		}
	}
}
