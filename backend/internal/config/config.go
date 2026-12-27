package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	RequiredEmbeddingDims               = 1536
	defaultDailyTokenBudget             = 500000
	defaultUSDToVNDRate                 = 25500
	defaultCrawlSchedule                = "0 7,19 * * *"
	defaultCrawlJitterMinutes           = 20
	defaultPort                         = 8080
	defaultBindAddr                     = "127.0.0.1"
	defaultEnableCVMatch                = true
	defaultWebOnly                      = false
	defaultCompactAfterDedup            = true
	defaultEmbeddingRetentionDays       = 30
	defaultDedupDecisionRetentionDays   = 30
	defaultCrawlRunRetentionDays        = 90
	defaultPipelineWorkers              = 4
	defaultLLMTimeoutSeconds            = 60
	defaultLLMRPMLimit                  = 0
	defaultPipelineMaxConsecutiveErrors = 5
)

type Config struct {
	DatabaseURL                  string
	LLMBaseURL                   string
	LLMAPIKey                    string
	EmbeddingBaseURL             string
	EmbeddingAPIKey              string
	LLMModelExtract              string
	LLMModelMatch                string
	EmbeddingModel               string
	EmbeddingDims                int
	LLMTimeoutSeconds            int
	LLMRPMLimit                  int
	PipelineWorkers              int
	PipelineMaxConsecutiveErrors int
	LLMDailyTokenBudget          int64
	USDToVNDRate                 int64
	CrawlSchedule                string
	CrawlJitterMinutes           int
	Port                         int
	BindAddr                     string
	APIURL                       string
	AdminToken                   string
	EnableCVMatch                bool
	WebOnly                      bool
	CompactAfterDedup            bool
	EmbeddingRetentionDays       int
	DedupDecisionRetentionDays   int
	CrawlRunRetentionDays        int
	GreenhouseBoards             []string
	SmartRecruitersBoards        []string
	AshbyBoards                  []string
}

func Load() (Config, error) {
	return load(os.Getenv)
}

func LoadDBOnly() (Config, error) {
	return loadDBOnly(os.Getenv)
}

func loadDBOnly(getenv func(string) string) (Config, error) {
	dbURL := strings.TrimSpace(getenv("DATABASE_URL"))
	if dbURL == "" {
		return Config{}, fmt.Errorf("invalid config: %w", errors.New("DATABASE_URL is required"))
	}
	return Config{DatabaseURL: dbURL}, nil
}

