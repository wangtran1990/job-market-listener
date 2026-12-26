// Package topdev implements the crawler.Source adapter for TopDev
// using its public JSON Search API.
//
// Primary endpoint:
//
//	GET https://api.topdev.vn/td/v2/jobs/search/v2?page=N&page_size=50&locale=vi_VN&ordering=jobs_new&...
//
// Fallback endpoint (on page 1 HTTP 403/404):
//
//	GET https://api.topdev.vn/td/v2/jobs?...
package topdev

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const (
	name               = "topdev"
	defaultAPIBaseURL  = "https://api.topdev.vn"
	defaultWebBaseURL  = "https://topdev.vn"
	primarySearchPath  = "/td/v2/jobs/search/v2"
	fallbackSearchPath = "/td/v2/jobs"
	pageSize           = 50
	maxBodyRunes       = 6000

	jobFieldsParam     = "id,title,slug,salary,company,detail_url,job_url,addresses,skills_arr,skills_str,job_levels_str,job_types_str,contract_types_str,experiences_str,published,refreshed,content,responsibilities_original,requirements_original,benefits_original,benefits_v2"
	companyFieldsParam = "display_name,detail_url,website,company_size,industries_arr,industries_str"
)

var (
	ictZone      = time.FixedZone("ICT", 7*3600)
	relSinceViRe = regexp.MustCompile(`(?i)(\d+)\s*(phút|phut|giờ|gio|ngày|ngay|tuần|tuan|tháng|thang|minute|hour|day|week|month)`)
)

type apiResponse struct {
	Data []apiJob        `json:"data"`
	Meta json.RawMessage `json:"meta"`
}

type apiMeta struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	Total       int `json:"total"`
}

type apiJob struct {
	ID                       json.RawMessage `json:"id"`
	Title                    string          `json:"title"`
	Slug                     string          `json:"slug"`
	DetailURL                string          `json:"detail_url"`
	JobURL                   string          `json:"job_url"`
	Salary                   json.RawMessage `json:"salary"`
	Company                  json.RawMessage `json:"company"`
	Addresses                json.RawMessage `json:"addresses"`
	SkillsArr                json.RawMessage `json:"skills_arr"`
	SkillsStr                string          `json:"skills_str"`
	JobLevelsStr             string          `json:"job_levels_str"`
	JobTypesStr              string          `json:"job_types_str"`
	ContractTypesStr         string          `json:"contract_types_str"`
	ExperiencesStr           string          `json:"experiences_str"`
	Published                json.RawMessage `json:"published"`
	Refreshed                json.RawMessage `json:"refreshed"`
	Content                  json.RawMessage `json:"content"`
	ResponsibilitiesOriginal json.RawMessage `json:"responsibilities_original"`
	RequirementsOriginal     json.RawMessage `json:"requirements_original"`
	BenefitsOriginal         json.RawMessage `json:"benefits_original"`
	BenefitsV2               json.RawMessage `json:"benefits_v2"`
}

// Adapter crawls TopDev via its public JSON API.
type Adapter struct {
	fetcher    *crawler.Fetcher
	apiBaseURL string
	webBaseURL string
}

func New(f *crawler.Fetcher) *Adapter {
	return &Adapter{
		fetcher:    f,
		apiBaseURL: defaultAPIBaseURL,
		webBaseURL: defaultWebBaseURL,
	}
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	maxPages := a.fetcher.MaxListPages()
	seen := make(map[string]struct{})
	endpointPath := primarySearchPath
	webBase := strings.TrimRight(a.webBaseURL, "/")
	headers := map[string]string{
		"Origin":  webBase,
		"Referer": webBase + "/jobs/search",
	}

	for page := 1; page <= maxPages; page++ {
		raw, err := a.fetcher.FetchJSON(ctx, a.buildPageURL(endpointPath, page), headers)
		if err != nil {
			var statusErr *crawler.HTTPStatusError
			if page == 1 && endpointPath == primarySearchPath && errors.As(err, &statusErr) &&
				(statusErr.StatusCode == http.StatusForbidden || statusErr.StatusCode == http.StatusNotFound) {
				endpointPath = fallbackSearchPath
				raw, err = a.fetcher.FetchJSON(ctx, a.buildPageURL(endpointPath, page), headers)
			}
			if err != nil {
				return err
			}
		}

		var resp apiResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("topdev decode response: %w", err)
		}
		if len(resp.Data) == 0 {
			break
		}

		meta := decodeMeta(resp.Meta)
		pageUnseen := 0
		pageKnown := 0
		for _, item := range resp.Data {
			rawJob, ok := convertJob(item, a.webBaseURL)
			if !ok {
				continue
			}
			if _, dup := seen[rawJob.SourceJobID]; dup {
				continue
			}
			seen[rawJob.SourceJobID] = struct{}{}
			pageUnseen++
			known, err := emit(rawJob)
			if err != nil {
				return err
			}
			if known {
				pageKnown++
			}
		}
		if pageUnseen == 0 {
			break
		}
		if pageKnown == pageUnseen {
			break
		}
		if meta.LastPage > 0 && page >= meta.LastPage {
			break
		}
	}
	return nil
}

