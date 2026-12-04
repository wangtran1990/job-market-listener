package api

import "time"

type HealthResponse struct {
	Status string `json:"status"`
	DB     string `json:"db"`
}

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

type SkillTrendItem struct {
	Skill        string   `json:"skill"`
	CurrentCount int64    `json:"current_count"`
	PrevCount    int64    `json:"prev_count"`
	PctChange    *float64 `json:"pct_change"`
}

type TrendsSkillsResponse struct {
	Period string           `json:"period"`
	Items  []SkillTrendItem `json:"items"`
}

type TrendSeriesPoint struct {
	Period       string `json:"period"`
	JobCount     int64  `json:"job_count"`
	AvgSalaryVND *int64 `json:"avg_salary_vnd"`
}

type TrendsSeriesResponse struct {
	Period string             `json:"period"`
	Points []TrendSeriesPoint `json:"points"`
}

type SourceLinkDTO struct {
	Source string `json:"source"`
	URL    string `json:"url"`
}

// JobSummaryDTO exposes normalized job metrics only (never raw JD text).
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

// JobDetailDTO exposes normalized job metrics and original source links (never raw JD text).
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

type JobsListResponse struct {
	Items    []JobSummaryDTO `json:"items"`
	Total    int64           `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

type FacetsResponse struct {
	Cities    []string `json:"cities"`
	Roles     []string `json:"roles"`
	Levels    []string `json:"levels"`
	Sources   []string `json:"sources"`
	WorkModes []string `json:"work_modes"`
	Skills    []string `json:"skills"`
}

type CVMatchFilterDTO struct {
	PostedWithin int     `json:"posted_within"`
	City         *string `json:"city,omitempty"`
	WorkMode     *string `json:"work_mode,omitempty"`
	Level        *string `json:"level,omitempty"`
	Role         *string `json:"role,omitempty"`
	Source       *string `json:"source,omitempty"`
	MinSalary    *int64  `json:"min_salary,omitempty"`
}

type CVMatchItemDTO struct {
	Job           JobSummaryDTO   `json:"job"`
	MatchScore    int             `json:"match_score"`
	MatchReasons  []string        `json:"match_reasons"`
	SkillGaps     []string        `json:"skill_gaps"`
	CVSuggestions []string        `json:"cv_suggestions"`
	SourceLinks   []SourceLinkDTO `json:"source_links"`
}

type CVMatchResponse struct {
	Filters        CVMatchFilterDTO `json:"filters"`
	CandidateCount int              `json:"candidate_count"`
	Items          []CVMatchItemDTO `json:"items"`
}

type CrawlRunDTO struct {
	ID           int64      `json:"id"`
	Source       string     `json:"source"`
	Status       string     `json:"status"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	FetchedCount int        `json:"fetched_count"`
	NewCount     int        `json:"new_count"`
	UpdatedCount int        `json:"updated_count"`
	SkippedCount int        `json:"skipped_count"`
	FailedCount  int        `json:"failed_count"`
	ErrorSummary *string    `json:"error_summary"`
}

type CrawlTriggerRequest struct {
	Sources []string `json:"sources,omitempty"`
}

type CrawlTriggerResponse struct {
	Started bool     `json:"started"`
	Sources []string `json:"sources"`
	Message string   `json:"message"`
}

type LLMUsageDTO struct {
	Day              string `json:"day"`
	Purpose          string `json:"purpose"`
	Model            string `json:"model"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	Requests         int    `json:"requests"`
}

type PipelineStatusResponse struct {
	Pending          int64         `json:"pending"`
	Processing       int64         `json:"processing"`
	Done             int64         `json:"done"`
	Failed           int64         `json:"failed"`
	Dead             int64         `json:"dead"`
	DailyTokensUsed  int64         `json:"daily_tokens_used"`
	DailyTokenBudget int64         `json:"daily_token_budget"`
	LLMUsage         []LLMUsageDTO `json:"llm_usage"`
}

type SourceConfigDTO struct {
	Source    string    `json:"source"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SourcePatchRequest struct {
	Source  string `json:"source"`
	Enabled bool   `json:"enabled"`
}

type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}
