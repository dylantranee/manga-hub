package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/discussion/app"
	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type inbox struct {
	mu     sync.Mutex
	events []domain.Event
}

func (b *inbox) TrySend(ev domain.Event) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, ev)
	return true
}

func (b *inbox) Stop() {}

// take returns and clears the events received so far.
func (b *inbox) take() []domain.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.events
	b.events = nil
	return out
}

// memoryStore is an in-process MessageStore that can be told to fail.
type memoryStore struct {
	mu       sync.Mutex
	messages []domain.Message
	failRead bool
}

func (s *memoryStore) Append(_ context.Context, m domain.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, m)
	return nil
}

func (s *memoryStore) Recent(_ context.Context, room string, limit int) ([]domain.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failRead {
		return nil, errors.New("disk unavailable")
	}
	var out []domain.Message
	for _, m := range s.messages {
		if m.Room == room {
			out = append(out, m)
		}
	}
	return out[max(0, len(out)-limit):], nil
}

func connect(hub *app.Hub, id domain.ConnectionID, user string) *inbox {
	b := &inbox{}
	hub.Connect(domain.Participant{ID: id, UserID: "id_" + user, Username: user}, b)
	return b
}

func expect(t *testing.T, b *inbox, want ...domain.Event) {
	t.Helper()
	if got := b.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v\nwant %+v", got, want)
	}
}

func TestHubStampsChatWithItsClock(t *testing.T) {
	at := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	hub := app.NewHub(quiet, func() time.Time { return at }, nil)
	alice := connect(hub, 1, "alice")
	hub.Join(1, "general")
	hub.Chat(1, "general", "hello")
	expect(t, alice,
		domain.Event{Type: domain.EventJoined, Room: "general", User: "alice"},
		domain.Event{Type: domain.EventMembers, Room: "general", Users: []string{"alice"}},
		domain.Event{Type: domain.EventChat, Room: "general", User: "alice", Text: "hello", At: at},
	)
}

func TestHubHistoryOutlivesTheHubThroughItsStore(t *testing.T) {
	at := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	clock := func() time.Time { return at }
	store := &memoryStore{}
	first := app.NewHub(quiet, clock, store)
	connect(first, 1, "alice")
	first.Join(1, "general")
	first.Chat(1, "general", "before restart")

	want := []domain.Message{{Room: "general", UserID: "id_alice", Username: "alice", Text: "before restart", At: at}}
	if !reflect.DeepEqual(store.messages, want) {
		t.Fatalf("stored = %+v, want %+v", store.messages, want)
	}

	second := app.NewHub(quiet, clock, store)
	bob := connect(second, 1, "bob")
	second.Join(1, "general")
	expect(t, bob,
		domain.Event{Type: domain.EventJoined, Room: "general", User: "bob"},
		domain.Event{Type: domain.EventHistory, Room: "general", User: "alice", Text: "before restart", At: at},
		domain.Event{Type: domain.EventMembers, Room: "general", Users: []string{"bob"}},
	)
}

func TestHubRetriesHistoryAfterAStoreReadFailure(t *testing.T) {
	at := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	store := &memoryStore{
		messages: []domain.Message{{Room: "general", UserID: "id_alice", Username: "alice", Text: "stored", At: at}},
		failRead: true,
	}
	hub := app.NewHub(quiet, func() time.Time { return at }, store)
	bob := connect(hub, 1, "bob")
	hub.Join(1, "general")
	expect(t, bob,
		domain.Event{Type: domain.EventJoined, Room: "general", User: "bob"},
		domain.Event{Type: domain.EventMembers, Room: "general", Users: []string{"bob"}},
	)

	store.mu.Lock()
	store.failRead = false
	store.mu.Unlock()
	charlie := connect(hub, 2, "charlie")
	hub.Join(2, "general")
	expect(t, charlie,
		domain.Event{Type: domain.EventJoined, Room: "general", User: "charlie"},
		domain.Event{Type: domain.EventHistory, Room: "general", User: "alice", Text: "stored", At: at},
		domain.Event{Type: domain.EventMembers, Room: "general", Users: []string{"bob", "charlie"}},
	)
}