func (a *Adapter) buildPageURL(path string, page int) string {
	q := url.Values{}
	q.Set("page", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(pageSize))
	q.Set("locale", "vi_VN")
	q.Set("ordering", "jobs_new")
	q.Set("fields[job]", jobFieldsParam)
	q.Set("fields[company]", companyFieldsParam)
	return strings.TrimRight(a.apiBaseURL, "/") + path + "?" + q.Encode()
}

func convertJob(j apiJob, webBaseURL string) (crawler.RawJob, bool) {
	id := decodeID(j.ID)
	title := strings.TrimSpace(j.Title)
	if id == "" || title == "" {
		return crawler.RawJob{}, false
	}

	rawURL := strings.TrimSpace(j.DetailURL)
	if rawURL == "" {
		rawURL = strings.TrimSpace(j.JobURL)
	}
	if rawURL == "" {
		if slug := strings.TrimSpace(j.Slug); slug != "" {
			if strings.HasSuffix(slug, "-"+id) {
				rawURL = strings.TrimRight(webBaseURL, "/") + "/detail-jobs/" + slug
			} else {
				rawURL = strings.TrimRight(webBaseURL, "/") + "/detail-jobs/" + slug + "-" + id
			}
		}
	}
	if rawURL == "" {
		return crawler.RawJob{}, false
	}
	resolvedURL, err := crawler.ResolveURL(webBaseURL, rawURL)
	if err != nil {
		return crawler.RawJob{}, false
	}

	company := decodeCompanyName(j.Company)
	city := decodeCity(j.Addresses)
	postedAt := decodePostedAt(j.Published, j.Refreshed)

	return crawler.RawJob{
		Source:      name,
		SourceJobID: id,
		URL:         resolvedURL,
		Title:       title,
		CompanyRaw:  company,
		City:        city,
		Body:        buildJobBody(j, title, company),
		PostedAt:    postedAt,
	}, true
}

func firstJSONByte(raw json.RawMessage) byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0
	}
	return trimmed[0]
}

func decodeMeta(raw json.RawMessage) apiMeta {
	if firstJSONByte(raw) != '{' {
		return apiMeta{}
	}
	var m apiMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return apiMeta{}
	}
	return m
}

func decodeID(raw json.RawMessage) string {
	switch firstJSONByte(raw) {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return strings.TrimSpace(s)
		}
	case 0, 'n', '[', '{':
		return ""
	default:
		var n int64
		if json.Unmarshal(raw, &n) == nil && n > 0 {
			return strconv.FormatInt(n, 10)
		}
		var f float64
		if json.Unmarshal(raw, &f) == nil && f > 0 && f == float64(int64(f)) {
			return strconv.FormatInt(int64(f), 10)
		}
	}
	return ""
}

func decodeScalarString(raw json.RawMessage) string {
	switch firstJSONByte(raw) {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return strings.TrimSpace(s)
		}
	case 0, 'n', '[', '{':
		return ""
	default:
		var num json.Number
		if json.Unmarshal(raw, &num) == nil {
			return strings.TrimSpace(num.String())
		}
	}
	return ""
}

func decodeBoolish(raw json.RawMessage) bool {
	switch firstJSONByte(raw) {
	case 't':
		return true
	case 'f', 0, 'n', '[', '{':
		return false
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			s = strings.TrimSpace(strings.ToLower(s))
			return s == "1" || s == "true" || s == "yes"
		}
	default:
		var n int
		if json.Unmarshal(raw, &n) == nil {
			return n != 0
		}
	}
	return false
}

