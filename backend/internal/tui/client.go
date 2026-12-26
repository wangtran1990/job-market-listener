// Package tui implements the Bubble Tea terminal user interface for JML.
// It acts strictly as a thin REST client communicating with `jml serve` over /api/*.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// MaxCVSizeBytes is the maximum allowed CV upload size (5 MB).
	MaxCVSizeBytes int64 = 5 << 20

	maxResponseBodyBytes int64 = 4 << 20
	stdHTTPTimeout             = 15 * time.Second
	cvMatchHTTPTimeout         = 180 * time.Second
	crawlHTTPTimeout           = 45 * time.Minute
)

// HealthFeatures mirrors the feature flags in GET /api/healthz.
type HealthFeatures struct {
	CVMatch        bool `json:"cv_match"`
	InProcessCrawl bool `json:"in_process_crawl"`
}

// HealthResponse mirrors GET /api/healthz.
type HealthResponse struct {
	Status   string          `json:"status"`
	DB       string          `json:"db"`
	Features *HealthFeatures `json:"features,omitempty"`
}

// TrendsSummaryResponse mirrors GET /api/trends/summary.
type TrendsSummaryResponse struct {
	Period           string   `json:"period"`
	CurrentJobs      int64    `json:"current_jobs"`
	PrevJobs         int64    `json:"prev_jobs"`
	PctChange        *float64 `json:"pct_change"`
	AvgSalaryVND     *int64   `json:"avg_salary_vnd"`
	PrevAvgSalaryVND *int64   `json:"prev_avg_salary_vnd"`
	RemoteRatio      float64  `json:"remote_ratio"`
	HybridRatio      float64  `json:"hybrid_ratio"`
	OnsiteRatio      float64  `json:"onsite_ratio"`
}

// SkillTrendItem mirrors a skill trend row.
type SkillTrendItem struct {
	Skill        string   `json:"skill"`
	CurrentCount int64    `json:"current_count"`
	PrevCount    int64    `json:"prev_count"`
	PctChange    *float64 `json:"pct_change"`
}

// TrendsSkillsResponse mirrors GET /api/trends/skills.
type TrendsSkillsResponse struct {
	Period string           `json:"period"`
	Items  []SkillTrendItem `json:"items"`
}

// TrendSeriesPoint mirrors a point in GET /api/trends/series.
type TrendSeriesPoint struct {
	Period       string `json:"period"`
	JobCount     int64  `json:"job_count"`
	AvgSalaryVND *int64 `json:"avg_salary_vnd"`
}

// TrendsSeriesResponse mirrors GET /api/trends/series.
type TrendsSeriesResponse struct {
	Period string             `json:"period"`
	Points []TrendSeriesPoint `json:"points"`
}

// SourceLinkDTO mirrors a job's external source link.
type SourceLinkDTO struct {
	Source string `json:"source"`
	URL    string `json:"url"`
}

// JobSummaryDTO mirrors normalized job summary metrics (never raw JD).
type JobSummaryDTO struct {
	ID               int64      `json:"id"`
	Title            string     `json:"title"`
	Company          string     `json:"company"`
	Role             *string    `json:"role"`
	Level            *string    `json:"level"`
	Skills           []string   `json:"skills"`
	SalaryMinVND     *int64     `json:"salary_min_vnd"`
	SalaryMaxVND     *int64     `json:"salary_max_vnd"`
	SalaryNegotiable bool       `json:"salary_negotiable"`
	City             *string    `json:"city"`
	WorkMode         *string    `json:"work_mode"`
	Sources          []string   `json:"sources"`
	PostedAt         *time.Time `json:"posted_at"`
	LastSeenAt       time.Time  `json:"last_seen_at"`
}

// JobDetailDTO mirrors GET /api/jobs/{id}.
type JobDetailDTO struct {
	JobSummaryDTO
	SalaryMin      *float64        `json:"salary_min"`
	SalaryMax      *float64        `json:"salary_max"`
	SalaryCurrency *string         `json:"salary_currency"`
	District       *string         `json:"district"`
	ExpYearsMin    *int16          `json:"exp_years_min"`
	ExpYearsMax    *int16          `json:"exp_years_max"`
	LanguageReq    []string        `json:"language_req"`
	Domain         *string         `json:"domain"`
	Summary        *string         `json:"summary"`
	FirstSeenAt    time.Time       `json:"first_seen_at"`
	SourceLinks    []SourceLinkDTO `json:"source_links"`
}

