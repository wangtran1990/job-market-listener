// Package topdev implements the crawler.Source adapter for TopDev.
//
// Endpoint (confirmed against the live site):
//
//	GET https://topdev.vn/viec-lam/tim-kiem?page=N   (list)
//
// Selectors (live markup, Next.js SSR):
//   - primary card:  <a class="... text-brand-600 ..." href="/viec-lam/<slug>-<id>?src=...">Title</a>
//   - company:       the following <span class="... text-text-500 ...">Company</span>
//   - city:          the following <span class="line-clamp-1">City</span>
//   - fallbacks:     __NEXT_DATA__ JSON payload, then class-agnostic /viec-lam/<slug>-<id> anchors.
//
// The job id is the trailing number of the detail URL.
package topdev

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const name = "topdev"

var (
	itemRe          = regexp.MustCompile(`(?s)<a class="[^"]*text-brand-600[^"]*" href="/viec-lam/([^"?]+)-(\d+)(?:\?[^"]*)?">([^<]+)</a>\s*<span class="[^"]*text-text-500[^"]*">([^<]*)</span>.*?<span class="line-clamp-1">\s*([^<]*?)\s*</span>`)
	nextDataRe      = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	fallbackLinkRe  = regexp.MustCompile(`(?is)<a\b[^>]*\bhref=["']([^"'#]*?/viec-lam/([^"'?#/]+)-(\d+)(?:\?[^"']*)?)["'][^>]*>(.*?)</a>`)
	companyLinkRe   = regexp.MustCompile(`(?is)<a\b[^>]*\bhref=["'][^"']*/nha-tuyen-dung/[^"']*["'][^>]*>(.*?)</a>`)
	immediateSpanRe = regexp.MustCompile(`(?is)^\s*<span\b[^>]*>(.*?)</span>`)
	htmlTagRe       = regexp.MustCompile(`(?s)<[^>]+>`)
	detailRe        = regexp.MustCompile(`(?s)<h1 class="job-detail-title">([^<]+)</h1>\s*<div class="job-detail-company">([^<]+)</div>\s*<div class="job-detail-city">([^<]+)</div>\s*<time datetime="([^"]+)">[^<]*</time>\s*<div class="job-detail-body">([^<]+)</div>`)
)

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
	seen := make(map[string]struct{})
	for page := 1; page <= maxPages; page++ {
		u := fmt.Sprintf("%s/viec-lam/tim-kiem?page=%d", a.baseURL, page)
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
			// Empty or repeated page: stop pagination immediately.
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

func parseList(body, baseURL string) ([]crawler.RawJob, bool, error) {
	// 1. Primary selector matching TopDev SSR job cards.
	var out []crawler.RawJob
	seen := make(map[string]struct{})
	for _, m := range itemRe.FindAllStringSubmatch(body, -1) {
		if len(m) < 6 {
			continue
		}
		slug := strings.TrimSpace(m[1])
		id := strings.TrimSpace(m[2])
		if _, dup := seen[id]; dup {
			continue
		}
		u, err := crawler.ResolveURL(baseURL, "/viec-lam/"+slug+"-"+id)
		if err != nil {
			continue
		}
		seen[id] = struct{}{}
		title := html.UnescapeString(strings.TrimSpace(m[3]))
		company := html.UnescapeString(strings.TrimSpace(m[4]))
		city := html.UnescapeString(strings.TrimSpace(m[5]))
		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: id,
			URL:         u,
			Title:       title,
			CompanyRaw:  company,
			City:        city,
			Body:        formatBody(title, company),
		})
	}
	if len(out) > 0 {
		return out, true, nil
	}

	// 2. Fallback: Next.js __NEXT_DATA__ JSON payload if present.
	if nextJobs := parseNextDataJobs(body, baseURL); len(nextJobs) > 0 {
		return nextJobs, true, nil
	}

	// 3. Fallback: class-agnostic /viec-lam/<slug>-<id> anchor extraction.
	if linkJobs := parseFallbackLinks(body, baseURL); len(linkJobs) > 0 {
		return linkJobs, true, nil
	}

	// TopDev paginates client-side without stable next-link hrefs; an empty page stops the loop.
	return nil, false, nil
}

func formatBody(title, company string) string {
	if company != "" {
		return title + " at " + company
	}
	return title
}

func cleanHTMLText(s string) string {
	stripped := htmlTagRe.ReplaceAllString(s, " ")
	unescaped := html.UnescapeString(stripped)
	return strings.Join(strings.Fields(strings.TrimSpace(unescaped)), " ")
}

func parseNextDataJobs(body, baseURL string) []crawler.RawJob {
	m := nextDataRe.FindStringSubmatch(body)
	if len(m) < 2 {
		return nil
	}
	var root any
	if err := json.Unmarshal([]byte(m[1]), &root); err != nil {
		return nil
	}
	var out []crawler.RawJob
	seen := make(map[string]struct{})
	walkNextData(root, baseURL, seen, &out)
	return out
}

func walkNextData(node any, baseURL string, seen map[string]struct{}, out *[]crawler.RawJob) {
	switch v := node.(type) {
	case []any:
		for _, elem := range v {
			walkNextData(elem, baseURL, seen, out)
		}
	case map[string]any:
		if job, ok := extractJobFromMap(v, baseURL); ok {
			if _, dup := seen[job.SourceJobID]; !dup {
				seen[job.SourceJobID] = struct{}{}
				*out = append(*out, job)
			}
			return
		}
		for _, val := range v {
			walkNextData(val, baseURL, seen, out)
		}
	}
}

