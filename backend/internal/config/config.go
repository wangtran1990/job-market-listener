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
	RequiredEmbeddingDims     = 1536
	defaultDailyTokenBudget   = 500000
	defaultUSDToVNDRate       = 25500
	defaultCrawlSchedule      = "0 7,19 * * *"
	defaultCrawlJitterMinutes = 20
	defaultPort               = 8080
	defaultBindAddr           = "127.0.0.1"
)

type Config struct {
	DatabaseURL         string
	LLMBaseURL          string
	LLMAPIKey           string
	LLMModelExtract     string
	LLMModelMatch       string
	EmbeddingModel      string
	EmbeddingDims       int
	LLMDailyTokenBudget int64
	USDToVNDRate        int64
	CrawlSchedule       string
	CrawlJitterMinutes  int
	Port                int
	BindAddr            string
	APIURL              string
	AdminToken          string
}

func Load() (Config, error) {
	return load(os.Getenv)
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

	port := intVal("PORT", defaultPort)
	cfg := Config{
		DatabaseURL:         req("DATABASE_URL"),
		LLMBaseURL:          strings.TrimRight(req("LLM_BASE_URL"), "/"),
		LLMAPIKey:           req("LLM_API_KEY"),
		LLMModelExtract:     req("LLM_MODEL_EXTRACT"),
		LLMModelMatch:       req("LLM_MODEL_MATCH"),
		EmbeddingModel:      req("EMBEDDING_MODEL"),
		EmbeddingDims:       intVal("EMBEDDING_DIMS", RequiredEmbeddingDims),
		LLMDailyTokenBudget: int64Val("LLM_DAILY_TOKEN_BUDGET", defaultDailyTokenBudget),
		USDToVNDRate:        int64Val("USD_TO_VND_RATE", defaultUSDToVNDRate),
		CrawlSchedule:       strVal("CRAWL_SCHEDULE", defaultCrawlSchedule),
		CrawlJitterMinutes:  intVal("CRAWL_JITTER_MINUTES", defaultCrawlJitterMinutes),
		Port:                port,
		BindAddr:            strVal("BIND_ADDR", defaultBindAddr),
		APIURL:              strings.TrimRight(strVal("JML_API_URL", "http://127.0.0.1:"+strconv.Itoa(port)), "/"),
		AdminToken:          strings.TrimSpace(getenv("ADMIN_TOKEN")),
	}

	if cfg.LLMBaseURL != "" {
		u, err := url.Parse(cfg.LLMBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("LLM_BASE_URL must be a valid http(s) URL"))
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

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid config: %w", errors.Join(errs...))
	}
	return cfg, nil
}
