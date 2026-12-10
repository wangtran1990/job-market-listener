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

	cfg, err := load(envLookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LLMDailyTokenBudget != 1000000 || cfg.USDToVNDRate != 26000 || cfg.CrawlSchedule != "0 8 * * *" ||
		cfg.CrawlJitterMinutes != 0 || cfg.Port != 9090 || cfg.BindAddr != "0.0.0.0" ||
		cfg.APIURL != "http://127.0.0.1:9090" || cfg.AdminToken != "secret-admin" {
		t.Errorf("unexpected overrides: %+v", cfg)
	}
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