// JobsListResponse mirrors GET /api/jobs.
type JobsListResponse struct {
	Items    []JobSummaryDTO `json:"items"`
	Total    int64           `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

// FacetsResponse mirrors GET /api/facets.
type FacetsResponse struct {
	Cities    []string `json:"cities"`
	Roles     []string `json:"roles"`
	Levels    []string `json:"levels"`
	Sources   []string `json:"sources"`
	WorkModes []string `json:"work_modes"`
	Skills    []string `json:"skills"`
}

// CVMatchFilterDTO mirrors CV match filter payload.
type CVMatchFilterDTO struct {
	PostedWithin int     `json:"posted_within"`
	City         *string `json:"city,omitempty"`
	WorkMode     *string `json:"work_mode,omitempty"`
	Level        *string `json:"level,omitempty"`
	Role         *string `json:"role,omitempty"`
	Source       *string `json:"source,omitempty"`
	MinSalary    *int64  `json:"min_salary,omitempty"`
}

// CVMatchItemDTO mirrors a CV match item.
type CVMatchItemDTO struct {
	Job           JobSummaryDTO   `json:"job"`
	MatchScore    int             `json:"match_score"`
	MatchReasons  []string        `json:"match_reasons"`
	SkillGaps     []string        `json:"skill_gaps"`
	CVSuggestions []string        `json:"cv_suggestions"`
	SourceLinks   []SourceLinkDTO `json:"source_links"`
}

// CVMatchResponse mirrors POST /api/cv/match.
type CVMatchResponse struct {
	Filters        CVMatchFilterDTO `json:"filters"`
	CandidateCount int              `json:"candidate_count"`
	Items          []CVMatchItemDTO `json:"items"`
}

// CrawlRunDTO mirrors GET /api/crawl/runs items.
type CrawlRunDTO struct {
	ID              int64      `json:"id"`
	Source          string     `json:"source"`
	Status          string     `json:"status"`
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	DurationSeconds int64      `json:"duration_seconds"`
	FetchedCount    int        `json:"fetched_count"`
	NewCount        int        `json:"new_count"`
	UpdatedCount    int        `json:"updated_count"`
	SkippedCount    int        `json:"skipped_count"`
	FailedCount     int        `json:"failed_count"`
	ErrorSummary    *string    `json:"error_summary"`
}

// CrawlTriggerRequest mirrors POST /api/crawl/trigger request body.
type CrawlTriggerRequest struct {
	Sources []string `json:"sources,omitempty"`
}

// CrawlTriggerResponse mirrors POST /api/crawl/trigger response.
type CrawlTriggerResponse struct {
	Started bool     `json:"started"`
	Sources []string `json:"sources"`
	Message string   `json:"message"`
}

// LLMUsageDTO mirrors daily LLM token usage rows.
type LLMUsageDTO struct {
	Day              string `json:"day"`
	Purpose          string `json:"purpose"`
	Model            string `json:"model"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Requests         int    `json:"requests"`
}

// ActiveWorkerDTO mirrors an active pipeline worker snapshot.
type ActiveWorkerDTO struct {
	PostingID      int64     `json:"posting_id"`
	Source         string    `json:"source"`
	Title          string    `json:"title"`
	Step           string    `json:"step"`
	StartedAt      time.Time `json:"started_at"`
	ElapsedSeconds int64     `json:"elapsed_seconds"`
}

// CrawlProgressDTO mirrors crawler runtime progress.
type CrawlProgressDTO struct {
	Active           bool       `json:"active"`
	Stage            string     `json:"stage"`
	StartedAt        *time.Time `json:"started_at"`
	ElapsedSeconds   int64      `json:"elapsed_seconds"`
	TotalSources     int        `json:"total_sources"`
	CompletedSources int        `json:"completed_sources"`
	ActiveSources    []string   `json:"active_sources"`
	LastFinishedAt   *time.Time `json:"last_finished_at"`
}

