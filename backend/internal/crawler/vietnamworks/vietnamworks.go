// Package vietnamworks implements the crawler.Source adapter for VietnamWorks
// using its public JSON Search API.
//
// Endpoint:
//
//	POST https://ms.vietnamworks.com/job-search/v1.0/search
//
// Filtered to IT/Telecom (jobFunction parentId=5) with 0-based pagination (hitsPerPage=50).
package vietnamworks

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"job-market-listener/backend/internal/crawler"
)

const (
	name                     = "vietnamworks"
	defaultAPIURL            = "https://ms.vietnamworks.com/job-search/v1.0/search"
	defaultWebBaseURL        = "https://www.vietnamworks.com"
	hitsPerPage              = 50
	maxBodyRunes             = 6000
	itJobFunctionFilterValue = `[{"parentId":5,"childrenIds":[-1]}]`
)

var retrieveFields = []string{
	"jobId", "jobTitle", "jobUrl", "alias", "companyName", "isAnonymous",
	"approvedOn", "onlineOn", "createdOn", "expiredOn",
	"workingLocations", "address", "typeWorkingId",
	"jobLevel", "jobLevelVI", "groupJobFunctionsV3", "industriesV3",
	"skills", "isSalaryVisible", "salaryMin", "salaryMax", "salaryCurrency",
	"salaryPeriodId", "prettySalary", "jobDescription", "jobRequirement", "benefits",
}

type searchFilter struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

type searchRequest struct {
	UserID         int            `json:"userId"`
	Query          string         `json:"query"`
	Filter         []searchFilter `json:"filter"`
	Ranges         []any          `json:"ranges"`
	Order          []any          `json:"order"`
	HitsPerPage    int            `json:"hitsPerPage"`
	Page           int            `json:"page"`
	RetrieveFields []string       `json:"retrieveFields"`
}

type searchResponse struct {
	Meta struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		NbHits  int    `json:"nbHits"`
		NbPages int    `json:"nbPages"`
		Page    int    `json:"page"`
	} `json:"meta"`
	Data []apiJob `json:"data"`
}

type apiSkill struct {
	SkillName string `json:"skillName"`
}

