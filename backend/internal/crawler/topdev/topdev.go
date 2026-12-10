// Package topdev implements the crawler.Source adapter for TopDev.
//
// Endpoint (confirmed against the live site):
//
//	GET https://topdev.vn/viec-lam/tim-kiem?keyword=go&page=N   (list)
//
// Selectors (live markup, Next.js SSR):
//   - job card:  <a class="... text-brand-600 ..." href="/viec-lam/<slug>-<id>?src=...">Title</a>
//   - company:   the following <span class="... text-text-500 ...">Company</span>
//   - city:      the following <span class="line-clamp-1">City</span>
//
// The job id is the trailing number of the detail URL.
package topdev

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "topdev"

var itemRe = regexp.MustCompile(`(?s)<a class="[^"]*text-brand-600[^"]*" href="/viec-lam/([^"?]+)-(\d+)(?:\?[^"]*)?">([^<]+)</a>\s*<span class="[^"]*text-text-500[^"]*">([^<]*)</span>.*?<span class="line-clamp-1">\s*([^<]*?)\s*</span>`)
var detailRe = regexp.MustCompile(`(?s)<h1 class="job-detail-title">([^<]+)</h1>\s*<div class="job-detail-company">([^<]+)</div>\s*<div class="job-detail-city">([^<]+)</div>\s*<time datetime="([^"]+)">[^<]*</time>\s*<div class="job-detail-body">([^<]+)</div>`)

type Adapter struct {
	fetcher *crawler.Fetcher
	baseURL string
}

func New(f *crawler.Fetcher) *Adapter {
	return &Adapter{fetcher: f, baseURL: "https://topdev.vn"}
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	maxPages := a.fetcher.MaxListPages()
	for page := 1; page <= maxPages; page++ {
		u := fmt.Sprintf("%s/viec-lam/tim-kiem?keyword=go&page=%d", a.baseURL, page)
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
	for _, m := range itemRe.FindAllStringSubmatch(body, -1) {
		if len(m) < 6 {
			continue
		}
		slug := strings.TrimSpace(m[1])
		id := strings.TrimSpace(m[2])
		u, err := crawler.ResolveURL(baseURL, "/viec-lam/"+slug+"-"+id)
		if err != nil {
			continue
		}
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: id,
			URL:         u,
			Title:       html.UnescapeString(strings.TrimSpace(m[3])),
			CompanyRaw:  html.UnescapeString(strings.TrimSpace(m[4])),
			City:        html.UnescapeString(strings.TrimSpace(m[5])),
			Body:        html.UnescapeString(strings.TrimSpace(m[3])) + " at " + html.UnescapeString(strings.TrimSpace(m[4])),
		})
	}
	// TopDev paginates client-side without stable next-link hrefs; treat a page
	// that returned jobs as "has more" and let the empty next page stop the loop.
	return out, len(out) > 0, nil
}