// PipelineProgressDTO mirrors pipeline runtime progress and throughput metrics.
type PipelineProgressDTO struct {
	Active             bool              `json:"active"`
	Stage              string            `json:"stage"`
	TotalPostings      int64             `json:"total_postings"`
	CompletedPostings  int64             `json:"completed_postings"`
	RemainingPostings  int64             `json:"remaining_postings"`
	DedupPending       int64             `json:"dedup_pending"`
	DedupLinked        int64             `json:"dedup_linked"`
	DedupFailed        int64             `json:"dedup_failed"`
	CanonicalJobsCount int64             `json:"canonical_jobs_count"`
	ProgressPct        float64           `json:"progress_pct"`
	StartedAt          *time.Time        `json:"started_at"`
	ElapsedSeconds     int64             `json:"elapsed_seconds"`
	LastFinishedAt     *time.Time        `json:"last_finished_at"`
	SessionProcessed   int64             `json:"session_processed"`
	SessionFailed      int64             `json:"session_failed"`
	ItemsPerMinute     float64           `json:"items_per_minute"`
	ETASeconds         *int64            `json:"eta_seconds"`
	ActiveWorkers      int               `json:"active_workers"`
	WorkerCapacity     int               `json:"worker_capacity"`
	CurrentItems       []ActiveWorkerDTO `json:"current_items"`
	LastError          *string           `json:"last_error"`
	LastErrorAt        *time.Time        `json:"last_error_at"`
	NextScheduledCrawl *time.Time        `json:"next_scheduled_crawl"`
	ServerTime         time.Time         `json:"server_time"`
}

// PipelineStatusResponse mirrors GET /api/pipeline/status.
type PipelineStatusResponse struct {
	Pending          int64               `json:"pending"`
	Processing       int64               `json:"processing"`
	Done             int64               `json:"done"`
	Failed           int64               `json:"failed"`
	Dead             int64               `json:"dead"`
	DailyTokensUsed  int64               `json:"daily_tokens_used"`
	DailyTokenBudget int64               `json:"daily_token_budget"`
	LLMUsage         []LLMUsageDTO       `json:"llm_usage"`
	Progress         PipelineProgressDTO `json:"progress"`
	Crawl            CrawlProgressDTO    `json:"crawl"`
}

