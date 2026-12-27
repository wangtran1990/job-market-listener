package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestApplyPoolDefaults(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://user:pass@localhost:5432/jml")
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	applyPoolDefaults(cfg, "postgres://user:pass@localhost:5432/jml")
	if cfg.MaxConns != 16 {
		t.Errorf("MaxConns = %d, want 16", cfg.MaxConns)
	}
	if cfg.MinConns != 2 {
		t.Errorf("MinConns = %d, want 2", cfg.MinConns)
	}
	if cfg.MaxConnLifetime != 30*time.Minute {
		t.Errorf("MaxConnLifetime = %v, want 30m", cfg.MaxConnLifetime)
	}
	if cfg.MaxConnIdleTime != 10*time.Minute {
		t.Errorf("MaxConnIdleTime = %v, want 10m", cfg.MaxConnIdleTime)
	}
	if cfg.HealthCheckPeriod != 30*time.Second {
		t.Errorf("HealthCheckPeriod = %v, want 30s", cfg.HealthCheckPeriod)
	}

	// Explicit DSN overrides must be preserved.
	dsn := "postgres://user:pass@localhost:5432/jml?pool_max_conns=4&pool_min_conns=1&pool_max_conn_lifetime=5m"
	cfg2, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("ParseConfig override: %v", err)
	}
	applyPoolDefaults(cfg2, dsn)
	if cfg2.MaxConns != 4 || cfg2.MinConns != 1 || cfg2.MaxConnLifetime != 5*time.Minute {
		t.Errorf("overrides not respected: max=%d min=%d life=%v", cfg2.MaxConns, cfg2.MinConns, cfg2.MaxConnLifetime)
	}
	if cfg2.MaxConnIdleTime != 10*time.Minute || cfg2.HealthCheckPeriod != 30*time.Second {
		t.Errorf("non-overridden defaults not set: idle=%v hc=%v", cfg2.MaxConnIdleTime, cfg2.HealthCheckPeriod)
	}
}

func TestEscapeLikePattern(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"go", "%go%"},
		{"100%_test\\x", `%100\%\_test\\x%`},
		{"C++", "%C++%"},
	}
	for _, tc := range tests {
		if got := escapeLikePattern(tc.in); got != tc.want {
			t.Errorf("escapeLikePattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOfflineGuards(t *testing.T) {
	var s Store
	ctx := context.Background()

	if _, err := s.MatchCandidates(ctx, nil, CVMatchFilter{}, 10); err == nil {
		t.Error("MatchCandidates(nil) should return error")
	}
	cands, err := s.FindDedupCandidates(ctx, "Go Dev", nil, "   ", nil, nil, "")
	if err != nil || len(cands) != 0 {
		t.Errorf("FindDedupCandidates(blank company) = (%v, %v), want (nil, nil)", cands, err)
	}
	if _, err := s.GetTrendsSummary(ctx, "invalid"); !errors.Is(err, ErrInvalidPeriod) {
		t.Errorf("GetTrendsSummary invalid err = %v, want ErrInvalidPeriod", err)
	}
	if _, err := s.GetTopSkills(ctx, "invalid", 10, "", ""); !errors.Is(err, ErrInvalidPeriod) {
		t.Errorf("GetTopSkills invalid err = %v, want ErrInvalidPeriod", err)
	}
	if _, err := s.GetTrendsSeries(ctx, "invalid", time.Now()); !errors.Is(err, ErrInvalidPeriod) {
		t.Errorf("GetTrendsSeries invalid err = %v, want ErrInvalidPeriod", err)
	}
	if n, err := s.TouchPostingsLastSeen(ctx, "smartrecruiters", 1, nil); err != nil || n != 0 {
		t.Errorf("TouchPostingsLastSeen(nil) = (%d, %v), want (0, nil)", n, err)
	}

	// Nil and zero AdvisoryLock Unlock should be safe & idempotent.
	var nilLock *AdvisoryLock
	if err := nilLock.Unlock(ctx); err != nil {
		t.Errorf("nilLock.Unlock = %v", err)
	}
	zeroLock := &AdvisoryLock{}
	if err := zeroLock.Unlock(ctx); err != nil {
		t.Errorf("zeroLock.Unlock = %v", err)
	}
}
