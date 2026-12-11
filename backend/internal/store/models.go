package store

import (
	"encoding/json"
	"time"
)

type CrawlRun struct {
	ID           int64
	Source       string
	Status       string
	StartedAt    time.Time
	FinishedAt   *time.Time
	FetchedCount int
	NewCount     int
	UpdatedCount int
	SkippedCount int
	FailedCount  int
	ErrorSummary *string
}

type SourceConfig struct {
	Source    string
	Enabled   bool
	UpdatedAt time.Time
}

type SourceLink struct {
	Source string `json:"source"`
	URL    string `json:"url"`
}

type CanonicalJob struct {
	ID                int64
	Title             string
	CompanyRaw        string
	CompanyNorm       string
	Role              *string
	Level             *string
	Skills            []string
	SalaryMin         *float64
	SalaryMax         *float64
	SalaryCurrency    *string
	SalaryNegotiable  bool
	SalaryMinVND      *int64
	SalaryMaxVND      *int64
	City              *string
	District          *string
	WorkMode          *string
	ExpYearsMin       *int16
	ExpYearsMax       *int16
	LanguageReq       []string
	Domain            *string
	Summary           *string
	Sources           []string
	PostedAt          *time.Time
	FirstSeenAt       time.Time
	LastSeenAt        time.Time
	Embedding         []float32
	EmbeddingModel    *string
	ExtractionVersion int
	CreatedAt         time.Time
	UpdatedAt         time.Time
	SourceLinks       []SourceLink
}

type ExtractedMetrics struct {
	Role             *string  `json:"role,omitempty"`
	Level            *string  `json:"level,omitempty"`
	Skills           []string `json:"skills"`
	SalaryMin        *float64 `json:"salary_min,omitempty"`
	SalaryMax        *float64 `json:"salary_max,omitempty"`
	SalaryCurrency   *string  `json:"salary_currency,omitempty"`
	SalaryPeriod     *string  `json:"salary_period,omitempty"`
	SalaryNegotiable bool     `json:"salary_negotiable"`
	SalaryMinVND     *int64   `json:"salary_min_vnd,omitempty"`
	SalaryMaxVND     *int64   `json:"salary_max_vnd,omitempty"`
	City             *string  `json:"city,omitempty"`
	District         *string  `json:"district,omitempty"`
	WorkMode         *string  `json:"work_mode,omitempty"`
	ExpYearsMin      *int16   `json:"exp_years_min,omitempty"`
	ExpYearsMax      *int16   `json:"exp_years_max,omitempty"`
	LanguageReq      []string `json:"language_req"`
	Domain           *string  `json:"domain,omitempty"`
	Summary          *string  `json:"summary,omitempty"`
}

type JobPosting struct {
	ID                 int64
	Source             string
	SourceJobID        string
	CanonicalJobID     *int64
	LastCrawlRunID     *int64
	URL                string
	URLNorm            string
	ContentHash        string
	RawPayload         json.RawMessage
	RawTitle           string
	CompanyRaw         *string
	CompanyNorm        *string
	City               *string
	ExtractedMetrics   *ExtractedMetrics
	ExtractionVersion  int
	ExtractionStatus   string
	ExtractionAttempts int16
	ExtractionError    *string
	ClaimedAt          *time.Time
	ExtractedAt        *time.Time
	DedupStatus        string
	PostedAt           *time.Time
	FirstSeenAt        time.Time
	LastSeenAt         time.Time
}

type DedupDecision struct {
	ID                   int64
	JobPostingID         int64
	CandidateCanonicalID int64
	TitleSimilarity      float32
	VectorSimilarity     *float32
	Verdict              string
	Confidence           float32
	Model                string
	Reason               *string
	CreatedAt            time.Time
}

type LLMUsage struct {
	Day              time.Time
	Purpose          string
	Model            string
	PromptTokens     int64
	CompletionTokens int64
	Requests         int
}

type JobFilter struct {
	Query            string
	City             string
	Role             string
	Level            string
	WorkMode         string
	Source           string
	Skill            string
	SalaryMinVND     *int64
	PostedWithinDays int
	Sort             string
	Page             int
	PageSize         int
}

type TrendBucket struct {
	Period           time.Time
	JobCount         int64
	PrevJobCount     *int64
	AvgSalaryVND     *int64
	PrevAvgSalaryVND *int64
	RemoteRatio      float64
	HybridRatio      float64
	OnsiteRatio      float64
}

type SkillTrend struct {
	Skill        string
	CurrentCount int64
	PrevCount    int64
	PctChange    *float64
}

type Facets struct {
	Cities    []string
	Roles     []string
	Levels    []string
	Sources   []string
	WorkModes []string
	Skills    []string
}

type PipelineStatus struct {
	TotalPostings      int64
	Pending            int64
	Processing         int64
	Done               int64
	Failed             int64
	Dead               int64
	DedupPending       int64
	DedupCompleted     int64
	DedupLinked        int64
	DedupFailed        int64
	CanonicalJobsCount int64
	DailyTokensUsed    int64
	DailyTokenBudget   int64
	LLMUsage           []LLMUsage
}

type DedupCandidate struct {
	CanonicalJobID int64
	Title          string
	CompanyRaw     string
	Skills         []string
	Summary        *string
	TitleSim       float32
	VecSim         float32
}

type CVMatchFilter struct {
	PostedWithin int     `json:"posted_within"`
	City         *string `json:"city,omitempty"`
	WorkMode     *string `json:"work_mode,omitempty"`
	Level        *string `json:"level,omitempty"`
	Role         *string `json:"role,omitempty"`
	Source       *string `json:"source,omitempty"`
	MinSalary    *int64  `json:"min_salary,omitempty"`
}

type CVMatchCandidate struct {
	ID               int64
	Title            string
	CompanyRaw       string
	City             *string
	WorkMode         *string
	Level            *string
	Role             *string
	Skills           []string
	SalaryNegotiable bool
	SalaryMinVND     *int64
	SalaryMaxVND     *int64
	Sources          []string
	PostedAt         *time.Time
	LastSeenAt       time.Time
	VectorSim        float32
	SourceLinks      []SourceLink
}
