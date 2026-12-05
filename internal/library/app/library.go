package app

import (
	"context"
	"errors"
	"log/slog"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	"github.com/dylantranee/manga-hub/internal/library/domain"
)

// EntryView is a library entry with the catalog fields a client shows next to it.
type EntryView struct {
	domain.Entry
	Title         string
	TotalChapters int
}

// Library holds the library use cases. The catalog port confirms that a manga
// exists and supplies its title and chapter count; catalog errors
// (catalogdomain.ErrNotFound, ErrUnavailable) are returned unchanged.
type Library struct {
	repo      domain.Repository
	catalog   catalogdomain.Catalog
	publisher domain.ProgressPublisher
	log       *slog.Logger
}

// NewLibrary wires the use cases.
func NewLibrary(repo domain.Repository, catalog catalogdomain.Catalog, publisher domain.ProgressPublisher, log *slog.Logger) *Library {
	return &Library{repo: repo, catalog: catalog, publisher: publisher, log: log}
}

// Add puts mangaID in userID's library at chapter 0, version 1. An empty
// status means plan-to-read. The manga must exist in the catalog; the entry
// stores the catalog's ID for it.
func (uc *Library) Add(ctx context.Context, userID, mangaID string, status domain.Status) (EntryView, error) {
	if status == "" {
		status = domain.StatusPlanToRead
	}
	if !status.Valid() {
		return EntryView{}, domain.ErrInvalidStatus
	}
	m, err := uc.catalog.GetManga(ctx, mangaID)
	if err != nil {
		return EntryView{}, err
	}
	e, err := uc.repo.Add(ctx, domain.Entry{UserID: userID, MangaID: m.ID, Status: status})
	if err != nil {
		return EntryView{}, err
	}
	return view(e, m), nil
}

// List returns userID's entries with their titles and chapter counts. It looks
// each entry up in the catalog (libraries are small), so it fails with the
// catalog's error when the catalog is unavailable rather than return entries
// without the fields the client needs. An entry whose manga the catalog no
// longer has is still listed, with an empty title and 0 chapters, and logged.
func (uc *Library) List(ctx context.Context, userID string) ([]EntryView, error) {
	entries, err := uc.repo.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]EntryView, 0, len(entries))
	for _, e := range entries {
		m, err := uc.catalog.GetManga(ctx, e.MangaID)
		if errors.Is(err, catalogdomain.ErrNotFound) {
			uc.log.Warn("library entry's manga not in catalog", "user_id", userID, "manga_id", e.MangaID)
			out = append(out, EntryView{Entry: e})
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, view(e, m))
	}
	return out, nil
}

// Progress is a progress update request. An empty Status keeps the current one.
type Progress struct {
	UserID          string
	MangaID         string
	Chapter         int
	Status          domain.Status
	OriginSessionID string // X-Session-ID of the updating session, "" if none
}

// UpdateProgress checks that the entry exists and that the chapter is within
// the catalog's count, commits the change (version + 1), and only then
// publishes ProgressUpdated. Nothing is published when validation or the
// write fails; a publish error is logged and does not fail the update.
func (uc *Library) UpdateProgress(ctx context.Context, p Progress) (EntryView, error) {
	if p.Status != "" && !p.Status.Valid() {
		return EntryView{}, domain.ErrInvalidStatus
	}
	// Checked first so a manga outside the caller's library is entry_not_found
	// even if the catalog does not know it. An empty status is resolved by the
	// write itself, so a concurrent status change is never overwritten.
	if _, err := uc.repo.Get(ctx, p.UserID, p.MangaID); err != nil {
		return EntryView{}, err
	}
	m, err := uc.catalog.GetManga(ctx, p.MangaID)
	if err != nil {
		return EntryView{}, err
	}
	if err := domain.ValidateChapter(p.Chapter, m.TotalChapters); err != nil {
		return EntryView{}, err
	}
	e, err := uc.repo.UpdateProgress(ctx, p.UserID, p.MangaID, p.Chapter, p.Status)
	if err != nil {
		return EntryView{}, err
	}
	ev := domain.ProgressUpdated{
		UserID:          e.UserID,
		MangaID:         e.MangaID,
		Chapter:         e.CurrentChapter,
		Status:          e.Status,
		Version:         e.Version,
		OriginSessionID: p.OriginSessionID,
	}
	if err := uc.publisher.PublishProgress(ctx, ev); err != nil {
		uc.log.Warn("progress publish failed", "user_id", e.UserID, "manga_id", e.MangaID, "version", e.Version, "err", err)
	}
	return view(e, m), nil
}

func view(e domain.Entry, m catalogdomain.Manga) EntryView {
	return EntryView{Entry: e, Title: m.Title, TotalChapters: m.TotalChapters}
}
