// Package vietnamworks implements the crawler.Source adapter for VietnamWorks.
//
// Endpoint (best effort, to be confirmed against the live site):
//
//	GET https://www.vietnamworks.com/job-search?keyword=it&page=N   (list)
//	GET https://www.vietnamworks.com{card href}                     (detail)
//
// Selectors (fixture-based, best effort):
//   - job card anchor:       a.job-link[data-job-id]
//   - job title:             h3.job-title
//   - company:               div.company
//   - city:                  div.city
//   - posted at:             time[datetime]
//   - next page:             a.pagination-next[href]
package vietnamworks

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "vietnamworks"

// cardRe matches a single VietnamWorks job card in the list fixture.
var cardRe = regexp.MustCompile(`(?s)<a class="job-link" href="([^"]+)" data-job-id="([^"]+)">\s*<h3 class="job-title">([^<]+)</h3>\s*<div class="company">([^<]+)</div>\s*<div class="city">([^<]+)</div>\s*<time datetime="([^"]+)">[^<]*</time>`)

// nextRe detects a "next page" link in the list fixture.
var nextRe = regexp.MustCompile(`<a class="pagination-next" href="([^"]+)"`)

// detailRe extracts fields from a VietnamWorks detail fixture.
var detailRe = regexp.MustCompile(`(?s)<h1 class="detail-title">([^<]+)</h1>\s*<div class="detail-company">([^<]+)</div>\s*<div class="detail-city">([^<]+)</div>\s*<time datetime="([^"]+)">[^<]*</time>\s*<div class="detail-body">([^<]+)</div>`)

// Adapter crawls VietnamWorks.
type Adapter struct {
	fetcher *crawler.Fetcher
	baseURL string
}

// New builds a VietnamWorks adapter.
func New(f *crawler.Fetcher) *Adapter {
	return &Adapter{fetcher: f, baseURL: "https://www.vietnamworks.com"}
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	page := 1
	consecutiveKnown := 0
	for page <= crawler.MaxListPages {
		u := fmt.Sprintf("%s/job-search?keyword=it&page=%d", a.baseURL, page)
		body, _, err := a.fetcher.Fetch(ctx, u)
		if err != nil {
			return err
		}
		jobs, hasNext, err := parseList(string(body), a.baseURL)
		if err != nil {
			return err
		}
		pageKnown := 0
		for _, j := range jobs {
			known, err := emit(j)
			if err != nil {
				return err
			}
			if known {
				pageKnown++
				consecutiveKnown++
			} else {
				consecutiveKnown = 0
			}
		}
		if len(jobs) > 0 && pageKnown == len(jobs) {
			// Entire page already known: stop pagination early.
			break
		}
		if !hasNext {
			break
		}
		page++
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
	for _, m := range cardRe.FindAllStringSubmatch(body, -1) {
		if len(m) < 7 {
			continue
		}
		href := m[1]
		u, err := resolveURL(baseURL, href)
		if err != nil {
			continue
		}
		postedAt, _ := time.Parse("2006-01-02", strings.TrimSpace(m[6]))
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: strings.TrimSpace(m[2]),
			URL:         u,
			Title:       strings.TrimSpace(m[3]),
			CompanyRaw:  strings.TrimSpace(m[4]),
			City:        strings.TrimSpace(m[5]),
			PostedAt:    &postedAt,
			Body:        strings.TrimSpace(m[3]) + " at " + strings.TrimSpace(m[4]),
		})
	}
	hasNext := nextRe.MatchString(body)
	return out, hasNext, nil
}

func resolveURL(base, ref string) (string, error) {
	u, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	if u.IsAbs() {
		return u.String(), nil
	}
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(u).String(), nil
}
