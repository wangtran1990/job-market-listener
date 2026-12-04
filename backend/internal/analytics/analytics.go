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

// TrendStore is the subset of store used by analytics.
type TrendStore interface {
	GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error)
	GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error)
	GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error)
}

var _ TrendStore = (*store.Store)(nil)

type Analytics struct {
	store TrendStore
}

func New(s TrendStore) *Analytics { return &Analytics{store: s} }

func (a *Analytics) GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error) {
	return a.store.GetTrendsSummary(ctx, period)
}

func (a *Analytics) GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
	out, err := a.store.GetTopSkills(ctx, period, limit, role, level)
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
	return a.store.GetTrendsSeries(ctx, period, from)
}
