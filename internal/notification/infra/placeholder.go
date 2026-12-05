// PLACEHOLDER: replace with the UDP implementation (owner Khoi Nguyen).
// See docs/CONTRACTS.md, "UDP notifications".

package infra

import (
	"context"
	"log/slog"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
)

// LogNotifier satisfies catalogdomain.ChapterNotifier by logging the event.
// It exists so the release endpoint works before the UDP notifier lands.
type LogNotifier struct {
	log *slog.Logger
}

var _ catalogdomain.ChapterNotifier = (*LogNotifier)(nil)

// NewLogNotifier returns the placeholder notifier.
func NewLogNotifier(log *slog.Logger) *LogNotifier { return &LogNotifier{log: log} }

// NotifyChapterReleased logs instead of sending UDP datagrams.
func (n *LogNotifier) NotifyChapterReleased(_ context.Context, ev catalogdomain.ChapterReleased) error {
	n.log.Info("new_chapter (placeholder, no UDP sent)", "manga_id", ev.MangaID, "title", ev.Title, "chapter", ev.TotalChapters)
	return nil
}
