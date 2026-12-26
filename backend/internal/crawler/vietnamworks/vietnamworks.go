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
	"regexp"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "vietnamworks"

// nextDataRe captures the Next.js SSR payload (JSON) embedded in the list page.
var nextDataRe = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)

type nextJob struct {
	Title            string `json:"title"`
	Company          string `json:"company"`
	URL              string `json:"url"`
	JobID            int64  `json:"jobId"`
	WorkingLocations []struct {
		CityName string `json:"cityName"`
	} `json:"workingLocations"`
	JobDescription string `json:"jobDescription"`
	ApprovedOn     string `json:"approvedOn"`
	OnlineDate     string `json:"onlineDate"`
}

// nextData mirrors the subset of the VietnamWorks __NEXT_DATA__ payload we need.
type nextData struct {
	Props struct {
		PageProps struct {
			JobsData struct {
				BestJobs []nextJob `json:"bestJobs"`
				Jobs     []nextJob `json:"jobs"`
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
	maxPages := a.fetcher.MaxListPages()
	seen := make(map[string]struct{})
	for page := 1; page <= maxPages; page++ {
		u := fmt.Sprintf("%s/job-search?keyword=it&page=%d", a.baseURL, page)
		body, _, err := a.fetcher.Fetch(ctx, u)
		if err != nil {
			return err
		}
		jobs, hasNext, err := parseList(string(body), a.baseURL)
		if err != nil {
			return err
		}
		pageUnseen := 0
		pageKnown := 0
		for _, j := range jobs {
			if _, dup := seen[j.SourceJobID]; dup {
				continue
			}
			seen[j.SourceJobID] = struct{}{}
			pageUnseen++
			known, err := emit(j)
			if err != nil {
				return err
			}
			if known {
				pageKnown++
			}
		}
		if pageUnseen == 0 {
			// Page yielded no unseen job IDs (empty or duplicate page): stop pagination immediately.
			break
		}
		if pageKnown == pageUnseen {
			// Entire unseen page already known in DB: stop pagination early.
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

func parseJobDate(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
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
	combined := make([]nextJob, 0, len(data.Props.PageProps.JobsData.BestJobs)+len(data.Props.PageProps.JobsData.Jobs))
	combined = append(combined, data.Props.PageProps.JobsData.BestJobs...)
	combined = append(combined, data.Props.PageProps.JobsData.Jobs...)

	seen := make(map[string]struct{}, len(combined))
	var out []crawler.RawJob
	for _, j := range combined {
		u, err := crawler.ResolveURL(baseURL, j.URL)
		if err != nil {
			continue
		}
		id := strconv.FormatInt(j.JobID, 10)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		city := ""
		if len(j.WorkingLocations) > 0 {
			city = strings.TrimSpace(j.WorkingLocations[0].CityName)
		}
		title := strings.TrimSpace(j.Title)
		company := strings.TrimSpace(j.Company)
		jobBody := strings.TrimSpace(j.JobDescription)
		if jobBody == "" {
			jobBody = title + " at " + company
		}
		postedAt := parseJobDate(j.ApprovedOn)
		if postedAt == nil {
			postedAt = parseJobDate(j.OnlineDate)
		}
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: id,
			URL:         u,
			Title:       title,
			CompanyRaw:  company,
			City:        city,
			Body:        jobBody,
			PostedAt:    postedAt,
		})
	}
	// VietnamWorks may repeat the landing-page job set across pages; Crawl() stops
	// as soon as a page yields 0 unseen IDs.
	return out, len(out) > 0, nil
}
