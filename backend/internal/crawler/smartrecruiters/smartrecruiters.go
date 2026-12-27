// Package smartrecruiters implements the crawler.Source adapter for public
// SmartRecruiters Posting APIs.
//
// List endpoint:
//
//	GET https://api.smartrecruiters.com/v1/companies/{company}/postings?limit=100&offset={offset}&country=vn
package smartrecruiters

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
	name              = "smartrecruiters"
	defaultAPIBaseURL = "https://api.smartrecruiters.com"
	defaultWebBaseURL = "https://jobs.smartrecruiters.com"
	pageLimit         = 100
	maxBodyRunes      = 6000
)

// DefaultBoards is the curated list of active Vietnam IT SmartRecruiters company identifiers.
var DefaultBoards = []string{
	"Grab",
	"BoschGroup",
	"Endava",
	"CarousellGroup",
	"SMGSwissMarketplaceGroup",
	"SmartDev1",
	"SAPITBusinessSysteme",
}

type listResponse struct {
	TotalFound int        `json:"totalFound"`
	Offset     int        `json:"offset"`
	Limit      int        `json:"limit"`
	Content    []listItem `json:"content"`
}

type srLocation struct {
	City         string `json:"city"`
	Region       string `json:"region"`
	Country      string `json:"country"`
	FullLocation string `json:"fullLocation"`
	Remote       bool   `json:"remote"`
	Hybrid       bool   `json:"hybrid"`
}

type listItem struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Ref          string     `json:"ref"`
	ReleasedDate string     `json:"releasedDate"`
	Location     srLocation `json:"location"`
	Company      struct {
		Name       string `json:"name"`
		Identifier string `json:"identifier"`
	} `json:"company"`
	Department struct {
		Label string `json:"label"`
	} `json:"department"`
	ExperienceLevel struct {
		Label string `json:"label"`
	} `json:"experienceLevel"`
}

type detailResponse struct {
	Location srLocation `json:"location"`
	JobAd    struct {
		Sections struct {
			JobDescription struct {
				Text string `json:"text"`
			} `json:"jobDescription"`
			Qualifications struct {
				Text string `json:"text"`
			} `json:"qualifications"`
			AdditionalInformation struct {
				Text string `json:"text"`
			} `json:"additionalInformation"`
		} `json:"sections"`
	} `json:"jobAd"`
}

// Adapter crawls curated SmartRecruiters company boards.
type Adapter struct {
	fetcher    *crawler.Fetcher
	apiBaseURL string
	webBaseURL string
	boards     []string
	logger     *slog.Logger
	skipKnown  func(sourceJobID string, releasedAt *time.Time) bool
}

// New builds a SmartRecruiters adapter using DefaultBoards.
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

// WithSkipKnown sets an optional predicate invoked before fetching a posting's detail URL.
// When fn returns true, the detail fetch and emit are skipped to avoid redundant API calls.
func (a *Adapter) WithSkipKnown(fn func(sourceJobID string, releasedAt *time.Time) bool) *Adapter {
	if a != nil {
		a.skipKnown = fn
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
			a.log().Warn("smartrecruiters board crawl failed", "source", name, "board", slug, "error", err)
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
		return fmt.Errorf("smartrecruiters: all %d boards failed (first error: %w)", len(a.boards), firstErr)
	}
	return nil
}

