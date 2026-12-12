package infra_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/discussion/domain"
	"github.com/dylantranee/manga-hub/internal/discussion/infra"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
)

func TestMessageStoreReturnsLatestPerRoomOldestFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backend.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := infra.Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := infra.NewMessageStore(db)
	base := time.Date(2026, 12, 11, 9, 30, 0, 123e6, time.UTC)
	msg := func(room, text string, minute int) domain.Message {
		return domain.Message{Room: room, UserID: "id_alice", Username: "alice", Text: text, At: base.Add(time.Duration(minute) * time.Minute)}
	}
	for _, m := range []domain.Message{
		msg("general", "one", 0), msg("one-piece", "elsewhere", 1),
		msg("general", "two", 2), msg("general", "three", 3),
	} {
		if err := store.Append(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	got, err := store.Recent(ctx, "general", 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Message{msg("general", "two", 2), msg("general", "three", 3)}
	if len(got) != len(want) {
		t.Fatalf("recent = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Room != want[i].Room || got[i].Username != want[i].Username || got[i].UserID != want[i].UserID ||
			got[i].Text != want[i].Text || !got[i].At.Equal(want[i].At) {
			t.Fatalf("recent[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Migrate is idempotent and the rows survive reopening the file.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := infra.Migrate(db); err != nil {
		t.Fatal(err)
	}
	empty, err := infra.NewMessageStore(db).Recent(ctx, "nobody-here", 50)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty room = %+v, %v", empty, err)
	}
	again, err := infra.NewMessageStore(db).Recent(ctx, "general", 50)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range again {
		texts = append(texts, m.Text)
	}
	if !reflect.DeepEqual(texts, []string{"one", "two", "three"}) {
		t.Fatalf("after reopen = %v", texts)
	}
}