func load(getenv func(string) string) (Config, error) {
	var errs []error

	req := func(key string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", key))
		}
		return v
	}

	opt := func(key string) string {
		return strings.TrimSpace(getenv(key))
	}

	boolVal := func(key string, def bool) bool {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return def
		}
		v, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be a boolean: %w", key, err))
			return def
		}
		return v
	}

	intVal := func(key string, def int) int {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return def
		}
		v, err := strconv.Atoi(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be an integer: %w", key, err))
			return 0
		}
		return v
	}

	int64Val := func(key string, def int64) int64 {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return def
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be an integer: %w", key, err))
			return 0
		}
		return v
	}

	strVal := func(key, def string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		return v
	}

	enableCVMatch := boolVal("ENABLE_CV_MATCH", defaultEnableCVMatch)
	webOnly := boolVal("WEB_ONLY", defaultWebOnly)
	compactAfterDedup := boolVal("COMPACT_AFTER_DEDUP", defaultCompactAfterDedup)
	requireLLM := !webOnly || enableCVMatch

	llmReq := opt
	if requireLLM {
		llmReq = req
	}
	matchReq := opt
	if enableCVMatch {
		matchReq = req
	}

	llmBaseURL := strings.TrimRight(llmReq("LLM_BASE_URL"), "/")
	llmAPIKey := llmReq("LLM_API_KEY")
	rawEmbedBaseURL := strings.TrimRight(opt("EMBEDDING_BASE_URL"), "/")
	embeddingBaseURL := rawEmbedBaseURL
	if embeddingBaseURL == "" {
		embeddingBaseURL = llmBaseURL
	}
	embeddingAPIKey := opt("EMBEDDING_API_KEY")
	if embeddingAPIKey == "" {
		embeddingAPIKey = llmAPIKey
	}

	csvVal := func(key string) []string {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return nil
		}
		var out []string
		seen := make(map[string]struct{})
		for _, part := range strings.Split(raw, ",") {
			v := strings.TrimSpace(part)
			if v == "" {
				continue
			}
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
		return out
	}

	port := intVal("PORT", defaultPort)
	cfg := Config{
		DatabaseURL:                  req("DATABASE_URL"),
		LLMBaseURL:                   llmBaseURL,
		LLMAPIKey:                    llmAPIKey,
		EmbeddingBaseURL:             embeddingBaseURL,
		EmbeddingAPIKey:              embeddingAPIKey,
		LLMModelExtract:              llmReq("LLM_MODEL_EXTRACT"),
		LLMModelMatch:                matchReq("LLM_MODEL_MATCH"),
		EmbeddingModel:               llmReq("EMBEDDING_MODEL"),
		EmbeddingDims:                intVal("EMBEDDING_DIMS", RequiredEmbeddingDims),
		LLMTimeoutSeconds:            intVal("LLM_TIMEOUT_SECONDS", defaultLLMTimeoutSeconds),
		LLMRPMLimit:                  intVal("LLM_RPM_LIMIT", defaultLLMRPMLimit),
		PipelineWorkers:              intVal("PIPELINE_WORKERS", defaultPipelineWorkers),
		PipelineMaxConsecutiveErrors: intVal("PIPELINE_MAX_CONSECUTIVE_ERRORS", defaultPipelineMaxConsecutiveErrors),
		LLMDailyTokenBudget:          int64Val("LLM_DAILY_TOKEN_BUDGET", defaultDailyTokenBudget),
		USDToVNDRate:                 int64Val("USD_TO_VND_RATE", defaultUSDToVNDRate),
		CrawlSchedule:                strVal("CRAWL_SCHEDULE", defaultCrawlSchedule),
		CrawlJitterMinutes:           intVal("CRAWL_JITTER_MINUTES", defaultCrawlJitterMinutes),
		Port:                         port,
		BindAddr:                     strVal("BIND_ADDR", defaultBindAddr),
		APIURL:                       strings.TrimRight(strVal("JML_API_URL", "http://127.0.0.1:"+strconv.Itoa(port)), "/"),
		AdminToken:                   strings.TrimSpace(getenv("ADMIN_TOKEN")),
		EnableCVMatch:                enableCVMatch,
		WebOnly:                      webOnly,
		CompactAfterDedup:            compactAfterDedup,
		EmbeddingRetentionDays:       intVal("EMBEDDING_RETENTION_DAYS", defaultEmbeddingRetentionDays),
		DedupDecisionRetentionDays:   intVal("DEDUP_DECISION_RETENTION_DAYS", defaultDedupDecisionRetentionDays),
		CrawlRunRetentionDays:        intVal("CRAWL_RUN_RETENTION_DAYS", defaultCrawlRunRetentionDays),
		GreenhouseBoards:             csvVal("GREENHOUSE_BOARDS"),
		SmartRecruitersBoards:        csvVal("SMARTRECRUITERS_BOARDS"),
		AshbyBoards:                  csvVal("ASHBY_BOARDS"),
	}

	if cfg.LLMBaseURL != "" {
		u, err := url.Parse(cfg.LLMBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("LLM_BASE_URL must be a valid http(s) URL"))
		}
	}
	if rawEmbedBaseURL != "" {
		u, err := url.Parse(rawEmbedBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("EMBEDDING_BASE_URL must be a valid http(s) URL"))
		}
	}
	if cfg.APIURL != "" {
		u, err := url.Parse(cfg.APIURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("JML_API_URL must be a valid http(s) URL"))
		}
	}
	if cfg.EmbeddingDims != RequiredEmbeddingDims {
		errs = append(errs, fmt.Errorf("EMBEDDING_DIMS must be %d (got %d)", RequiredEmbeddingDims, cfg.EmbeddingDims))
	}
	if cfg.PipelineWorkers < 1 || cfg.PipelineWorkers > 32 {
		errs = append(errs, fmt.Errorf("PIPELINE_WORKERS must be between 1 and 32 (got %d)", cfg.PipelineWorkers))
	}
	if cfg.LLMTimeoutSeconds < 5 || cfg.LLMTimeoutSeconds > 600 {
		errs = append(errs, fmt.Errorf("LLM_TIMEOUT_SECONDS must be between 5 and 600 (got %d)", cfg.LLMTimeoutSeconds))
	}
	if cfg.LLMRPMLimit < 0 {
		errs = append(errs, fmt.Errorf("LLM_RPM_LIMIT must be non-negative (got %d)", cfg.LLMRPMLimit))
	}
	if cfg.PipelineMaxConsecutiveErrors < 0 {
		errs = append(errs, fmt.Errorf("PIPELINE_MAX_CONSECUTIVE_ERRORS must be non-negative (got %d)", cfg.PipelineMaxConsecutiveErrors))
	}
	if cfg.LLMDailyTokenBudget <= 0 {
		errs = append(errs, fmt.Errorf("LLM_DAILY_TOKEN_BUDGET must be positive (got %d)", cfg.LLMDailyTokenBudget))
	}
	if cfg.USDToVNDRate <= 0 {
		errs = append(errs, fmt.Errorf("USD_TO_VND_RATE must be positive (got %d)", cfg.USDToVNDRate))
	}
	if cfg.CrawlJitterMinutes < 0 {
		errs = append(errs, fmt.Errorf("CRAWL_JITTER_MINUTES must be non-negative (got %d)", cfg.CrawlJitterMinutes))
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		errs = append(errs, fmt.Errorf("PORT must be between 1 and 65535 (got %d)", cfg.Port))
	}
	if cfg.EmbeddingRetentionDays < 0 {
		errs = append(errs, fmt.Errorf("EMBEDDING_RETENTION_DAYS must be non-negative (got %d)", cfg.EmbeddingRetentionDays))
	}
	if cfg.DedupDecisionRetentionDays < 0 {
		errs = append(errs, fmt.Errorf("DEDUP_DECISION_RETENTION_DAYS must be non-negative (got %d)", cfg.DedupDecisionRetentionDays))
	}
	if cfg.CrawlRunRetentionDays < 0 {
		errs = append(errs, fmt.Errorf("CRAWL_RUN_RETENTION_DAYS must be non-negative (got %d)", cfg.CrawlRunRetentionDays))
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid config: %w", errors.Join(errs...))
	}
	return cfg, nil
}