// SourceConfigDTO mirrors GET/PATCH /api/sources.
type SourceConfigDTO struct {
	Source    string    `json:"source"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SourcePatchRequest mirrors PATCH /api/sources request body.
type SourcePatchRequest struct {
	Source  string `json:"source"`
	Enabled bool   `json:"enabled"`
}

// RetryDeadResponse mirrors POST /api/pipeline/retry-dead response.
type RetryDeadResponse struct {
	Retried int64 `json:"retried"`
}

// ErrorResponse mirrors API error JSON payloads.
type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// JobsQuery holds query parameters for GET /api/jobs.
type JobsQuery struct {
	Query        string
	City         string
	Role         string
	Level        string
	WorkMode     string
	Source       string
	Skill        string
	MinSalary    int64
	PostedWithin int
	Sort         string
	Page         int
	PageSize     int
}

// APIError represents an HTTP error returned by the JML API.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("HTTP %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

// IsUnauthorized reports whether the error is 401 Unauthorized.
func IsUnauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusUnauthorized
}

// IsForbidden reports whether the error is 403 Forbidden.
func IsForbidden(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusForbidden
}

// IsConflict reports whether the error is 409 Conflict.
func IsConflict(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusConflict
}

// IsAdminDisabled reports whether the error indicates admin endpoints are disabled (503).
func IsAdminDisabled(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusServiceUnavailable &&
		(ae.Code == "admin_disabled" || strings.Contains(strings.ToLower(ae.Message), "admin"))
}

// Client is a thread-safe REST client for `jml serve`.
type Client struct {
	baseURL     string
	mu          sync.RWMutex
	token       string
	stdClient   *http.Client
	cvClient    *http.Client
	crawlClient *http.Client
}

// NewClient creates a new REST client for the given base URL and optional admin token.
func NewClient(baseURL, token string) *Client {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		u = "http://127.0.0.1:8080"
	}
	return &Client{
		baseURL: u,
		token:   strings.TrimSpace(token),
		stdClient: &http.Client{
			Timeout: stdHTTPTimeout,
		},
		cvClient: &http.Client{
			Timeout: cvMatchHTTPTimeout,
		},
		crawlClient: &http.Client{
			Timeout: crawlHTTPTimeout,
		},
	}
}

// BaseURL returns the configured API base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// SetToken updates the in-memory admin bearer token.
func (c *Client) SetToken(tok string) {
	c.mu.Lock()
	c.token = strings.TrimSpace(tok)
	c.mu.Unlock()
}

// HasToken reports whether an in-memory admin token is currently set.
func (c *Client) HasToken() bool {
	c.mu.RLock()
	has := c.token != ""
	c.mu.RUnlock()
	return has
}

func (c *Client) getToken() string {
	c.mu.RLock()
	tok := c.token
	c.mu.RUnlock()
	return tok
}

func (c *Client) doJSON(ctx context.Context, hc *http.Client, method, path string, reqBody any, respOut any, admin bool) error {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if admin {
		if tok := c.getToken(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var er ErrorResponse
		_ = json.Unmarshal(raw, &er)
		msg := strings.TrimSpace(er.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Code:       er.Code,
			Message:    msg,
		}
	}

	if respOut != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, respOut); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// Healthz calls GET /api/healthz.
func (c *Client) Healthz(ctx context.Context) (HealthResponse, error) {
	var out HealthResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/healthz", nil, &out, false)
	return out, err
}

// TrendsSummary calls GET /api/trends/summary.
func (c *Client) TrendsSummary(ctx context.Context, period string) (TrendsSummaryResponse, error) {
	q := url.Values{}
	if period != "" {
		q.Set("period", period)
	}
	var out TrendsSummaryResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/trends/summary?"+q.Encode(), nil, &out, false)
	return out, err
}

// TrendsSkills calls GET /api/trends/skills.
func (c *Client) TrendsSkills(ctx context.Context, period string, limit int, role, level string) (TrendsSkillsResponse, error) {
	q := url.Values{}
	if period != "" {
		q.Set("period", period)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if role != "" {
		q.Set("role", role)
	}
	if level != "" {
		q.Set("level", level)
	}
	var out TrendsSkillsResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/trends/skills?"+q.Encode(), nil, &out, false)
	return out, err
}

// TrendsSeries calls GET /api/trends/series.
func (c *Client) TrendsSeries(ctx context.Context, period, from string) (TrendsSeriesResponse, error) {
	q := url.Values{}
	if period != "" {
		q.Set("period", period)
	}
	if from != "" {
		q.Set("from", from)
	}
	var out TrendsSeriesResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/trends/series?"+q.Encode(), nil, &out, false)
	return out, err
}

// ListJobs calls GET /api/jobs.
func (c *Client) ListJobs(ctx context.Context, jq JobsQuery) (JobsListResponse, error) {
	q := url.Values{}
	if jq.Query != "" {
		q.Set("q", jq.Query)
	}
	if jq.City != "" {
		q.Set("city", jq.City)
	}
	if jq.Role != "" {
		q.Set("role", jq.Role)
	}
	if jq.Level != "" {
		q.Set("level", jq.Level)
	}
	if jq.WorkMode != "" {
		q.Set("work_mode", jq.WorkMode)
	}
	if jq.Source != "" {
		q.Set("source", jq.Source)
	}
	if jq.Skill != "" {
		q.Set("skill", jq.Skill)
	}
	if jq.MinSalary > 0 {
		q.Set("min_salary", strconv.FormatInt(jq.MinSalary, 10))
	}
	if jq.PostedWithin > 0 {
		q.Set("posted_within", strconv.Itoa(jq.PostedWithin))
	}
	if jq.Sort != "" {
		q.Set("sort", jq.Sort)
	}
	if jq.Page > 0 {
		q.Set("page", strconv.Itoa(jq.Page))
	}
	if jq.PageSize > 0 {
		q.Set("page_size", strconv.Itoa(jq.PageSize))
	}
	var out JobsListResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/jobs?"+q.Encode(), nil, &out, false)
	return out, err
}

// GetJobDetail calls GET /api/jobs/{id}.
func (c *Client) GetJobDetail(ctx context.Context, id int64) (JobDetailDTO, error) {
	var out JobDetailDTO
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, fmt.Sprintf("/api/jobs/%d", id), nil, &out, false)
	return out, err
}

// Facets calls GET /api/facets.
func (c *Client) Facets(ctx context.Context) (FacetsResponse, error) {
	var out FacetsResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/facets", nil, &out, false)
	return out, err
}

// MatchCV uploads a validated CV file via multipart/form-data to POST /api/cv/match.
func (c *Client) MatchCV(ctx context.Context, path string, filters CVMatchFilterDTO) (CVMatchResponse, error) {
	expanded := ExpandHome(path)
	if _, _, err := ValidateCVFile(expanded); err != nil {
		return CVMatchResponse{}, err
	}

	f, err := os.Open(expanded)
	if err != nil {
		return CVMatchResponse{}, fmt.Errorf("mở file CV: %w", err)
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	fw, err := mw.CreateFormFile("cv", filepath.Base(expanded))
	if err != nil {
		return CVMatchResponse{}, fmt.Errorf("tạo form file: %w", err)
	}
	if _, err := io.Copy(fw, io.LimitReader(f, MaxCVSizeBytes+1)); err != nil {
		return CVMatchResponse{}, fmt.Errorf("đọc file CV: %w", err)
	}

	filterJSON, err := json.Marshal(filters)
	if err != nil {
		return CVMatchResponse{}, fmt.Errorf("encode filters: %w", err)
	}
	if err := mw.WriteField("filters", string(filterJSON)); err != nil {
		return CVMatchResponse{}, fmt.Errorf("ghi filters: %w", err)
	}
	if err := mw.Close(); err != nil {
		return CVMatchResponse{}, fmt.Errorf("đóng multipart: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/cv/match", &body)
	if err != nil {
		return CVMatchResponse{}, fmt.Errorf("tạo request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.cvClient.Do(req)
	if err != nil {
		return CVMatchResponse{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return CVMatchResponse{}, fmt.Errorf("đọc phản hồi: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var er ErrorResponse
		_ = json.Unmarshal(raw, &er)
		msg := strings.TrimSpace(er.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return CVMatchResponse{}, &APIError{
			StatusCode: resp.StatusCode,
			Code:       er.Code,
			Message:    msg,
		}
	}

	var out CVMatchResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return CVMatchResponse{}, fmt.Errorf("giải mã phản hồi CV match: %w", err)
	}
	return out, nil
}

// CrawlRuns calls GET /api/crawl/runs.
func (c *Client) CrawlRuns(ctx context.Context, limit int) ([]CrawlRunDTO, error) {
	path := "/api/crawl/runs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out []CrawlRunDTO
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, path, nil, &out, true)
	return out, err
}

// TriggerCrawl calls POST /api/crawl/trigger.
func (c *Client) TriggerCrawl(ctx context.Context, sources []string) (CrawlTriggerResponse, error) {
	var out CrawlTriggerResponse
	req := CrawlTriggerRequest{Sources: sources}
	err := c.doJSON(ctx, c.crawlClient, http.MethodPost, "/api/crawl/trigger", req, &out, true)
	return out, err
}

// PipelineStatus calls GET /api/pipeline/status.
func (c *Client) PipelineStatus(ctx context.Context) (PipelineStatusResponse, error) {
	var out PipelineStatusResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/pipeline/status", nil, &out, true)
	return out, err
}

// RetryDead calls POST /api/pipeline/retry-dead.
func (c *Client) RetryDead(ctx context.Context) (int64, error) {
	var out RetryDeadResponse
	err := c.doJSON(ctx, c.stdClient, http.MethodPost, "/api/pipeline/retry-dead", struct{}{}, &out, true)
	return out.Retried, err
}

// ListSources calls GET /api/sources.
func (c *Client) ListSources(ctx context.Context) ([]SourceConfigDTO, error) {
	var out []SourceConfigDTO
	err := c.doJSON(ctx, c.stdClient, http.MethodGet, "/api/sources", nil, &out, true)
	return out, err
}

// PatchSource calls PATCH /api/sources.
func (c *Client) PatchSource(ctx context.Context, source string, enabled bool) (SourceConfigDTO, error) {
	var out SourceConfigDTO
	req := SourcePatchRequest{Source: source, Enabled: enabled}
	err := c.doJSON(ctx, c.stdClient, http.MethodPatch, "/api/sources", req, &out, true)
	return out, err
}

// ExpandHome expands a leading "~" or "~/" to the current user's home directory.
func ExpandHome(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ValidateCVFile verifies that path points to a readable regular file <= 5MB
// with PDF (%PDF) or DOCX/ZIP (PK) magic bytes.
func ValidateCVFile(path string) (size int64, kind string, err error) {
	p := ExpandHome(path)
	if p == "" {
		return 0, "", errors.New("chưa nhập đường dẫn file CV")
	}
	p = filepath.Clean(p)
	info, err := os.Stat(p)
	if err != nil {
		return 0, "", fmt.Errorf("không thể truy cập file: %w", err)
	}
	if info.IsDir() {
		return 0, "", errors.New("đường dẫn là thư mục, không phải file")
	}
	size = info.Size()
	if size <= 0 {
		return 0, "", errors.New("file CV rỗng (0 bytes)")
	}
	if size > MaxCVSizeBytes {
		return size, "", fmt.Errorf("file quá lớn (%s, tối đa 5 MB)", FormatBytes(size))
	}

	f, err := os.Open(p)
	if err != nil {
		return size, "", fmt.Errorf("không thể mở file: %w", err)
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return size, "", errors.New("file quá ngắn hoặc không hợp lệ")
	}
	if magic[0] == '%' && magic[1] == 'P' && magic[2] == 'D' && magic[3] == 'F' {
		return size, "PDF", nil
	}
	if magic[0] == 'P' && magic[1] == 'K' {
		return size, "DOCX", nil
	}
	return size, "", errors.New("định dạng không hỗ trợ (chỉ chấp nhận PDF/DOCX hợp lệ)")
}

// IsSafeExternalURL permits only http:// or https:// URLs with a non-empty host.
func IsSafeExternalURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) && u.Host != ""
}

// CVFileCandidate represents a recently modified local CV candidate.
type CVFileCandidate struct {
	Path    string
	Name    string
	Kind    string
	Size    int64
	ModTime time.Time
}

// DiscoverRecentCVs scans ".", "~/Downloads", and "~/Documents" (top-level only)
// for up to `limit` valid PDF/DOCX files <= 5MB sorted by newest first.
func DiscoverRecentCVs(limit int) []CVFileCandidate {
	if limit <= 0 {
		limit = 5
	}
	dirs := []string{"."}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, "Downloads"), filepath.Join(home, "Documents"))
	}

	seen := make(map[string]struct{})
	var candidates []CVFileCandidate

	for _, d := range dirs {
		absDir, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".pdf" && ext != ".docx" {
				continue
			}
			full := filepath.Join(absDir, ent.Name())
			if _, ok := seen[full]; ok {
				continue
			}
			seen[full] = struct{}{}
			info, err := ent.Info()
			if err != nil || info.Size() <= 0 || info.Size() > MaxCVSizeBytes {
				continue
			}
			size, kind, err := ValidateCVFile(full)
			if err != nil {
				continue
			}
			candidates = append(candidates, CVFileCandidate{
				Path:    full,
				Name:    ent.Name(),
				Kind:    kind,
				Size:    size,
				ModTime: info.ModTime(),
			})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ModTime.After(candidates[j].ModTime)
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	return candidates
}

// FormatBytes formats a byte size concisely.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
