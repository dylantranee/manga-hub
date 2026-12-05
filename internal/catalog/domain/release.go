package domain

import "context"

// ChapterReleased is raised after the catalog has accepted a new chapter count.
type ChapterReleased struct {
	MangaID       string
	Title         string
	TotalChapters int
}

// ChapterNotifier tells subscribed clients about a release. Implemented by
// internal/notification (UDP, best-effort). Called only after UpdateChapters
// succeeds; its error never undoes or fails the release.
type ChapterNotifier interface {
	NotifyChapterReleased(ctx context.Context, ev ChapterReleased) error
}
