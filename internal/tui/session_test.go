package tui_test

import (
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

func TestWatchSyncReportsCurrentStateOnSubscribe(t *testing.T) {
	s := tui.NewSession()
	login := s.Login("jwt-a", tui.User{ID: "u_1", Username: "alice"})
	s.SetSyncState(login.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_1"})

	got := make(chan syncclient.State, 4)
	s.WatchSync(func(st syncclient.State) { got <- st })

	first := recv(t, got, "state on subscribe")
	if first.Status != syncclient.Connected || first.SessionID != "s_1" {
		t.Fatalf("first state = %+v, want Connected s_1", first)
	}

	s.SetSyncState(login.Gen, syncclient.State{Status: syncclient.Disconnected, Err: "connection closed"})
	if next := recv(t, got, "later state"); next.Status != syncclient.Disconnected {
		t.Fatalf("next state = %+v, want Disconnected", next)
	}
}

func TestSyncStateFromReplacedLoginIsIgnored(t *testing.T) {
	s := tui.NewSession()
	first := s.Login("jwt-a", tui.User{ID: "u_1", Username: "alice"})
	s.SetSyncState(first.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_1"})
	s.Logout()
	second := s.Login("jwt-b", tui.User{ID: "u_2", Username: "bob"})
	s.SetSyncState(second.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_2"})

	// The first client stops late and reports its disconnect.
	s.SetSyncState(first.Gen, syncclient.State{Status: syncclient.Disconnected})

	if got := s.SyncState(); got.Status != syncclient.Connected || got.SessionID != "s_2" {
		t.Fatalf("SyncState = %+v, want Connected s_2", got)
	}
	if got := s.SessionID(); got != "s_2" {
		t.Fatalf("SessionID = %q, want s_2", got)
	}
}

func TestLogoutClearsSessionAndSyncState(t *testing.T) {
	s := tui.NewSession()
	login := s.Login("jwt-a", tui.User{ID: "u_1", Username: "alice"})
	s.SetSyncState(login.Gen, syncclient.State{Status: syncclient.Connected, SessionID: "s_1"})

	s.Logout()

	if s.LoggedIn() || s.Token() != "" || s.User() != (tui.User{}) {
		t.Fatalf("after Logout: logged in %v, token %q, user %+v", s.LoggedIn(), s.Token(), s.User())
	}
	if got := s.SyncState(); got != (syncclient.State{}) {
		t.Fatalf("SyncState after Logout = %+v, want zero (disconnected)", got)
	}
}

func TestLoginAndLogoutHooksRunInOrderOffTheCaller(t *testing.T) {
	s := tui.NewSession()
	events := make(chan string, 8)
	block := make(chan struct{})
	s.OnLogin(func(l tui.LoginEvent) {
		<-block // a slow hook must not block Login's caller (the UI goroutine)
		events <- "login " + l.Token + " " + l.User.Username
	})
	s.OnLogout(func() { events <- "logout" })

	s.Login("jwt-a", tui.User{ID: "u_1", Username: "alice"})
	s.Logout()
	s.Logout() // already logged out: no second hook
	s.Login("jwt-b", tui.User{ID: "u_2", Username: "bob"})
	close(block)

	for _, want := range []string{"login jwt-a alice", "logout", "login jwt-b bob"} {
		if got := recv(t, events, want); got != want {
			t.Fatalf("hook = %q, want %q", got, want)
		}
	}
	select {
	case extra := <-events:
		t.Fatalf("unexpected extra hook %q", extra)
	case <-time.After(100 * time.Millisecond):
	}
}
