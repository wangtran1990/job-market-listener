// Package analytics provides WoW / MoM / YoY trending and facets (§3.2 pattern 3,
// §4.2). It delegates to store queries and applies safe handling of NULL/previous
// periods (never divides by zero; pct_change is nil when the previous period is
// zero or NULL).
package analytics

import (
	"context"
	"fmt"
	"time"

	"job-market-listener/backend/internal/store"
)

// Analytics computes market trend metrics on top of concrete *store.Store.
type Analytics struct {
	store *store.Store

	// unexported test seams for offline unit tests without live Postgres
	getSummaryFn func(ctx context.Context, period string) (store.TrendBucket, error)
	getSkillsFn  func(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error)
	getSeriesFn  func(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error)
}

func New(s *store.Store) *Analytics { return &Analytics{store: s} }

func (a *Analytics) GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error) {
	if a.getSummaryFn != nil {
		return a.getSummaryFn(ctx, period)
	}
	return a.store.GetTrendsSummary(ctx, period)
}

func (a *Analytics) GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
	var (
		out []store.SkillTrend
		err error
	)
	if a.getSkillsFn != nil {
		out, err = a.getSkillsFn(ctx, period, limit, role, level)
	} else {
		out, err = a.store.GetTopSkills(ctx, period, limit, role, level)
	}
	if err != nil {
		return nil, fmt.Errorf("top skills: %w", err)
	}
	for i := range out {
		s := &out[i]
		if s.PrevCount == 0 {
			// Previous period empty: no meaningful percentage (nil, not divide-by-zero).
			s.PctChange = nil
			continue
		}
		pct := float64(s.CurrentCount-s.PrevCount) / float64(s.PrevCount) * 100
		s.PctChange = &pct
	}
	return out, nil
}

func (a *Analytics) GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
	if a.getSeriesFn != nil {
		return a.getSeriesFn(ctx, period, from)
	}
	return a.store.GetTrendsSeries(ctx, period, from)
}
