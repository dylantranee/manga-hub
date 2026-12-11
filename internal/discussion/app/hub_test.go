package app_test

import (
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/discussion/app"
	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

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

func (b *inbox) received() []domain.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]domain.Event(nil), b.events...)
}

func TestHubStampsChatWithItsClock(t *testing.T) {
	at := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	hub := app.NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return at })
	alice := &inbox{}
	hub.Connect(domain.Participant{ID: 1, UserID: "id_alice", Username: "alice"}, alice)
	hub.Join(1, "general")
	hub.Chat(1, "general", "hello")

	want := []domain.Event{
		{Type: domain.EventJoined, Room: "general", User: "alice"},
		{Type: domain.EventChat, Room: "general", User: "alice", Text: "hello", At: at},
	}
	got := alice.received()
	if len(got) != len(want) {
		t.Fatalf("got %d events %+v, want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
