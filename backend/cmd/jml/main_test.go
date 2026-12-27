package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"job-market-listener/backend/internal/config"
)

func TestBuildLLMClients(t *testing.T) {
	t.Run("reuses chat client when embedding config matches LLM config", func(t *testing.T) {
		cfg := config.Config{
			LLMBaseURL:        "https://api.example.com/v1",
			LLMAPIKey:         "sk-same",
			EmbeddingBaseURL:  "https://api.example.com/v1",
			EmbeddingAPIKey:   "sk-same",
			EmbeddingDims:     1536,
			LLMTimeoutSeconds: 90,
			LLMRPMLimit:       30,
		}
		chat, embed := buildLLMClients(cfg)
		if chat == nil || embed == nil {
			t.Fatal("expected non-nil clients")
		}
		if chat != embed {
			t.Fatalf("expected embed client to reuse chat client when base URL and API key match")
		}
	})

	t.Run("creates separate embed client when embedding endpoint differs", func(t *testing.T) {
		cfg := config.Config{
			LLMBaseURL:        "https://chat.example.com/v1",
			LLMAPIKey:         "sk-chat",
			EmbeddingBaseURL:  "https://embed.example.com/v1",
			EmbeddingAPIKey:   "sk-embed",
			EmbeddingDims:     1536,
			LLMTimeoutSeconds: 90,
			LLMRPMLimit:       30,
		}
		chat, embed := buildLLMClients(cfg)
		if chat == nil || embed == nil {
			t.Fatal("expected non-nil clients")
		}
		if chat == embed {
			t.Fatalf("expected separate embed client when embedding endpoint differs")
		}
	})
}

func TestCrawlAndMaintenanceTimeouts(t *testing.T) {
	if crawlTimeout != 40*time.Minute {
		t.Errorf("crawlTimeout = %v, want 40m", crawlTimeout)
	}
	if maintenanceTimeout != 2*time.Minute {
		t.Errorf("maintenanceTimeout = %v, want 2m", maintenanceTimeout)
	}

	// Canceled parent context must return immediately without dereferencing nil store.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runPostCrawlMaintenance(ctx, nil, config.Config{CompactAfterDedup: true}, nil)
}

func TestBoardConfigFromCfgAndReprocessDeadOnlyFlag(t *testing.T) {
	bc := boardConfigFromCfg(config.Config{
		GreenhouseBoards:      []string{"axon"},
		SmartRecruitersBoards: []string{"Grab"},
		AshbyBoards:           []string{"doit"},
	})
	if !slices.Equal(bc.Greenhouse, []string{"axon"}) ||
		!slices.Equal(bc.SmartRecruiters, []string{"Grab"}) ||
		!slices.Equal(bc.Ashby, []string{"doit"}) {
		t.Fatalf("unexpected boardConfig: %+v", bc)
	}

	// Verify --dead-only parses cleanly and proceeds to LoadDBOnly check (no unknown flag error).
	t.Setenv("DATABASE_URL", "")
	err := runReprocess(context.Background(), []string{"--dead-only"})
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("runReprocess(--dead-only) err = %v, want DATABASE_URL is required", err)
	}
}