func (a *Adapter) crawlBoard(ctx context.Context, slug string, seen map[string]struct{}, emit func(crawler.RawJob) (bool, error)) (total, matched, emitted, skipped int, err error) {
	maxPages := a.fetcher.MaxListPages()
	apiBase := strings.TrimRight(a.apiBaseURL, "/")

	for page := 0; page < maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return total, matched, emitted, skipped, err
		}
		offset := page * pageLimit
		listURL := fmt.Sprintf("%s/v1/companies/%s/postings?limit=%d&offset=%d&country=vn", apiBase, url.PathEscape(slug), pageLimit, offset)
		raw, err := a.fetcher.FetchJSON(ctx, listURL, nil)
		if err != nil {
			return total, matched, emitted, skipped, err
		}
		var resp listResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return total, matched, emitted, skipped, fmt.Errorf("decode smartrecruiters board %s: %w", slug, err)
		}
		if len(resp.Content) == 0 {
			break
		}
		total += len(resp.Content)

		for _, item := range resp.Content {
			if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Name) == "" {
				continue
			}
			locText := locationText(item.Location)
			if !crawler.IsVietnamLocation(locText, item.Location.Country) || !crawler.IsITRole(item.Name, item.Department.Label) {
				continue
			}
			matched++

			sourceJobID := fmt.Sprintf("%s:%s", slug, strings.TrimSpace(item.ID))
			if _, dup := seen[sourceJobID]; dup {
				skipped++
				continue
			}
			seen[sourceJobID] = struct{}{}

			releasedAt := parseRFC3339(item.ReleasedDate)
			if !crawler.IsRecentPosting(releasedAt, crawler.DefaultMaxATSPostingAge) {
				skipped++
				continue
			}
			if a.skipKnown != nil && a.skipKnown(sourceJobID, releasedAt) {
				skipped++
				continue
			}

			webURL, rerr := crawler.ResolveURL(a.webBaseURL, fmt.Sprintf("/%s/%s", url.PathEscape(slug), url.PathEscape(strings.TrimSpace(item.ID))))
			if rerr != nil {
				skipped++
				continue
			}

			var detail detailResponse
			if ref := strings.TrimSpace(item.Ref); ref != "" {
				refURL, verr := crawler.ResolveURL(a.apiBaseURL, ref)
				if verr != nil {
					a.log().Warn("smartrecruiters rejected off-host detail ref", "source", name, "board", slug, "job_id", sourceJobID, "error", verr)
					skipped++
					continue
				}
				detRaw, derr := a.fetcher.FetchJSON(ctx, refURL, nil)
				if derr != nil {
					if ctx.Err() != nil {
						return total, matched, emitted, skipped, ctx.Err()
					}
					a.log().Warn("smartrecruiters detail fetch failed", "source", name, "board", slug, "job_id", sourceJobID, "error", derr)
					skipped++
					continue
				}
				_ = json.Unmarshal(detRaw, &detail)
			}

			company := strings.TrimSpace(item.Company.Name)
			if company == "" {
				company = slug
			}
			city := crawler.ExtractVietnamCity(locText)
			if city == "" && (item.Location.Remote || detail.Location.Remote) {
				city = "Remote"
			}

			rawJob := crawler.RawJob{
				Source:      name,
				SourceJobID: sourceJobID,
				URL:         webURL,
				Title:       strings.TrimSpace(item.Name),
				CompanyRaw:  company,
				City:        city,
				Body:        buildBody(item, detail, company),
				PostedAt:    releasedAt,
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

		if resp.TotalFound > 0 && offset+len(resp.Content) >= resp.TotalFound {
			break
		}
		if len(resp.Content) < pageLimit {
			break
		}
	}
	return total, matched, emitted, skipped, nil
}

func locationText(loc srLocation) string {
	var parts []string
	if s := strings.TrimSpace(loc.FullLocation); s != "" {
		return s
	}
	for _, v := range []string{loc.City, loc.Region, loc.Country} {
		if s := strings.TrimSpace(v); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

func buildBody(item listItem, detail detailResponse, company string) string {
	var parts []string
	parts = append(parts, strings.TrimSpace(item.Name)+" at "+company)

	workMode := ""
	switch {
	case item.Location.Hybrid || detail.Location.Hybrid:
		workMode = "Hybrid"
	case item.Location.Remote || detail.Location.Remote:
		workMode = "Remote"
	}
	if workMode != "" {
		parts = append(parts, "Workplace: "+workMode)
	}
	if lvl := strings.TrimSpace(item.ExperienceLevel.Label); lvl != "" {
		parts = append(parts, "Level: "+lvl)
	}
	if dept := strings.TrimSpace(item.Department.Label); dept != "" {
		parts = append(parts, "Department: "+dept)
	}
	if desc := crawler.StripHTML(detail.JobAd.Sections.JobDescription.Text); desc != "" {
		parts = append(parts, "Job Description:\n"+desc)
	}
	if qual := crawler.StripHTML(detail.JobAd.Sections.Qualifications.Text); qual != "" {
		parts = append(parts, "Qualifications:\n"+qual)
	}
	if add := crawler.StripHTML(detail.JobAd.Sections.AdditionalInformation.Text); add != "" {
		parts = append(parts, "Additional Information:\n"+add)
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
