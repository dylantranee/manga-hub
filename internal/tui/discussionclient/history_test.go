package discussionclient

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestK03JoinShowsHistoryThenMembers(t *testing.T) {
	url, tokens := k03(t)
	alice := ready(t, url, signed(t, tokens, "alice"), "alice")
	join(t, alice, "general")
	must(t, alice.Send("said before bob"))
	await(t, alice, func(s Snapshot) bool { return hasChat(s, "said before bob") })

	bob := ready(t, url, signed(t, tokens, "bob"), "bob")
	join(t, bob, "general")
	snap := await(t, bob, func(s Snapshot) bool { return len(s.Events) == 3 })
	events := snap.Events
	if events[1].Unix == 0 {
		t.Fatalf("history has no timestamp: %+v", events[1])
	}
	events[1].Unix = 0
	want := []Event{
		{Type: "joined", Room: "general", User: "bob"},
		{Type: "history", Room: "general", User: "alice", Text: "said before bob"},
		{Type: "members", Room: "general", Users: []string{"alice"}},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %+v\nwant %+v", events, want)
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
