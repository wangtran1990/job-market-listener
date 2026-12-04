package analytics

import (
	"context"
	"testing"
	"time"

	"job-market-listener/backend/internal/store"
)

type mockTrendStore struct {
	summary store.TrendBucket
	skills  []store.SkillTrend
	series  []store.TrendBucket
	err     error
	periods []string
}

func (m *mockTrendStore) GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error) {
	m.periods = append(m.periods, period)
	return m.summary, m.err
}

func (m *mockTrendStore) GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
	m.periods = append(m.periods, period)
	return m.skills, m.err
}

func (m *mockTrendStore) GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
	m.periods = append(m.periods, period)
	return m.series, m.err
}

func TestAnalyticsGetTopSkillsSafePct(t *testing.T) {
	m := &mockTrendStore{
		skills: []store.SkillTrend{
			{Skill: "Go", CurrentCount: 10, PrevCount: 5},  // +100%
			{Skill: "Java", CurrentCount: 5, PrevCount: 0}, // nil (no div by zero)
			{Skill: "Rust", CurrentCount: 0, PrevCount: 5}, // -100%
			{Skill: "SQL", CurrentCount: 8, PrevCount: 8},  // 0%
		},
	}
	a := New(m)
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

func TestAnalyticsDelegatesPeriod(t *testing.T) {
	m := &mockTrendStore{}
	a := New(m)
	if _, err := a.GetTrendsSummary(context.Background(), "week"); err != nil {
		t.Fatalf("GetTrendsSummary: %v", err)
	}
	if len(m.periods) != 1 || m.periods[0] != "week" {
		t.Errorf("period = %v, want [week]", m.periods)
	}
}
