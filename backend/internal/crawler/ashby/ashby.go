// Package ashby implements the crawler.Source adapter for public Ashby Job Board APIs.
//
// Endpoint:
//
//	GET https://api.ashbyhq.com/posting-api/job-board/{board_name}?includeCompensation=true
package ashby

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const (
	name              = "ashby"
	defaultAPIBaseURL = "https://api.ashbyhq.com"
	defaultWebBaseURL = "https://jobs.ashbyhq.com"
	maxBodyRunes      = 6000
)

// DefaultBoards is the curated list of Vietnam IT Ashby job board names.
var DefaultBoards = []string{
	"beyondsoft",
	"anyone-ai",
	"Infinite Lambda",
	"dedale-intelligence",
	"overview",
	"breakmark",
}

var boardDisplayNames = map[string]string{
	"beyondsoft":          "Beyondsoft",
	"anyone-ai":           "Anyone AI",
	"infinite lambda":     "Infinite Lambda",
	"dedale-intelligence": "Dedale Intelligence",
	"overview":            "Overview",
	"breakmark":           "Breakmark",
}

type boardResponse struct {
	Jobs []ashbyJob `json:"jobs"`
}

type ashbyJob struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Department         string `json:"department"`
	Team               string `json:"team"`
	Location           string `json:"location"`
	SecondaryLocations []struct {
		Location string `json:"location"`
	} `json:"secondaryLocations"`
	IsRemote         bool   `json:"isRemote"`
	WorkplaceType    string `json:"workplaceType"`
	IsListed         *bool  `json:"isListed"`
	PublishedAt      string `json:"publishedAt"`
	JobURL           string `json:"jobUrl"`
	DescriptionPlain string `json:"descriptionPlain"`
	DescriptionHTML  string `json:"descriptionHtml"`
	Compensation     *struct {
		CompensationTierSummary string `json:"compensationTierSummary"`
	} `json:"compensation"`
}

// Adapter crawls curated Ashby public job boards.
type Adapter struct {
	fetcher    *crawler.Fetcher
	apiBaseURL string
	webBaseURL string
	boards     []string
	logger     *slog.Logger
}

// New builds an Ashby adapter using DefaultBoards.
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
			a.log().Warn("ashby board crawl failed", "source", name, "board", slug, "error", err)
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
		return fmt.Errorf("ashby: all %d boards failed (first error: %w)", len(a.boards), firstErr)
	}
	return nil
}

func (a *Adapter) crawlBoard(ctx context.Context, slug string, seen map[string]struct{}, emit func(crawler.RawJob) (bool, error)) (total, matched, emitted, skipped int, err error) {
	u := fmt.Sprintf("%s/posting-api/job-board/%s?includeCompensation=true", strings.TrimRight(a.apiBaseURL, "/"), url.PathEscape(slug))
	raw, err := a.fetcher.FetchJSON(ctx, u, nil)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	var resp boardResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("decode ashby board %s: %w", slug, err)
	}
	total = len(resp.Jobs)

	for _, j := range resp.Jobs {
		if j.IsListed != nil && !*j.IsListed {
			continue
		}
		id := strings.TrimSpace(j.ID)
		title := strings.TrimSpace(j.Title)
		if id == "" || title == "" {
			continue
		}

		matchedLoc, isVN := matchVietnamLocation(j)
		if !isVN || !crawler.IsITRole(title, j.Department) {
			continue
		}
		matched++

		sourceJobID := fmt.Sprintf("%s:%s", slug, id)
		if _, dup := seen[sourceJobID]; dup {
			skipped++
			continue
		}
		seen[sourceJobID] = struct{}{}

		resolvedURL := ""
		if ju := strings.TrimSpace(j.JobURL); ju != "" {
			if u, rerr := crawler.ResolveURL(a.webBaseURL, ju); rerr == nil {
				resolvedURL = u
			}
		}
		if resolvedURL == "" {
			fallback := fmt.Sprintf("%s/%s/%s", strings.TrimRight(a.webBaseURL, "/"), url.PathEscape(slug), url.PathEscape(id))
			u, rerr := crawler.ResolveURL(a.webBaseURL, fallback)
			if rerr != nil {
				skipped++
				continue
			}
			resolvedURL = u
		}

		company := slug
		if dn, ok := boardDisplayNames[strings.ToLower(slug)]; ok {
			company = dn
		}
		city := crawler.ExtractVietnamCity(matchedLoc)
		if city == "" && j.IsRemote {
			city = "Remote"
		}

		postedAt := parseRFC3339(j.PublishedAt)
		if !crawler.IsRecentPosting(postedAt, crawler.DefaultMaxATSPostingAge) {
			skipped++
			continue
		}

		rawJob := crawler.RawJob{
			Source:      name,
			SourceJobID: sourceJobID,
			URL:         resolvedURL,
			Title:       title,
			CompanyRaw:  company,
			City:        city,
			Body:        buildBody(j, company, matchedLoc),
			PostedAt:    postedAt,
		}
		known, eerr := emit(rawJob)
		if eerr != nil {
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

func matchVietnamLocation(j ashbyJob) (string, bool) {
	if crawler.IsVietnamLocation(j.Location, "") {
		return j.Location, true
	}
	for _, sl := range j.SecondaryLocations {
		if crawler.IsVietnamLocation(sl.Location, "") {
			return sl.Location, true
		}
	}
	return "", false
}

func buildBody(j ashbyJob, company, matchedLoc string) string {
	var parts []string
	parts = append(parts, strings.TrimSpace(j.Title)+" at "+company)

	if loc := strings.TrimSpace(matchedLoc); loc != "" {
		parts = append(parts, "Location: "+loc)
	}
	if wt := strings.TrimSpace(j.WorkplaceType); wt != "" {
		parts = append(parts, "Workplace: "+wt)
	} else if j.IsRemote {
		parts = append(parts, "Workplace: Remote")
	}
	var org []string
	if d := strings.TrimSpace(j.Department); d != "" {
		org = append(org, d)
	}
	if tm := strings.TrimSpace(j.Team); tm != "" && !strings.EqualFold(tm, j.Department) {
		org = append(org, tm)
	}
	if len(org) > 0 {
		parts = append(parts, "Department: "+strings.Join(org, " / "))
	}
	if j.Compensation != nil {
		if comp := strings.TrimSpace(j.Compensation.CompensationTierSummary); comp != "" {
			parts = append(parts, "Compensation: "+comp)
		}
	}

	desc := strings.TrimSpace(j.DescriptionPlain)
	if desc == "" {
		desc = crawler.StripHTML(j.DescriptionHTML)
	}
	if desc != "" {
		parts = append(parts, desc)
	}
	return crawler.TruncateRunes(strings.Join(parts, "\n\n"), maxBodyRunes)
}

func parseRFC3339(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}
