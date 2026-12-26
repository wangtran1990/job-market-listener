package config

import (
	"strings"
	"testing"
)

func baseEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":      "postgres://jml:jml@localhost:5432/jml?sslmode=disable",
		"LLM_BASE_URL":      "https://openrouter.ai/api/v1/",
		"LLM_API_KEY":       "sk-test-key",
		"LLM_MODEL_EXTRACT": "openai/gpt-4o-mini",
		"LLM_MODEL_MATCH":   "openai/gpt-4o",
		"EMBEDDING_MODEL":   "openai/text-embedding-3-small",
	}
}

func envLookup(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := load(envLookup(baseEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LLMBaseURL != "https://openrouter.ai/api/v1" {
		t.Errorf("LLMBaseURL = %q, want trimmed trailing slash", cfg.LLMBaseURL)
	}
	if cfg.EmbeddingDims != 1536 {
		t.Errorf("EmbeddingDims = %d, want 1536", cfg.EmbeddingDims)
	}
	if cfg.LLMDailyTokenBudget != 500000 {
		t.Errorf("LLMDailyTokenBudget = %d, want 500000", cfg.LLMDailyTokenBudget)
	}
	if cfg.USDToVNDRate != 25500 {
		t.Errorf("USDToVNDRate = %d, want 25500", cfg.USDToVNDRate)
	}
	if cfg.CrawlSchedule != "0 7,19 * * *" {
		t.Errorf("CrawlSchedule = %q, want %q", cfg.CrawlSchedule, "0 7,19 * * *")
	}
	if cfg.CrawlJitterMinutes != 20 {
		t.Errorf("CrawlJitterMinutes = %d, want 20", cfg.CrawlJitterMinutes)
	}
	if cfg.Port != 8080 {
		t.Errorf("Port = %d, want 8080", cfg.Port)
	}
	if cfg.BindAddr != "127.0.0.1" {
		t.Errorf("BindAddr = %q, want 127.0.0.1", cfg.BindAddr)
	}
	if cfg.APIURL != "http://127.0.0.1:8080" {
		t.Errorf("APIURL = %q, want http://127.0.0.1:8080", cfg.APIURL)
	}
	if cfg.AdminToken != "" {
		t.Errorf("AdminToken = %q, want empty", cfg.AdminToken)
	}
	if !cfg.EnableCVMatch {
		t.Errorf("EnableCVMatch = false, want true")
	}
	if cfg.WebOnly {
		t.Errorf("WebOnly = true, want false")
	}
	if !cfg.CompactAfterDedup {
		t.Errorf("CompactAfterDedup = false, want true")
	}
	if cfg.EmbeddingRetentionDays != 30 {
		t.Errorf("EmbeddingRetentionDays = %d, want 30", cfg.EmbeddingRetentionDays)
	}
	if cfg.DedupDecisionRetentionDays != 30 {
		t.Errorf("DedupDecisionRetentionDays = %d, want 30", cfg.DedupDecisionRetentionDays)
	}
	if cfg.CrawlRunRetentionDays != 90 {
		t.Errorf("CrawlRunRetentionDays = %d, want 90", cfg.CrawlRunRetentionDays)
	}
}

func TestLoad_Overrides(t *testing.T) {
	env := baseEnv()
	env["LLM_DAILY_TOKEN_BUDGET"] = "1000000"
	env["USD_TO_VND_RATE"] = "26000"
	env["CRAWL_SCHEDULE"] = "0 8 * * *"
	env["CRAWL_JITTER_MINUTES"] = "0"
	env["PORT"] = "9090"
	env["BIND_ADDR"] = "0.0.0.0"
	env["JML_API_URL"] = "http://127.0.0.1:9090/"
	env["ADMIN_TOKEN"] = "secret-admin"
	env["ENABLE_CV_MATCH"] = "false"
	env["WEB_ONLY"] = "true"
	env["COMPACT_AFTER_DEDUP"] = "false"
	env["EMBEDDING_RETENTION_DAYS"] = "0"
	env["DEDUP_DECISION_RETENTION_DAYS"] = "14"
	env["CRAWL_RUN_RETENTION_DAYS"] = "45"

	cfg, err := load(envLookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LLMDailyTokenBudget != 1000000 || cfg.USDToVNDRate != 26000 || cfg.CrawlSchedule != "0 8 * * *" ||
		cfg.CrawlJitterMinutes != 0 || cfg.Port != 9090 || cfg.BindAddr != "0.0.0.0" ||
		cfg.APIURL != "http://127.0.0.1:9090" || cfg.AdminToken != "secret-admin" ||
		cfg.EnableCVMatch || !cfg.WebOnly || cfg.CompactAfterDedup ||
		cfg.EmbeddingRetentionDays != 0 || cfg.DedupDecisionRetentionDays != 14 || cfg.CrawlRunRetentionDays != 45 {
		t.Errorf("unexpected overrides: %+v", cfg)
	}
}

func TestLoadDBOnly(t *testing.T) {
	cfg, err := loadDBOnly(envLookup(map[string]string{
		"DATABASE_URL": "postgres://jml:jml@localhost:5432/jml",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DatabaseURL != "postgres://jml:jml@localhost:5432/jml" {
		t.Errorf("DatabaseURL = %q", cfg.DatabaseURL)
	}

	if _, err := loadDBOnly(envLookup(map[string]string{})); err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("expected DATABASE_URL error, got %v", err)
	}
}

func TestLoad_ModeAwareLLMRequirements(t *testing.T) {
	t.Run("web_only without cv_match does not require LLM vars", func(t *testing.T) {
		cfg, err := load(envLookup(map[string]string{
			"DATABASE_URL":    "postgres://jml:jml@localhost:5432/jml",
			"WEB_ONLY":        "true",
			"ENABLE_CV_MATCH": "false",
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cfg.WebOnly || cfg.EnableCVMatch {
			t.Fatalf("unexpected flags: web_only=%v enable_cv_match=%v", cfg.WebOnly, cfg.EnableCVMatch)
		}
	})

	t.Run("web_only without cv_match still validates LLM_BASE_URL if set", func(t *testing.T) {
		_, err := load(envLookup(map[string]string{
			"DATABASE_URL":    "postgres://jml:jml@localhost:5432/jml",
			"WEB_ONLY":        "true",
			"ENABLE_CV_MATCH": "false",
			"LLM_BASE_URL":    "ftp://bad",
		}))
		if err == nil || !strings.Contains(err.Error(), "LLM_BASE_URL must be a valid http(s) URL") {
			t.Fatalf("expected invalid LLM_BASE_URL error, got %v", err)
		}
	})

	t.Run("cv_match disabled does not require LLM_MODEL_MATCH", func(t *testing.T) {
		env := baseEnv()
		delete(env, "LLM_MODEL_MATCH")
		env["ENABLE_CV_MATCH"] = "false"
		cfg, err := load(envLookup(env))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.EnableCVMatch || cfg.LLMModelMatch != "" {
			t.Fatalf("unexpected cfg: %+v", cfg)
		}
	})

	t.Run("web_only with cv_match enabled still requires LLM vars", func(t *testing.T) {
		_, err := load(envLookup(map[string]string{
			"DATABASE_URL":    "postgres://jml:jml@localhost:5432/jml",
			"WEB_ONLY":        "true",
			"ENABLE_CV_MATCH": "true",
		}))
		if err == nil || !strings.Contains(err.Error(), "LLM_API_KEY is required") || !strings.Contains(err.Error(), "LLM_MODEL_MATCH is required") {
			t.Fatalf("expected LLM validation errors, got %v", err)
		}
	})
}

func TestLoad_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{
			name:    "missing DATABASE_URL",
			mutate:  func(m map[string]string) { delete(m, "DATABASE_URL") },
			wantErr: "DATABASE_URL is required",
		},
		{
			name:    "missing LLM_API_KEY",
			mutate:  func(m map[string]string) { m["LLM_API_KEY"] = "   " },
			wantErr: "LLM_API_KEY is required",
		},
		{
			name:    "invalid LLM_BASE_URL",
			mutate:  func(m map[string]string) { m["LLM_BASE_URL"] = "ftp://bad" },
			wantErr: "LLM_BASE_URL must be a valid http(s) URL",
		},
		{
			name:    "wrong EMBEDDING_DIMS",
			mutate:  func(m map[string]string) { m["EMBEDDING_DIMS"] = "3072" },
			wantErr: "EMBEDDING_DIMS must be 1536",
		},
		{
			name:    "non-int EMBEDDING_DIMS",
			mutate:  func(m map[string]string) { m["EMBEDDING_DIMS"] = "abc" },
			wantErr: "EMBEDDING_DIMS must be an integer",
		},
		{
			name:    "zero token budget",
			mutate:  func(m map[string]string) { m["LLM_DAILY_TOKEN_BUDGET"] = "0" },
			wantErr: "LLM_DAILY_TOKEN_BUDGET must be positive",
		},
		{
			name:    "negative USD_TO_VND_RATE",
			mutate:  func(m map[string]string) { m["USD_TO_VND_RATE"] = "-1" },
			wantErr: "USD_TO_VND_RATE must be positive",
		},
		{
			name:    "negative jitter",
			mutate:  func(m map[string]string) { m["CRAWL_JITTER_MINUTES"] = "-5" },
			wantErr: "CRAWL_JITTER_MINUTES must be non-negative",
		},
		{
			name:    "port out of range",
			mutate:  func(m map[string]string) { m["PORT"] = "70000" },
			wantErr: "PORT must be between 1 and 65535",
		},
		{
			name:    "invalid boolean ENABLE_CV_MATCH",
			mutate:  func(m map[string]string) { m["ENABLE_CV_MATCH"] = "nope" },
			wantErr: "ENABLE_CV_MATCH must be a boolean",
		},
		{
			name:    "negative EMBEDDING_RETENTION_DAYS",
			mutate:  func(m map[string]string) { m["EMBEDDING_RETENTION_DAYS"] = "-1" },
			wantErr: "EMBEDDING_RETENTION_DAYS must be non-negative",
		},
		{
			name:    "negative DEDUP_DECISION_RETENTION_DAYS",
			mutate:  func(m map[string]string) { m["DEDUP_DECISION_RETENTION_DAYS"] = "-2" },
			wantErr: "DEDUP_DECISION_RETENTION_DAYS must be non-negative",
		},
		{
			name:    "negative CRAWL_RUN_RETENTION_DAYS",
			mutate:  func(m map[string]string) { m["CRAWL_RUN_RETENTION_DAYS"] = "-3" },
			wantErr: "CRAWL_RUN_RETENTION_DAYS must be non-negative",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := baseEnv()
			tc.mutate(env)
			_, err := load(envLookup(env))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}
