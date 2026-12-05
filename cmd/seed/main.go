// Command seed is a one-time tool that builds data/seed.json from the public
// AniList GraphQL API. It keeps popular manga that have a known chapter count.
// Ongoing series, which AniList lists without a chapter count, come from the
// hand-maintained data/seed-overrides.json, merged in last. The committed
// seed file is the artifact; run this only to refresh it:
//
//	go run ./cmd/seed -out data/seed.json -count 50   # fetch, then merge overrides
//	go run ./cmd/seed -overrides-only                 # re-merge overrides, no network
//
// Owner: Van Tran.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dylantranee/manga-hub/internal/catalog/infra"
)

const (
	endpoint = "https://graphql.anilist.co"
	perPage  = 50
	maxPages = 10
	// AniList allows about 30 requests a minute while degraded; stay well under.
	pageDelay = 3 * time.Second
)

const query = `query ($page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage }
    media(type: MANGA, sort: POPULARITY_DESC, isAdult: false) {
      id
      title { romaji english }
      chapters
      status
      genres
      description(asHtml: false)
      staff(sort: RELEVANCE, perPage: 6) { edges { role node { name { full } } } }
    }
  }
}`

type media struct {
	ID    int `json:"id"`
	Title struct {
		Romaji  string `json:"romaji"`
		English string `json:"english"`
	} `json:"title"`
	Chapters    *int     `json:"chapters"`
	Status      string   `json:"status"`
	Genres      []string `json:"genres"`
	Description string   `json:"description"`
	Staff       struct {
		Edges []struct {
			Role string `json:"role"`
			Node struct {
				Name struct {
					Full string `json:"full"`
				} `json:"name"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"staff"`
}

type pageResponse struct {
	Data struct {
		Page struct {
			PageInfo struct {
				HasNextPage bool `json:"hasNextPage"`
			} `json:"pageInfo"`
			Media []media `json:"media"`
		} `json:"Page"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func main() {
	out := flag.String("out", "data/seed.json", "output file")
	count := flag.Int("count", 50, "number of manga to fetch from AniList")
	overrides := flag.String("overrides", "data/seed-overrides.json", "hand-maintained records merged into the output (they win on id clash); empty to skip")
	overridesOnly := flag.Bool("overrides-only", false, "skip AniList: merge overrides into the existing -out file")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(context.Background(), log, *out, *count, *overrides, *overridesOnly); err != nil {
		log.Error("seed failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger, out string, count int, overridesPath string, overridesOnly bool) error {
	var records []infra.SeedManga
	var err error
	if overridesOnly {
		records, err = readSeed(out)
	} else {
		records, err = fetchAll(ctx, log, count)
	}
	if err != nil {
		return err
	}
	if overridesPath != "" {
		overrides, err := readSeed(overridesPath)
		if err != nil {
			return err
		}
		records = merge(records, overrides)
		log.Info("overrides merged", "path", overridesPath, "manga", len(overrides))
	}
	slices.SortFunc(records, func(a, b infra.SeedManga) int { return strings.Compare(a.ID, b.ID) })

	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(data, '\n'), 0o644); err != nil {
		return err
	}
	log.Info("seed written", "path", out, "manga", len(records))
	return nil
}

// fetchAll pages through popular AniList manga and keeps up to count that
// have a known chapter count (ongoing series usually have none).
func fetchAll(ctx context.Context, log *slog.Logger, count int) ([]infra.SeedManga, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	seen := map[string]bool{}
	var records []infra.SeedManga
	for page := 1; page <= maxPages && len(records) < count; page++ {
		if page > 1 {
			time.Sleep(pageDelay)
		}
		resp, err := fetchPage(ctx, client, page)
		if err != nil {
			return nil, err
		}
		for _, m := range resp.Data.Page.Media {
			if m.Chapters == nil || *m.Chapters <= 0 || len(records) >= count {
				continue
			}
			rec := toSeed(m)
			if rec.ID == "" || seen[rec.ID] {
				rec.ID = fmt.Sprintf("%s-%d", rec.ID, m.ID)
			}
			seen[rec.ID] = true
			records = append(records, rec)
		}
		log.Info("page fetched", "page", page, "kept", len(records))
		if !resp.Data.Page.PageInfo.HasNextPage {
			break
		}
	}
	return records, nil
}

func readSeed(path string) ([]infra.SeedManga, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var records []infra.SeedManga
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return records, nil
}

// merge returns base with overrides applied; an override replaces the base
// record with the same id.
func merge(base, overrides []infra.SeedManga) []infra.SeedManga {
	byID := map[string]bool{}
	for _, o := range overrides {
		byID[o.ID] = true
	}
	out := make([]infra.SeedManga, 0, len(base)+len(overrides))
	for _, m := range base {
		if !byID[m.ID] {
			out = append(out, m)
		}
	}
	return append(out, overrides...)
}

func fetchPage(ctx context.Context, client *http.Client, page int) (*pageResponse, error) {
	body, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": map[string]int{"page": page, "perPage": perPage},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("page %d: %w", page, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("page %d: anilist returned %s", page, res.Status)
	}
	var pr pageResponse
	if err := json.NewDecoder(res.Body).Decode(&pr); err != nil {
		return nil, fmt.Errorf("page %d: %w", page, err)
	}
	if len(pr.Errors) > 0 {
		return nil, fmt.Errorf("page %d: anilist error: %s", page, pr.Errors[0].Message)
	}
	return &pr, nil
}

func toSeed(m media) infra.SeedManga {
	title := m.Title.English
	if title == "" {
		title = m.Title.Romaji
	}
	genres := m.Genres
	if genres == nil {
		genres = []string{}
	}
	return infra.SeedManga{
		ID:            slug(title),
		Title:         title,
		Author:        author(m),
		Genres:        genres,
		Status:        strings.ToLower(m.Status),
		TotalChapters: *m.Chapters,
		Description:   plainText(m.Description),
	}
}

// author returns the first staff member credited for the story, falling back
// to the first credited staff member.
func author(m media) string {
	for _, e := range m.Staff.Edges {
		if strings.Contains(e.Role, "Story") || strings.Contains(e.Role, "Original Creator") {
			return strings.Join(strings.Fields(e.Node.Name.Full), " ")
		}
	}
	if len(m.Staff.Edges) > 0 {
		return strings.Join(strings.Fields(m.Staff.Edges[0].Node.Name.Full), " ")
	}
	return ""
}

var (
	nonSlug = regexp.MustCompile(`[^a-z0-9]+`)
	tags    = regexp.MustCompile(`<[^>]*>`)
	spaces  = regexp.MustCompile(`[ \t]+`)
	breaks  = regexp.MustCompile(`\n{3,}`)
)

func slug(s string) string {
	s = strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(s))
	return strings.Trim(nonSlug.ReplaceAllString(s, "-"), "-")
}

func plainText(s string) string {
	s = tags.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = spaces.ReplaceAllString(s, " ")
	s = breaks.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
