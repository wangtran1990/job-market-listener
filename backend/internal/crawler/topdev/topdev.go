// Package topdev implements the crawler.Source adapter for TopDev.
//
// Endpoint (best effort, to be confirmed against the live site):
//
//	GET https://topdev.vn/vieclam-lam-viec?keyword=go&page=N   (list)
//	GET https://topdev.vn{titlLink}                              (detail)
//
// Selectors (fixture-based, best effort):
//   - job item:        div.job-item[data-id]
//   - title link:      a.job-title-link[href]
//   - company:         div.company-name
//   - city:            div.city
//   - posted at:       time.posted-date[datetime]
//   - next page:       a.next-page[href]
package topdev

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

const name = "topdev"

var itemRe = regexp.MustCompile(`(?s)<div class="job-item" data-id="([^"]+)">\s*<a class="job-title-link" href="([^"]+)">([^<]+)</a>\s*<div class="company-name">([^<]+)</div>\s*<div class="city">([^<]+)</div>\s*<time class="posted-date" datetime="([^"]+)">[^<]*</time>`)
var nextRe = regexp.MustCompile(`<a class="next-page" href="([^"]+)"`)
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
	page := 1
	for page <= crawler.MaxListPages {
		u := fmt.Sprintf("%s/vieclam-lam-viec?keyword=go&page=%d", a.baseURL, page)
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
	for _, m := range itemRe.FindAllStringSubmatch(body, -1) {
		if len(m) < 7 {
			continue
		}
		u, err := resolveURL(baseURL, m[2])
		if err != nil {
			continue
		}
		postedAt, _ := time.Parse("2006-01-02", strings.TrimSpace(m[6]))
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: strings.TrimSpace(m[1]),
			URL:         u,
			Title:       strings.TrimSpace(m[3]),
			CompanyRaw:  strings.TrimSpace(m[4]),
			City:        strings.TrimSpace(m[5]),
			PostedAt:    &postedAt,
			Body:        strings.TrimSpace(m[3]) + " at " + strings.TrimSpace(m[4]),
		})
	}
	return out, nextRe.MatchString(body), nil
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
