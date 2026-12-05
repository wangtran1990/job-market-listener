// Package vietnamworks implements the crawler.Source adapter for VietnamWorks.
//
// Endpoint (confirmed against the live site):
//
//	GET https://www.vietnamworks.com/job-search?keyword=it&page=N   (list)
//
// The list page is a Next.js SSR app: it carries no semantic job markup, so
// the listing is read from the embedded <script id="__NEXT_DATA__"> JSON payload
// at props.pageProps.jobsData.bestJobs[]. Per-job fields used:
//   - source id:  jobId                 (numeric)
//   - title:      title
//   - company:    company
//   - city:       workingLocations[0].cityName
//   - url:        url                   (absolute …-jd link)
//   - body:       jobDescription
package vietnamworks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "vietnamworks"

// nextDataRe captures the Next.js SSR payload (JSON) embedded in the list page.
var nextDataRe = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)

// nextData mirrors the subset of the VietnamWorks __NEXT_DATA__ payload we need.
type nextData struct {
	Props struct {
		PageProps struct {
			JobsData struct {
				BestJobs []struct {
					Title            string `json:"title"`
					Company          string `json:"company"`
					URL              string `json:"url"`
					JobID            int64  `json:"jobId"`
					WorkingLocations []struct {
						CityName string `json:"cityName"`
					} `json:"workingLocations"`
					JobDescription string `json:"jobDescription"`
				} `json:"bestJobs"`
			} `json:"jobsData"`
		} `json:"pageProps"`
	} `json:"props"`
}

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

// jobRef reduces an absolute job URL to a host-relative reference so the URL
// is rebuilt against the adapter's configured base host (preserving the SSRF
// host check). VietnamWorks emits absolute same-host …-jd links.
func jobRef(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return raw
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}

func parseList(body, baseURL string) ([]crawler.RawJob, bool, error) {
	m := nextDataRe.FindStringSubmatch(body)
	if m == nil {
		return nil, false, nil
	}
	var data nextData
	if err := json.Unmarshal([]byte(m[1]), &data); err != nil {
		return nil, false, nil
	}
	var out []crawler.RawJob
	for _, j := range data.Props.PageProps.JobsData.BestJobs {
		u, err := crawler.ResolveURL(baseURL, jobRef(j.URL))
		if err != nil {
			continue
		}
		city := ""
		if len(j.WorkingLocations) > 0 {
			city = strings.TrimSpace(j.WorkingLocations[0].CityName)
		}
		title := strings.TrimSpace(j.Title)
		company := strings.TrimSpace(j.Company)
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: strconv.FormatInt(j.JobID, 10),
			URL:         u,
			Title:       title,
			CompanyRaw:  company,
			City:        city,
			Body:        title + " at " + company,
		})
	}
	// VietnamWorks rotates the landing-page job set per page; keep paging until
	// a page yields no jobs.
	return out, len(out) > 0, nil
}