func extractJobFromMap(m map[string]any, baseURL string) (crawler.RawJob, bool) {
	id := stringID(m["id"])
	if id == "" {
		return crawler.RawJob{}, false
	}
	title := strings.TrimSpace(stringField(m, "title"))
	if title == "" {
		return crawler.RawJob{}, false
	}
	rawURL := strings.TrimSpace(stringField(m, "detail_url"))
	if rawURL == "" {
		rawURL = strings.TrimSpace(stringField(m, "url"))
	}
	if rawURL == "" {
		if slug := strings.TrimSpace(stringField(m, "slug")); slug != "" {
			if strings.HasSuffix(slug, "-"+id) {
				rawURL = "/viec-lam/" + slug
			} else {
				rawURL = "/viec-lam/" + slug + "-" + id
			}
		}
	}
	if rawURL == "" {
		return crawler.RawJob{}, false
	}
	if idx := strings.IndexByte(rawURL, '?'); idx != -1 {
		rawURL = rawURL[:idx]
	}
	resolved, err := crawler.ResolveURL(baseURL, rawURL)
	if err != nil {
		return crawler.RawJob{}, false
	}
	parsedURL, err := url.Parse(resolved)
	if err != nil || (!strings.HasPrefix(parsedURL.Path, "/viec-lam/") && !strings.HasPrefix(parsedURL.Path, "/detail-jobs/")) {
		return crawler.RawJob{}, false
	}

	company := extractCompanyField(m)
	city := extractCityField(m)
	jobBody := strings.TrimSpace(stringField(m, "content"))
	if jobBody == "" {
		jobBody = strings.TrimSpace(stringField(m, "description"))
	}
	if jobBody == "" {
		jobBody = formatBody(title, company)
	}
	return crawler.RawJob{
		Source:      name,
		SourceJobID: id,
		URL:         resolved,
		Title:       html.UnescapeString(title),
		CompanyRaw:  html.UnescapeString(company),
		City:        html.UnescapeString(city),
		Body:        jobBody,
	}, true
}

func stringID(v any) string {
	switch x := v.(type) {
	case float64:
		if x > 0 && x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
	case string:
		s := strings.TrimSpace(x)
		if s != "" {
			if _, err := strconv.ParseInt(s, 10, 64); err == nil {
				return s
			}
		}
	}
	return ""
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func extractCompanyField(m map[string]any) string {
	switch c := m["company"].(type) {
	case string:
		return strings.TrimSpace(c)
	case map[string]any:
		for _, k := range []string{"display_name", "name", "tagline"} {
			if s := strings.TrimSpace(stringField(c, k)); s != "" {
				return s
			}
		}
	}
	return strings.TrimSpace(stringField(m, "company_name"))
}

func extractCityField(m map[string]any) string {
	for _, k := range []string{"city", "location", "address_region_list"} {
		if s := strings.TrimSpace(stringField(m, k)); s != "" {
			return s
		}
	}
	if addr, ok := m["addresses"].(map[string]any); ok {
		if s := strings.TrimSpace(stringField(addr, "address_region_list")); s != "" {
			return s
		}
		if list, ok := addr["address_region_list"].([]any); ok && len(list) > 0 {
			if s, ok := list[0].(string); ok {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func parseFallbackLinks(body, baseURL string) []crawler.RawJob {
	indices := fallbackLinkRe.FindAllStringSubmatchIndex(body, -1)
	if len(indices) == 0 {
		return nil
	}
	var out []crawler.RawJob
	seen := make(map[string]struct{})
	for _, loc := range indices {
		if len(loc) < 10 {
			continue
		}
		rawHref := strings.TrimSpace(body[loc[2]:loc[3]])
		id := strings.TrimSpace(body[loc[6]:loc[7]])
		title := cleanHTMLText(body[loc[8]:loc[9]])
		if id == "" || len([]rune(title)) < 2 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		hrefNoQuery := rawHref
		if q := strings.IndexByte(hrefNoQuery, '?'); q != -1 {
			hrefNoQuery = hrefNoQuery[:q]
		}
		u, err := crawler.ResolveURL(baseURL, hrefNoQuery)
		if err != nil {
			continue
		}
		seen[id] = struct{}{}

		// Opportunistically inspect a short window after the job link for company info.
		windowEnd := loc[1] + 500
		if windowEnd > len(body) {
			windowEnd = len(body)
		}
		window := body[loc[1]:windowEnd]
		if nextJobIdx := strings.Index(window, "/viec-lam/"); nextJobIdx >= 0 {
			window = window[:nextJobIdx]
		}
		company := ""
		if cm := companyLinkRe.FindStringSubmatch(window); len(cm) >= 2 {
			company = cleanHTMLText(cm[1])
		} else if sm := immediateSpanRe.FindStringSubmatch(window); len(sm) >= 2 {
			company = cleanHTMLText(sm[1])
		}

		out = append(out, crawler.RawJob{
			Source:      name,
			SourceJobID: id,
			URL:         u,
			Title:       title,
			CompanyRaw:  company,
			Body:        formatBody(title, company),
		})
	}
	return out
}
