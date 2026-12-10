package discussionclient

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDisconnectWarnsAboutQueuedOrWrittenChat(t *testing.T) {
	for _, stage := range []string{"queued", "written", "matching broadcast", "no chat"} {
		t.Run(stage, func(t *testing.T) {
			url, peers := testWire(t)
			client := New(url, "test", "alice")
			paused, resume := make(chan struct{}), make(chan struct{})
			var armed atomic.Bool
			var unpauseOnce sync.Once
			unpause := func() { unpauseOnce.Do(func() { close(resume) }) }
			c := start(t, client, func() {
				if armed.CompareAndSwap(true, false) {
					close(paused)
					<-resume
				}
			})
			t.Cleanup(unpause)
			p := takePeer(t, peers)
			await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
			ownJoin(t, c, p, "general")
			if stage == "queued" {
				armed.Store(true)
				p.send(t, response{Type: "joined", Room: "general", User: "bob"})
				receive(t, paused)
			}
			if stage != "no chat" {
				must(t, c.Send("uncertain"))
			}
			if stage == "written" || stage == "matching broadcast" {
				if msg := p.recv(t, "chat", "general"); msg.Text != "uncertain" {
					t.Fatalf("chat = %+v", msg)
				}
			}
			if stage == "matching broadcast" {
				stamp := int64(1)
				p.send(t, response{Type: "chat", Room: "general", User: "alice", Text: "uncertain", Unix: &stamp})
				await(t, c, func(s Snapshot) bool { return hasChat(s, "uncertain") })
			}
			must(t, p.conn.Close())
			unpause()

			want := stage != "no chat"
			disconnected := await(t, c, func(s Snapshot) bool { return s.State.Connection == Disconnected })
			if disconnected.State.DeliveryUncertain != want || len(disconnected.Events) != 0 {
				t.Fatalf("state after loss: %+v, want uncertainty=%t and no events", disconnected, want)
			}
			replacement := takePeer(t, peers)
			fresh := await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
			if fresh.State.DeliveryUncertain != want || fresh.State.Membership != NoRoom {
				t.Fatalf("state after reconnect: %+v", fresh.State)
			}
			ownJoin(t, c, replacement, "general")
			if c.State().DeliveryUncertain {
				t.Fatal("previous connection's warning survived joining a new membership")
			}
		})
	}
}

func TestConfirmedLeaveClearsChatRiskBeforeLaterSocketLoss(t *testing.T) {
	url, peers := testWire(t)
	c := ready(t, url, "test", "alice")
	p := takePeer(t, peers)
	ownJoin(t, c, p, "general")
	must(t, c.Send("before barrier"))
	p.recv(t, "chat", "general")
	must(t, c.Leave())
	p.recv(t, "leave", "general")
	p.recv(t, "leave", "general")
	p.send(t, response{Type: "error", Message: "not a member of room general"})
	await(t, c, func(s Snapshot) bool { return s.State.Membership == NoRoom })
	must(t, p.conn.Close())
	snap := await(t, c, func(s Snapshot) bool { return s.State.Connection == Disconnected })
	if snap.State.DeliveryUncertain || !strings.Contains(snap.State.Err, "connection closed") {
		t.Fatalf("confirmed leave followed by socket loss: %+v", snap.State)
	}
}
