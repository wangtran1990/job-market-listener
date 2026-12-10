package analytics

import (
	"context"
	"errors"
	"testing"
	"time"

	"job-market-listener/backend/internal/store"
)

func TestAnalyticsGetTopSkillsSafePct(t *testing.T) {
	a := &Analytics{
		getSkillsFn: func(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
			return []store.SkillTrend{
				{Skill: "Go", CurrentCount: 10, PrevCount: 5},  // +100%
				{Skill: "Java", CurrentCount: 5, PrevCount: 0}, // nil (single period / no prev)
				{Skill: "Rust", CurrentCount: 0, PrevCount: 5}, // -100%
				{Skill: "SQL", CurrentCount: 8, PrevCount: 8},  // 0%
			}, nil
		},
	}
	out, err := a.GetTopSkills(context.Background(), "month", 10, "", "")
	if err != nil {
		t.Fatalf("GetTopSkills: %v", err)
	}
	bySkill := map[string]*store.SkillTrend{}
	for i := range out {
		bySkill[out[i].Skill] = &out[i]
	}
	if bySkill["Go"].PctChange == nil || *bySkill["Go"].PctChange != 100 {
		t.Errorf("Go pct = %v, want 100", bySkill["Go"].PctChange)
	}
	if bySkill["Java"].PctChange != nil {
		t.Errorf("Java pct = %v, want nil (prev=0)", bySkill["Java"].PctChange)
	}
	if bySkill["Rust"].PctChange == nil || *bySkill["Rust"].PctChange != -100 {
		t.Errorf("Rust pct = %v, want -100", bySkill["Rust"].PctChange)
	}
	if bySkill["SQL"].PctChange == nil || *bySkill["SQL"].PctChange != 0 {
		t.Errorf("SQL pct = %v, want 0", bySkill["SQL"].PctChange)
	}
}

func TestAnalyticsEmptyDBAndInvalidPeriod(t *testing.T) {
	var gotPeriods []string
	a := &Analytics{
		getSummaryFn: func(ctx context.Context, period string) (store.TrendBucket, error) {
			gotPeriods = append(gotPeriods, period)
			if period == "bad" {
				return store.TrendBucket{}, store.ErrInvalidPeriod
			}
			// Empty DB returns zero TrendBucket and nil error.
			return store.TrendBucket{}, nil
		},
		getSeriesFn: func(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
			gotPeriods = append(gotPeriods, period)
			return nil, nil
		},
	}

	b, err := a.GetTrendsSummary(context.Background(), "week")
	if err != nil {
		t.Fatalf("GetTrendsSummary empty: %v", err)
	}
	if !b.Period.IsZero() || b.JobCount != 0 {
		t.Errorf("expected zero TrendBucket, got %+v", b)
	}
	if _, err := a.GetTrendsSummary(context.Background(), "bad"); !errors.Is(err, store.ErrInvalidPeriod) {
		t.Errorf("expected ErrInvalidPeriod, got %v", err)
	}
	if pts, err := a.GetTrendsSeries(context.Background(), "month", time.Now()); err != nil || len(pts) != 0 {
		t.Errorf("GetTrendsSeries empty = (%v, %v)", pts, err)
	}
	if len(gotPeriods) != 3 || gotPeriods[0] != "week" || gotPeriods[2] != "month" {
		t.Errorf("periods = %v", gotPeriods)
	}
}
