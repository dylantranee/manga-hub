package notificationclient_test

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
)

const (
	wait   = 4 * time.Second
	alert  = `{"type":"new_chapter","manga_id":"one-piece","title":"One Piece","chapter":1101}`
	subAck = `{"type":"subscribed"}`
	unAck  = `{"type":"unsubscribed"}`
)

// fixture runs the real client against a loopback peer controlled by the test.
type fixture struct {
	peer   *net.UDPConn
	client *notificationclient.Client
	token  string
	cancel context.CancelFunc
	done   chan struct{}
	states chan notificationclient.State
	events chan notificationclient.Event
}

func start(t *testing.T) *fixture {
	t.Helper()
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	peer, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	tokens := identityinfra.NewTokenService([]byte("udp-client-test-key"), time.Hour)
	token, err := tokens.Issue(identitydomain.Claims{UserID: "alice", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	f := &fixture{
		peer:   peer,
		client: notificationclient.New(peer.LocalAddr().String(), token),
		token:  token,
		cancel: cancel,
		done:   make(chan struct{}),
		states: make(chan notificationclient.State, 16),
		events: make(chan notificationclient.Event, 16),
	}
	f.client.OnState = func() { f.states <- f.client.State() }
	f.client.OnEvent = func(ev notificationclient.Event) { f.events <- ev }
	guard := &tui.Guard{}
	guard.Go(func() {
		defer close(f.done)
		f.client.Run(ctx, guard.Go)
	})
	t.Cleanup(func() {
		cancel()
		f.waitDone(t)
	})
	return f
}

func (f *fixture) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-f.done:
	case <-time.After(wait):
		t.Error("UDP client did not stop")
	}
}

func (f *fixture) expectRequest(t *testing.T, action string) *net.UDPAddr {
	t.Helper()
	if err := f.peer.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	var buf [2048]byte
	n, from, err := f.peer.ReadFromUDP(buf[:])
	if err != nil {
		t.Fatalf("read %s request: %v", action, err)
	}
	var got map[string]string
	if json.Unmarshal(buf[:n], &got) != nil || len(got) != 2 || got["type"] != action || got["token"] != f.token {
		t.Fatalf("unexpected %s request", action)
	}
	return from
}

func (f *fixture) send(t *testing.T, addr *net.UDPAddr, data string) {
	t.Helper()
	if err := f.peer.SetWriteDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.peer.WriteToUDP([]byte(data), addr); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) expectState(t *testing.T, status notificationclient.Status) notificationclient.State {
	t.Helper()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		select {
		case got := <-f.states:
			if got.Status == status {
				return got
			}
		case <-deadline.C:
			t.Fatalf("want UDP status %v, got %+v", status, f.client.State())
		}
	}
}

