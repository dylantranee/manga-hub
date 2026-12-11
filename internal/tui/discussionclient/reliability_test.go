package discussionclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type relayStep struct {
	release chan bool // true forwards the K03 reply; false substitutes a test marker
	message response
}

// relayK03 forwards events unchanged while allowing a test to pause the first
// leave before K03 and the private second-leave reply after K03.
func relayK03(t *testing.T, upstream string, released, earlyJoin *atomic.Bool) (string, <-chan chan struct{}, <-chan relayStep, <-chan response) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	startLeave := make(chan chan struct{}, 1)
	barriers := make(chan relayStep, 1)
	events := make(chan response, 32)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, res, err := websocket.DefaultDialer.DialContext(ctx, upstream, http.Header{
			"Authorization": r.Header.Values("Authorization"),
		})
		if res != nil {
			res.Body.Close()
		}
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer remote.Close()
		local, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer local.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer remote.Close()
			count := 0
			for {
				kind, data, err := local.ReadMessage()
				if err != nil {
					return
				}
				var req request
				if json.Unmarshal(data, &req) != nil {
					return
				}
				if req.Type == "join" && count != 0 && !released.Load() {
					earlyJoin.Store(true)
				}
				if req.Type == "leave" {
					count++
					if count == 1 {
						release := make(chan struct{})
						select {
						case startLeave <- release:
						case <-ctx.Done():
							return
						}
						select {
						case <-release:
						case <-ctx.Done():
							return
						}
					}
				}
				if remote.WriteMessage(kind, data) != nil {
					return
				}
			}
		}()
		defer func() {
			local.Close()
			<-done
		}()
		for {
			kind, data, err := remote.ReadMessage()
			if err != nil {
				return
			}
			var msg response
			if json.Unmarshal(data, &msg) != nil {
				return
			}
			if msg.Type == "error" && strings.HasPrefix(msg.Message, "not a member of room ") {
				release := make(chan bool, 1)
				select {
				case barriers <- relayStep{release: release, message: msg}:
				case <-ctx.Done():
					return
				}
				select {
				case forward := <-release:
					if !forward {
						data = []byte(`{"type":"error","message":"test marker without leave confirmation"}`)
					} else {
						released.Store(true)
					}
				case <-ctx.Done():
					return
				}
			}
			if err := local.WriteMessage(kind, data); err != nil {
				return
			}
			select {
			case events <- msg:
			case <-ctx.Done():
				return
			}
		}
	}))
	t.Cleanup(func() {
		cancel()
		server.Close()
	})
	return "ws" + strings.TrimPrefix(server.URL, "http"), startLeave, barriers, events
}