func (s *apiSkill) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		s.SkillName = str
		return nil
	}
	var obj struct {
		SkillName string `json:"skillName"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil
	}
	s.SkillName = obj.SkillName
	if s.SkillName == "" {
		s.SkillName = obj.Name
	}
	return nil
}

type apiBenefit struct {
	BenefitName   string `json:"benefitName"`
	BenefitNameVI string `json:"benefitNameVI"`
	BenefitValue  string `json:"benefitValue"`
}

type apiJob struct {
	JobID            int64  `json:"jobId"`
	JobTitle         string `json:"jobTitle"`
	JobURL           string `json:"jobUrl"`
	Alias            string `json:"alias"`
	CompanyName      string `json:"companyName"`
	IsAnonymous      bool   `json:"isAnonymous"`
	ApprovedOn       string `json:"approvedOn"`
	OnlineOn         string `json:"onlineOn"`
	CreatedOn        string `json:"createdOn"`
	ExpiredOn        string `json:"expiredOn"`
	WorkingLocations []struct {
		CityName   string `json:"cityName"`
		CityNameVI string `json:"cityNameVI"`
	} `json:"workingLocations"`
	Address         string       `json:"address"`
	JobLevel        string       `json:"jobLevel"`
	JobLevelVI      string       `json:"jobLevelVI"`
	Skills          []apiSkill   `json:"skills"`
	IsSalaryVisible bool         `json:"isSalaryVisible"`
	SalaryMin       float64      `json:"salaryMin"`
	SalaryMax       float64      `json:"salaryMax"`
	SalaryCurrency  string       `json:"salaryCurrency"`
	PrettySalary    string       `json:"prettySalary"`
	JobDescription  string       `json:"jobDescription"`
	JobRequirement  string       `json:"jobRequirement"`
	Benefits        []apiBenefit `json:"benefits"`
}

// Adapter crawls VietnamWorks via its JSON Search API.
type Adapter struct {
	fetcher    *crawler.Fetcher
	apiURL     string
	webBaseURL string
}

// New builds a VietnamWorks adapter.
func New(f *crawler.Fetcher) *Adapter {
	return &Adapter{
		fetcher:    f,
		apiURL:     defaultAPIURL,
		webBaseURL: defaultWebBaseURL,
	}
}

func (a *Adapter) Name() string { return name }

func (a *Adapter) Crawl(ctx context.Context, emit func(crawler.RawJob) (known bool, err error)) error {
	maxPages := a.fetcher.MaxListPages()
	seen := make(map[string]struct{})
	webBase := strings.TrimRight(a.webBaseURL, "/")
	headers := map[string]string{
		"Origin":  webBase,
		"Referer": webBase + "/",
	}

	for page := 0; page < maxPages; page++ {
		payload, err := buildSearchPayload(page)
		if err != nil {
			return fmt.Errorf("vietnamworks marshal search request: %w", err)
		}
		raw, err := a.fetcher.PostJSON(ctx, a.apiURL, payload, headers)
		if err != nil {
			return err
		}
		var resp searchResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("vietnamworks decode response: %w", err)
		}
		if resp.Meta.Code != 0 && resp.Meta.Code != 200 {
			return fmt.Errorf("vietnamworks api error: code=%d message=%s", resp.Meta.Code, resp.Meta.Message)
		}
		if len(resp.Data) == 0 {
			break
		}

		pageUnseen := 0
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
			// VietnamWorks pins priority/sponsored jobs to early pages regardless of sort order,
			// so we must NOT stop on an all-known page; unchanged jobs are already skipped
			// cheaply by content_hash in the runner.
			if _, err := emit(rawJob); err != nil {
				return err
			}
		}
		if pageUnseen == 0 {
			break
		}
		if resp.Meta.NbPages > 0 && page+1 >= resp.Meta.NbPages {
			break
		}
	}
	return nil
}

func buildSearchPayload(page int) ([]byte, error) {
	req := searchRequest{
		UserID: 0,
		Query:  "",
		Filter: []searchFilter{
			{Field: "jobFunction", Value: itJobFunctionFilterValue},
		},
		Ranges:         []any{},
		Order:          []any{},
		HitsPerPage:    hitsPerPage,
		Page:           page,
		RetrieveFields: retrieveFields,
	}
	return json.Marshal(req)
}

func convertJob(j apiJob, webBaseURL string) (crawler.RawJob, bool) {
	if j.JobID <= 0 {
		return crawler.RawJob{}, false
	}
	company := strings.TrimSpace(j.CompanyName)
	if j.IsAnonymous || company == "" || strings.EqualFold(company, "Vietnamworks' Client") {
		return crawler.RawJob{}, false
	}
	title := strings.TrimSpace(j.JobTitle)
	if title == "" {
		return crawler.RawJob{}, false
	}

	rawURL := strings.TrimSpace(j.JobURL)
	if rawURL == "" {
		if alias := strings.TrimSpace(j.Alias); alias != "" {
			rawURL = fmt.Sprintf("%s/%s-%d-jv", strings.TrimRight(webBaseURL, "/"), alias, j.JobID)
		}
	}
	if rawURL == "" {
		return crawler.RawJob{}, false
	}
	resolvedURL, err := crawler.ResolveURL(webBaseURL, rawURL)
	if err != nil {
		return crawler.RawJob{}, false
	}

	city := pickCity(j)
	postedAt := parseJobDate(j.ApprovedOn)
	if postedAt == nil {
		postedAt = parseJobDate(j.OnlineOn)
	}
	if postedAt == nil {
		postedAt = parseJobDate(j.CreatedOn)
	}

	return crawler.RawJob{
		Source:      name,
		SourceJobID: strconv.FormatInt(j.JobID, 10),
		URL:         resolvedURL,
		Title:       title,
		CompanyRaw:  company,
		City:        city,
		Body:        buildJobBody(j, title, company),
		PostedAt:    postedAt,
	}, true
}

func pickCity(j apiJob) string {
	for _, loc := range j.WorkingLocations {
		if c := strings.TrimSpace(loc.CityName); c != "" {
			return c
		}
		if c := strings.TrimSpace(loc.CityNameVI); c != "" {
			return c
		}
	}
	return ""
}

func buildJobBody(j apiJob, title, company string) string {
	var parts []string
	parts = append(parts, title+" at "+company)

	level := strings.TrimSpace(j.JobLevel)
	if level == "" {
		level = strings.TrimSpace(j.JobLevelVI)
	}
	if level != "" {
		parts = append(parts, "Level: "+level)
	}

	if sal := formatSalary(j); sal != "" {
		parts = append(parts, "Salary: "+sal)
	}

	var skills []string
	for _, s := range j.Skills {
		if sn := strings.TrimSpace(s.SkillName); sn != "" {
			skills = append(skills, sn)
		}
	}
	if len(skills) > 0 {
		parts = append(parts, "Skills: "+strings.Join(skills, ", "))
	}

	if desc := crawler.StripHTML(j.JobDescription); desc != "" {
		parts = append(parts, "Job Description:\n"+desc)
	}
	if req := crawler.StripHTML(j.JobRequirement); req != "" {
		parts = append(parts, "Requirements:\n"+req)
	}
	var benefitLines []string
	for _, b := range j.Benefits {
		bName := strings.TrimSpace(b.BenefitName)
		if bName == "" {
			bName = strings.TrimSpace(b.BenefitNameVI)
		}
		bVal := crawler.StripHTML(b.BenefitValue)
		switch {
		case bName != "" && bVal != "":
			benefitLines = append(benefitLines, bName+": "+bVal)
		case bVal != "":
			benefitLines = append(benefitLines, bVal)
		case bName != "":
			benefitLines = append(benefitLines, bName)
		}
	}
	if len(benefitLines) > 0 {
		parts = append(parts, "Benefits:\n"+strings.Join(benefitLines, "\n"))
	}

	return truncateRunes(strings.Join(parts, "\n\n"), maxBodyRunes)
}

func formatSalary(j apiJob) string {
	if ps := strings.TrimSpace(j.PrettySalary); ps != "" {
		return ps
	}
	if !j.IsSalaryVisible || (j.SalaryMin <= 0 && j.SalaryMax <= 0) {
		return ""
	}
	cur := strings.TrimSpace(j.SalaryCurrency)
	if cur == "" {
		cur = "USD"
	}
	switch {
	case j.SalaryMin > 0 && j.SalaryMax > 0:
		return fmt.Sprintf("%.0f - %.0f %s", j.SalaryMin, j.SalaryMax, cur)
	case j.SalaryMin > 0:
		return fmt.Sprintf("From %.0f %s", j.SalaryMin, cur)
	default:
		return fmt.Sprintf("Up to %.0f %s", j.SalaryMax, cur)
	}
}

func parseJobDate(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-07:00",
		"2006-01-02T15:04:05-0700",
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