func decodeStringSlice(raw json.RawMessage) []string {
	switch firstJSONByte(raw) {
	case '[':
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil {
			return nil
		}
		out := make([]string, 0, len(arr))
		for _, elem := range arr {
			if s := decodeScalarString(elem); s != "" {
				out = append(out, s)
			}
		}
		return out
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			var out []string
			for _, part := range strings.Split(s, ",") {
				if p := strings.TrimSpace(part); p != "" {
					out = append(out, p)
				}
			}
			return out
		}
	}
	return nil
}

func decodeCompanyName(raw json.RawMessage) string {
	switch firstJSONByte(raw) {
	case '{':
		var obj struct {
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			if s := strings.TrimSpace(obj.DisplayName); s != "" {
				return s
			}
			return strings.TrimSpace(obj.Name)
		}
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func decodeCity(raw json.RawMessage) string {
	if firstJSONByte(raw) != '{' {
		return ""
	}
	var obj struct {
		AddressRegionArray json.RawMessage `json:"address_region_array"`
		AddressRegionList  json.RawMessage `json:"address_region_list"`
		SortAddresses      json.RawMessage `json:"sort_addresses"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	if arr := decodeStringSlice(obj.AddressRegionArray); len(arr) > 0 {
		return arr[0]
	}
	if list := decodeStringSlice(obj.AddressRegionList); len(list) > 0 {
		return list[0]
	}
	if s := decodeScalarString(obj.SortAddresses); s != "" {
		return s
	}
	if firstJSONByte(obj.SortAddresses) == '[' {
		var items []json.RawMessage
		if json.Unmarshal(obj.SortAddresses, &items) == nil {
			for _, item := range items {
				if s := decodeScalarString(item); s != "" {
					return s
				}
				if firstJSONByte(item) == '{' {
					var a struct {
						City    string `json:"city"`
						Region  string `json:"region"`
						Name    string `json:"name"`
						Address string `json:"address"`
					}
					if json.Unmarshal(item, &a) == nil {
						for _, cand := range []string{a.City, a.Region, a.Name, a.Address} {
							if c := strings.TrimSpace(cand); c != "" {
								return c
							}
						}
					}
				}
			}
		}
	}
	return ""
}

func isHiddenSalaryToken(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || s == "*" || s == "0" {
		return true
	}
	cleaned := strings.NewReplacer("*", "", "-", "", " ", "", "~", "").Replace(s)
	return cleaned == ""
}

func decodeSalaryText(raw json.RawMessage) string {
	switch firstJSONByte(raw) {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			s = strings.TrimSpace(s)
			if !isHiddenSalaryToken(s) {
				return s
			}
		}
		return ""
	case '{':
		var obj struct {
			IsNegotiable json.RawMessage `json:"is_negotiable"`
			Min          json.RawMessage `json:"min"`
			Max          json.RawMessage `json:"max"`
			Currency     string          `json:"currency"`
			Value        string          `json:"value"`
		}
		if json.Unmarshal(raw, &obj) != nil {
			return ""
		}
		val := strings.TrimSpace(obj.Value)
		if !isHiddenSalaryToken(val) {
			return val
		}
		minS := decodeScalarString(obj.Min)
		maxS := decodeScalarString(obj.Max)
		hasMin := !isHiddenSalaryToken(minS)
		hasMax := !isHiddenSalaryToken(maxS)
		cur := strings.TrimSpace(obj.Currency)
		switch {
		case hasMin && hasMax:
			return strings.TrimSpace(fmt.Sprintf("%s - %s %s", minS, maxS, cur))
		case hasMin:
			return strings.TrimSpace(fmt.Sprintf("From %s %s", minS, cur))
		case hasMax:
			return strings.TrimSpace(fmt.Sprintf("Up to %s %s", maxS, cur))
		}
		if decodeBoolish(obj.IsNegotiable) {
			return "Negotiable"
		}
	}
	return ""
}

type dateField struct {
	Date     string `json:"date"`
	Datetime string `json:"datetime"`
	Since    string `json:"since"`
}

func decodeDateField(raw json.RawMessage) dateField {
	switch firstJSONByte(raw) {
	case '{':
		var d dateField
		if json.Unmarshal(raw, &d) == nil {
			return d
		}
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return dateField{Date: strings.TrimSpace(s)}
		}
	}
	return dateField{}
}

func decodePostedAt(publishedRaw, refreshedRaw json.RawMessage) *time.Time {
	pub := decodeDateField(publishedRaw)
	ref := decodeDateField(refreshedRaw)

	for _, cand := range []string{pub.Date, pub.Datetime, ref.Date, ref.Datetime} {
		if t := parseTopDevDate(cand); t != nil {
			return t
		}
	}
	for _, since := range []string{pub.Since, ref.Since} {
		if t := parseRelativeSince(since, time.Now().UTC()); t != nil {
			return t
		}
	}
	return nil
}

func parseTopDevDate(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	// DD-MM-YYYY (TopDev's standard date format, ICT +07:00).
	for _, layout := range []string{"02-01-2006", "02-01-2006 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, ictZone); err == nil {
			u := t.UTC()
			return &u
		}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-07:00",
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

func parseRelativeSince(raw string, now time.Time) *time.Time {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return nil
	}
	if strings.Contains(s, "vừa xong") || strings.Contains(s, "hôm nay") || strings.Contains(s, "just now") || strings.Contains(s, "today") {
		t := now.UTC()
		return &t
	}
	if strings.Contains(s, "hôm qua") || strings.Contains(s, "yesterday") {
		t := now.UTC().Add(-24 * time.Hour)
		return &t
	}
	m := relSinceViRe.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 0 {
		return nil
	}
	var unit time.Duration
	switch strings.ToLower(m[2]) {
	case "phút", "phut", "minute":
		unit = time.Minute
	case "giờ", "gio", "hour":
		unit = time.Hour
	case "ngày", "ngay", "day":
		unit = 24 * time.Hour
	case "tuần", "tuan", "week":
		unit = 7 * 24 * time.Hour
	case "tháng", "thang", "month":
		unit = 30 * 24 * time.Hour
	default:
		return nil
	}
	t := now.UTC().Add(-time.Duration(n) * unit)
	return &t
}

func extractHTMLText(raw json.RawMessage) string {
	switch firstJSONByte(raw) {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return crawler.StripHTML(s)
		}
	case '[':
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) == nil {
			var lines []string
			for _, elem := range arr {
				if s := extractHTMLText(elem); s != "" {
					lines = append(lines, s)
				}
			}
			return strings.Join(lines, "\n")
		}
	case '{':
		var obj map[string]any
		if json.Unmarshal(raw, &obj) == nil {
			var parts []string
			for _, key := range []string{"title", "name", "value", "description", "content"} {
				if v, ok := obj[key].(string); ok {
					if cleaned := crawler.StripHTML(v); cleaned != "" {
						parts = append(parts, cleaned)
					}
				}
			}
			return strings.Join(parts, ": ")
		}
	}
	return ""
}

func buildJobBody(j apiJob, title, company string) string {
	var parts []string
	if company != "" {
		parts = append(parts, title+" at "+company)
	} else {
		parts = append(parts, title)
	}

	if v := strings.TrimSpace(j.JobLevelsStr); v != "" {
		parts = append(parts, "Level: "+v)
	}
	if v := strings.TrimSpace(j.JobTypesStr); v != "" {
		parts = append(parts, "Job Type: "+v)
	}
	if v := strings.TrimSpace(j.ExperiencesStr); v != "" {
		parts = append(parts, "Experience: "+v)
	}
	if v := strings.TrimSpace(j.ContractTypesStr); v != "" {
		parts = append(parts, "Contract: "+v)
	}
	if sal := decodeSalaryText(j.Salary); sal != "" {
		parts = append(parts, "Salary: "+sal)
	}

	skills := decodeStringSlice(j.SkillsArr)
	if len(skills) > 0 {
		parts = append(parts, "Skills: "+strings.Join(skills, ", "))
	} else if s := strings.TrimSpace(j.SkillsStr); s != "" {
		parts = append(parts, "Skills: "+s)
	}

	resp := extractHTMLText(j.ResponsibilitiesOriginal)
	if resp == "" {
		resp = extractHTMLText(j.Content)
	}
	if resp != "" {
		parts = append(parts, "Responsibilities:\n"+resp)
	}
	if req := extractHTMLText(j.RequirementsOriginal); req != "" {
		parts = append(parts, "Requirements:\n"+req)
	}
	benefits := extractHTMLText(j.BenefitsV2)
	if benefits == "" {
		benefits = extractHTMLText(j.BenefitsOriginal)
	}
	if benefits != "" {
		parts = append(parts, "Benefits:\n"+benefits)
	}

	return truncateRunes(strings.Join(parts, "\n\n"), maxBodyRunes)
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
