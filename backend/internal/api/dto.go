package api

import "time"

type HealthFeatures struct {
	CVMatch        bool `json:"cv_match"`
	InProcessCrawl bool `json:"in_process_crawl"`
}

type HealthResponse struct {
	Status   string         `json:"status"`
	DB       string         `json:"db"`
	Features HealthFeatures `json:"features"`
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

type ActiveWorkerDTO struct {
	PostingID      int64     `json:"posting_id"`
	Source         string    `json:"source"`
	Title          string    `json:"title"`
	Step           string    `json:"step"`
	StartedAt      time.Time `json:"started_at"`
	ElapsedSeconds int64     `json:"elapsed_seconds"`
}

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
