// Package greenhouse implements the crawler.Source adapter for public Greenhouse
// Job Board APIs.
//
// Endpoint:
//
//	GET https://boards-api.greenhouse.io/v1/boards/{board_token}/jobs?content=true
package greenhouse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const (
	name              = "greenhouse"
	defaultAPIBaseURL = "https://boards-api.greenhouse.io"
	defaultWebBaseURL = "https://job-boards.greenhouse.io"
	maxBodyRunes      = 6000
)

// DefaultBoards is the curated list of Vietnam IT Greenhouse board tokens.
var DefaultBoards = []string{
	"axon",
	"navervietnam",
	"worldquant",
	"go1vn",
	"temus",
	"opswat",
	"celonis",
	"quince",
}

var boardDisplayNames = map[string]string{
	"axon":         "Axon",
	"navervietnam": "NAVER Vietnam",
	"worldquant":   "WorldQuant",
	"go1vn":        "Go1 Vietnam",
	"temus":        "Temus",
	"opswat":       "OPSWAT",
	"celonis":      "Celonis",
	"quince":       "Quince",
}

type boardResponse struct {
	Jobs []ghJob `json:"jobs"`
}

type ghJob struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	AbsoluteURL    string `json:"absolute_url"`
	CompanyName    string `json:"company_name"`
	FirstPublished string `json:"first_published"`
	UpdatedAt      string `json:"updated_at"`
	Content        string `json:"content"`
	Location       struct {
		Name string `json:"name"`
	} `json:"location"`
	Departments []struct {
		Name string `json:"name"`
	} `json:"departments"`
}

// Adapter crawls curated Greenhouse public job boards.
type Adapter struct {
	fetcher    *crawler.Fetcher
	apiBaseURL string
	webBaseURL string
	boards     []string
	logger     *slog.Logger
}

// New builds a Greenhouse adapter using DefaultBoards.
func New(f *crawler.Fetcher) *Adapter {
	boards := make([]string, len(DefaultBoards))
	copy(boards, DefaultBoards)
	return &Adapter{
		fetcher:    f,
		apiBaseURL: defaultAPIBaseURL,
		webBaseURL: defaultWebBaseURL,
		boards:     boards,
		logger:     slog.Default(),
	}
}

// WithBoards overrides the board list when non-empty.
func (a *Adapter) WithBoards(boards []string) *Adapter {
	if a != nil && len(boards) > 0 {
		cp := make([]string, len(boards))
		copy(cp, boards)
		a.boards = cp
	}
	return a
}

// WithLogger sets a custom logger.
func (a *Adapter) WithLogger(log *slog.Logger) *Adapter {
	if a != nil && log != nil {
		a.logger = log
	}
	return a
}

func (a *Adapter) log() *slog.Logger {
	if a != nil && a.logger != nil {
		return a.logger
	}
	return slog.Default()
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	if len(a.boards) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var (
		succeeded int
		firstErr  error
	)

	for _, slug := range a.boards {
		if err := ctx.Err(); err != nil {
			return err
		}
		slug = strings.TrimSpace(slug)
		if slug == "" {
			continue
		}
		total, matched, emitted, skipped, err := a.crawlBoard(ctx, slug, seen, emit)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.log().Warn("greenhouse board crawl failed", "source", name, "board", slug, "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		succeeded++
		a.log().Info("ats board crawled",
			"source", name,
			"board", slug,
			"total", total,
			"matched", matched,
			"emitted", emitted,
			"skipped", skipped,
		)
	}

	if succeeded == 0 && firstErr != nil {
		return fmt.Errorf("greenhouse: all %d boards failed (first error: %w)", len(a.boards), firstErr)
	}
	return nil
}

func (a *Adapter) crawlBoard(ctx context.Context, slug string, seen map[string]struct{}, emit func(crawler.RawJob) (bool, error)) (total, matched, emitted, skipped int, err error) {
	u := fmt.Sprintf("%s/v1/boards/%s/jobs?content=true", strings.TrimRight(a.apiBaseURL, "/"), url.PathEscape(slug))
	raw, err := a.fetcher.FetchJSON(ctx, u, nil)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	var resp boardResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("decode board %s: %w", slug, err)
	}
	total = len(resp.Jobs)

	for _, j := range resp.Jobs {
		if j.ID <= 0 || strings.TrimSpace(j.Title) == "" {
			continue
		}
		dept := joinDepartments(j)
		if !crawler.IsVietnamLocation(j.Location.Name, "") || !crawler.IsITRole(j.Title, dept) {
			continue
		}
		matched++

		sourceJobID := fmt.Sprintf("%s:%d", slug, j.ID)
		if _, dup := seen[sourceJobID]; dup {
			skipped++
			continue
		}
		seen[sourceJobID] = struct{}{}

		rawURL := fmt.Sprintf("%s/%s/jobs/%d", strings.TrimRight(a.webBaseURL, "/"), url.PathEscape(slug), j.ID)
		resolvedURL, rerr := crawler.ResolveURL(a.webBaseURL, rawURL)
		if rerr != nil {
			skipped++
			continue
		}

		company := strings.TrimSpace(j.CompanyName)
		if company == "" {
			if dn, ok := boardDisplayNames[strings.ToLower(slug)]; ok {
				company = dn
			} else {
				company = slug
			}
		}

		postedAt := parseTimestamp(j.FirstPublished, j.UpdatedAt)
		if !crawler.IsRecentPosting(postedAt, crawler.DefaultMaxATSPostingAge) {
			skipped++
			continue
		}

		bodyText := buildBody(j, company, dept)
		rawJob := crawler.RawJob{
			Source:      name,
			SourceJobID: sourceJobID,
			URL:         resolvedURL,
			Title:       strings.TrimSpace(j.Title),
			CompanyRaw:  company,
			City:        crawler.ExtractVietnamCity(j.Location.Name),
			Body:        bodyText,
			PostedAt:    postedAt,
		}
		known, eerr := emit(rawJob)
		if eerr != nil {
			if errors.Is(eerr, context.Canceled) || errors.Is(eerr, context.DeadlineExceeded) {
				return total, matched, emitted, skipped, eerr
			}
			return total, matched, emitted, skipped, eerr
		}
		if known {
			skipped++
		} else {
			emitted++
		}
	}
	return total, matched, emitted, skipped, nil
}

func joinDepartments(j ghJob) string {
	var names []string
	for _, d := range j.Departments {
		if s := strings.TrimSpace(d.Name); s != "" {
			names = append(names, s)
		}
	}
	return strings.Join(names, ", ")
}

func buildBody(j ghJob, company, dept string) string {
	var parts []string
	parts = append(parts, strings.TrimSpace(j.Title)+" at "+company)
	if loc := strings.TrimSpace(j.Location.Name); loc != "" {
		parts = append(parts, "Location: "+loc)
	}
	if dept != "" {
		parts = append(parts, "Department: "+dept)
	}
	// Greenhouse double-encodes HTML entities inside JSON "content".
	unescaped := html.UnescapeString(html.UnescapeString(j.Content))
	if plain := crawler.StripHTML(unescaped); plain != "" {
		parts = append(parts, plain)
	}
	return crawler.TruncateRunes(strings.Join(parts, "\n\n"), maxBodyRunes)
}

func parseTimestamp(candidates ...string) *time.Time {
	for _, raw := range candidates {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				u := t.UTC()
				return &u
			}
		}
	}
	return nil
}