func TestK03BarrierWithSameJWTAndQueuedEvents(t *testing.T) {
	for _, name := range []string{"switch", "rejoin", "withheld"} {
		t.Run(name, func(t *testing.T) {
			upstream, tokens := k03(t)
			var released, earlyJoin, leaving, earlyTransition atomic.Bool
			relayed, startLeave, barriers, events := relayK03(t, upstream, &released, &earlyJoin)
			token := signed(t, tokens, "alice")
			client := New(relayed, token, "alice")
			first := start(t, client, func() {
				state := client.State()
				if leaving.Load() && !released.Load() && state.Connection == Connected &&
					state.Membership != Leaving {
					earlyTransition.Store(true)
				}
			})
			await(t, first, func(s Snapshot) bool { return s.State.Connection == Connected })
			second := ready(t, upstream, token, "alice")
			join(t, first, "general")
			join(t, second, "general")
			if name != "rejoin" {
				must(t, first.Join("one-piece"))
			} else {
				must(t, first.Leave())
			}
			leaving.Store(true)
			allowFirst := receive(t, startLeave)
			// The first client's leave is still held, so the only possible
			// source of this real K03 left event is the other identical JWT.
			must(t, second.Send("queued before leaving"))
			must(t, second.Leave())
			sawChat := false
			for {
				ev := receive(t, events)
				if ev.Type == "chat" && ev.Text == "queued before leaving" {
					sawChat = true
				}
				if ev.Type == "left" && ev.User == "alice" {
					break
				}
			}
			if !sawChat {
				t.Fatal("relay did not forward the earlier chat before same-user left")
			}
			if first.State().Membership != Leaving {
				t.Fatalf("same-user left confirmed departure: %+v", first.State())
			}
			close(allowFirst)
			barrier := receive(t, barriers)
			if barrier.message.Message != "not a member of room general" || first.State().Membership != Leaving {
				t.Fatalf("unexpected private reply or premature transition: %+v %+v", barrier.message, first.State())
			}
			if name == "withheld" {
				// This marker reaches the coordinator after both left events
				// and the queued chat, but the real confirmation never does.
				barrier.release <- false
				await(t, first, func(s Snapshot) bool {
					return s.State.Connection == Disconnected &&
						s.State.Err == "Discussion connection closed: room change was not confirmed: test marker without leave confirmation"
				})
				if earlyTransition.Load() || earlyJoin.Load() {
					t.Fatal("client changed rooms before receiving the private confirmation")
				}
				return
			}
			barrier.release <- true

			target := "one-piece"
			if name == "rejoin" {
				await(t, first, func(s Snapshot) bool { return s.State.Membership == NoRoom })
				target = "general"
				must(t, first.Join(target))
			}
			snap := await(t, first, func(s Snapshot) bool { return s.State.Membership == Joined && s.State.Room == target })
			// Only the new membership's joined and its server replay may follow;
			// no live event from the old membership.
			if len(snap.Events) == 0 || snap.Events[0].Type != "joined" || snap.State.Err != "" {
				t.Fatalf("room after confirmed transition: %+v", snap)
			}
			for _, ev := range snap.Events[1:] {
				if ev.Type != "history" && ev.Type != "members" {
					t.Fatalf("room after confirmed transition: %+v", snap)
				}
			}
			if earlyTransition.Load() || earlyJoin.Load() {
				t.Fatal("client changed rooms before the relay released the private confirmation")
			}
		})
	}
}

func TestServerPingAndInboundQueueExhaustion(t *testing.T) {
	url, peers := testWire(t)
	client := New(url, "test", "alice")
	client.timing.minBackoff = 2 * time.Second
	block, unblock := make(chan struct{}), make(chan struct{})
	armed := make(chan struct{}, 1)
	c := start(t, client, func() {
		select {
		case <-armed:
			close(block)
			<-unblock
		default:
		}
	})
	t.Cleanup(func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	})
	p := takePeer(t, peers)
	await(t, c, func(s Snapshot) bool { return s.State.Connection == Connected })
	ownJoin(t, c, p, "general")
	armed <- struct{}{}
	p.send(t, response{Type: "joined", Room: "general", User: "bob"})
	receive(t, block)
	// The reader handles Ping while the actor is blocked in its callback.
	pong := make(chan string, 1)
	p.conn.SetPongHandler(func(data string) error {
		pong <- data
		return nil
	})
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		_, _, _ = p.conn.ReadMessage()
	}()
	must(t, p.conn.WriteControl(websocket.PingMessage, []byte("alive"), time.Now().Add(waitTime)))
	if got := receive(t, pong); got != "alive" {
		t.Fatalf("pong = %q", got)
	}
	for range 257 {
		p.send(t, response{Type: "joined", Room: "general", User: "bob"})
	}
	receive(t, peerDone)
	close(unblock)
	snap := await(t, c, func(s Snapshot) bool { return s.State.Connection == Disconnected })
	if snap.State.Membership != NoRoom || len(snap.Events) != 0 || !strings.Contains(snap.State.Err, "queue is full") {
		t.Fatalf("queue overflow did not invalidate socket: %+v", snap)
	}
}
