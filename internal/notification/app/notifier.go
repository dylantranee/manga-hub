package app

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"time"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/notification/domain"
)

// NotificationTime caps the time a chapter release spends notifying
// subscribers, so a slow network never holds up the release request.
const NotificationTime = 500 * time.Millisecond

// Sender delivers one notification to one address. The transport implements
// it. A failure at that address alone is the sender's to log and must return
// nil; a non-nil error (cancellation, deadline, closed socket) stops the
// broadcast.
type Sender interface {
	Send(ctx context.Context, addr netip.AddrPort, n domain.NewChapter) error
}

// Notifier sends new_chapter to every subscribed address after a release.
type Notifier struct {
	subs   *domain.Registry
	sender Sender
	log    *slog.Logger
}

var _ catalogdomain.ChapterNotifier = (*Notifier)(nil)

// NewNotifier wires the use case to the subscriptions and the sender.
func NewNotifier(subs *domain.Registry, sender Sender, log *slog.Logger) *Notifier {
	return &Notifier{subs: subs, sender: sender, log: log}
}

// NotifyChapterReleased sends new_chapter to a snapshot of the subscribed
// addresses, best-effort: a failed send to one address is skipped. The
// caller's context and NotificationTime can end the broadcast early; the
// skipped addresses are logged and the release still succeeds.
func (n *Notifier) NotifyChapterReleased(ctx context.Context, ev catalogdomain.ChapterReleased) error {
	ctx, cancel := context.WithTimeout(ctx, NotificationTime)
	defer cancel()

	// An unsubscribe affects later snapshots; this broadcast may still reach
	// that address.
	targets := n.subs.Addresses()
	msg := domain.NewChapter{MangaID: ev.MangaID, Title: ev.Title, Chapter: ev.TotalChapters}
	for i, addr := range targets {
		stage := "before_send"
		err := ctx.Err()
		if err == nil {
			stage = "writer_permit"
			err = n.sender.Send(ctx, addr, msg)
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				n.log.Warn("udp notification broadcast deadline exceeded",
					"manga_id", ev.MangaID, "skipped", len(targets)-i, "stage", stage)
			}
			break
		}
	}
	return nil
}
