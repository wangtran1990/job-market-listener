// Package itviec implements the crawler.Source adapter for ITViec.
//
// Endpoint (confirmed against the live site):
//
//	GET https://itviec.com/it-jobs?page=N   (list)
//
// Selectors (live markup):
//   - job card:   <div class='job-card ...' data-search--job-selection-job-slug-value='<slug>-<id>'>…
//   - posted:     <span class='small-text text-dark-grey'>Posted <n> hours ago</span>
//   - title:      <h3 data-url='https://itviec.com/it-jobs/<slug>-<id>…'><a …>Title</a></h3>
//   - company:    <a class="text-rich-grey" href="/companies/…">Company</a>
//   - city:       <div class='…' title='Ha Noi'>Ha Noi</div>
//
// The job id is the trailing number of the slug.
package itviec

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "itviec"

var jobRe = regexp.MustCompile(`(?s)<div class='job-card[^']*'[^>]*data-search--job-selection-job-slug-value='([^']+)'[^>]*>.*?Posted\s*([^<]+?)\s*</span>.*?data-url='([^']+)'.*?<a [^>]*href="([^"]+)">([^<]+)</a>\s*</h3>.*?class="text-rich-grey"[^>]*>([^<]+)</a>.*?title='([^']+)'`)
var nextRe = regexp.MustCompile(`rel="next"`)
var idRe = regexp.MustCompile(`-(\d+)$`)
var relTimeRe = regexp.MustCompile(`(?i)(\d+)\s*(minute|hour|day|week|month)`)
var detailRe = regexp.MustCompile(`(?s)<h1 class="job-title">([^<]+)</h1>\s*<div class="job-company">([^<]+)</div>\s*<div class="job-city">([^<]+)</div>\s*<time datetime="([^"]+)">[^<]*</time>\s*<div class="job-description">([^<]+)</div>`)

type Adapter struct {
	fetcher *crawler.Fetcher
	baseURL string
}

func New(f *crawler.Fetcher) *Adapter {
	return &Adapter{fetcher: f, baseURL: "https://itviec.com"}
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	maxPages := a.fetcher.MaxListPages()
	for page := 1; page <= maxPages; page++ {
		u := fmt.Sprintf("%s/it-jobs?page=%d", a.baseURL, page)
		body, _, err := a.fetcher.Fetch(ctx, u)
		if err != nil {
			return err
		}
		jobs, hasNext, err := parseList(string(body), a.baseURL)
		if err != nil {
			return err
		}
		allKnown := len(jobs) > 0
		for _, j := range jobs {
			known, err := emit(j)
			if err != nil {
				return err
			}
			if !known {
				allKnown = false
			}
		}
		if allKnown {
			break
		}
		if !hasNext {
			break
		}
	}
	return nil
}

func parseDetail(body string) (*crawler.RawJob, error) {
	m := detailRe.FindStringSubmatch(body)
	if len(m) < 6 {
		return nil, errors.New("detail fixture did not match")
	}
	var postedAt *time.Time
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(m[4])); err == nil {
		postedAt = &t
	}
	return &crawler.RawJob{
		Source:      name,
		SourceJobID: "",
		Title:       strings.TrimSpace(m[1]),
		CompanyRaw:  strings.TrimSpace(m[2]),
		City:        strings.TrimSpace(m[3]),
		Body:        strings.TrimSpace(m[5]),
		PostedAt:    postedAt,
	}, nil
}

func parseList(body, baseURL string) ([]crawler.RawJob, bool, error) {
	var out []crawler.RawJob
	for _, m := range jobRe.FindAllStringSubmatch(body, -1) {
		if len(m) < 8 {
			continue
		}
		slug := strings.TrimSpace(m[1])
		u, err := crawler.ResolveURL(baseURL, "/it-jobs/"+slug)
		if err != nil {
			continue
		}
		id := slug
		if sm := idRe.FindStringSubmatch(slug); sm != nil {
			id = sm[1]
		}
		title := html.UnescapeString(strings.TrimSpace(m[5]))
		company := html.UnescapeString(strings.TrimSpace(m[6]))
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: id,
			URL:         u,
			Title:       title,
			CompanyRaw:  company,
			City:        html.UnescapeString(strings.TrimSpace(m[7])),
			PostedAt:    parsePostedAt(m[2]),
			Body:        title + " at " + company,
		})
	}
	return out, nextRe.MatchString(body), nil
}

// parsePostedAt converts ITViec's relative "Posted X hours ago" text into an
// absolute timestamp (UTC-relative to now).
func parsePostedAt(txt string) *time.Time {
	m := relTimeRe.FindStringSubmatch(txt)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	var unit time.Duration
	switch strings.ToLower(m[2]) {
	case "minute":
		unit = time.Minute
	case "hour":
		unit = time.Hour
	case "day":
		unit = 24 * time.Hour
	case "week":
		unit = 7 * 24 * time.Hour
	case "month":
		unit = 30 * 24 * time.Hour
	default:
		return nil
	}
	t := time.Now().Add(-time.Duration(n) * unit)
	return &t
}