func (f *fixture) expectQuiet(t *testing.T) {
	t.Helper()
	select {
	case ev := <-f.events:
		t.Fatalf("unexpected chapter event %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestUDPClientAcknowledgesSubscriptionAndFiltersEvents(t *testing.T) {
	f := start(t)
	if f.client.State().Status != notificationclient.Unsubscribed || !f.client.Subscribe() {
		t.Fatal("initial subscription request was not accepted")
	}
	from := f.expectRequest(t, "subscribe")
	if f.client.Subscribe() || f.client.Unsubscribe() {
		t.Fatal("additional request accepted while subscribe was pending")
	}
	f.send(t, from, unAck)
	f.send(t, from, alert)
	f.expectQuiet(t)
	if f.client.State().Status != notificationclient.Subscribing {
		t.Fatal("unexpected reply completed subscribe")
	}
	f.send(t, from, subAck)
	state := f.expectState(t, notificationclient.Subscribed)

	f.send(t, from, alert+" {}")
	f.send(t, from, `{"type":"new_chapter","manga_id":"one-piece","chapter":0}`)
	f.send(t, from, alert)
	select {
	case got := <-f.events:
		want := notificationclient.Event{MangaID: "one-piece", Title: "One Piece", Chapter: 1101, Revision: state.Revision}
		if got != want {
			t.Fatalf("chapter event = %+v, want %+v", got, want)
		}
	case <-time.After(wait):
		t.Fatal("no chapter event after subscription ACK")
	}

	if !f.client.Unsubscribe() {
		t.Fatal("unsubscribe was not accepted")
	}
	if got := f.expectRequest(t, "unsubscribe"); got.AddrPort() != from.AddrPort() {
		t.Fatal("unsubscribe changed the source address")
	}
	f.send(t, from, alert)
	f.send(t, from, unAck)
	f.expectState(t, notificationclient.Unsubscribed)
	f.send(t, from, alert)
	f.expectQuiet(t)
	if f.client.Unsubscribe() {
		t.Fatal("duplicate unsubscribe accepted")
	}
}

func TestUDPClientCanRetryAfterLostAcknowledgement(t *testing.T) {
	f := start(t)
	if !f.client.Subscribe() {
		t.Fatal("subscribe was not accepted")
	}
	from := f.expectRequest(t, "subscribe")
	state := f.expectState(t, notificationclient.Unconfirmed)
	if state.Err != "No UDP acknowledgement. Press S or U to try again." {
		t.Fatalf("unexpected timeout feedback %q", state.Err)
	}
	if !f.client.Subscribe() {
		t.Fatal("manual retry was not accepted")
	}
	if got := f.expectRequest(t, "subscribe"); got.AddrPort() != from.AddrPort() {
		t.Fatal("retry changed the source address")
	}
	f.send(t, from, subAck)
	f.expectState(t, notificationclient.Subscribed)
}

func TestUDPClientIgnoresLateAcknowledgementOutsideRequest(t *testing.T) {
	f := start(t)
	if !f.client.Subscribe() {
		t.Fatal("subscribe was not accepted")
	}
	from := f.expectRequest(t, "subscribe")
	state := f.expectState(t, notificationclient.Unconfirmed)
	f.send(t, from, subAck)
	if f.client.State().Status != notificationclient.Unconfirmed {
		t.Fatal("late acknowledgement changed the status")
	}
	// The ACK was late, but the server did register the address: its alerts
	// are shown rather than silently dropped.
	f.send(t, from, alert)
	select {
	case got := <-f.events:
		want := notificationclient.Event{MangaID: "one-piece", Title: "One Piece", Chapter: 1101, Revision: state.Revision}
		if got != want {
			t.Fatalf("chapter event = %+v, want %+v", got, want)
		}
	case <-time.After(wait):
		t.Fatal("alert dropped while the subscription was unconfirmed")
	}
	if !f.client.Unsubscribe() {
		t.Fatal("unsubscribe after unconfirmed subscribe was not accepted")
	}
	if got := f.expectRequest(t, "unsubscribe"); got.AddrPort() != from.AddrPort() {
		t.Fatal("unsubscribe changed the source address")
	}
	f.send(t, from, unAck)
	f.expectState(t, notificationclient.Unsubscribed)
}

func TestUDPClientReportsRejectedToken(t *testing.T) {
	f := start(t)
	if !f.client.Subscribe() {
		t.Fatal("subscribe was not accepted")
	}
	from := f.expectRequest(t, "subscribe")
	f.send(t, from, `{"type":"error","message":"invalid token"}`)
	if state := f.expectState(t, notificationclient.Unconfirmed); state.Err != "UDP token rejected. Log in again." {
		t.Fatalf("unexpected authentication feedback %q", state.Err)
	}
}

// TestUDPClientCancelsPendingSubscription checks cleanup with no subscribe ACK.
func TestUDPClientCancelsPendingSubscription(t *testing.T) {
	f := start(t)
	if !f.client.Subscribe() {
		t.Fatal("subscribe was not accepted")
	}
	from := f.expectRequest(t, "subscribe")
	f.cancel()
	if got := f.expectRequest(t, "unsubscribe"); got.AddrPort() != from.AddrPort() {
		t.Fatal("cleanup changed the source address")
	}
	f.waitDone(t)
	if f.client.State().Status != notificationclient.Inactive {
		t.Fatal("client stayed active after cancellation")
	}
}
