// Package api provides HTTP trend handlers (§6.1).
package api

import (
	"net/http"
	"strconv"
	"time"
)

// handleTrendsSummary GET /api/trends/summary
func (a *App) handleTrendsSummary(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "week"
	}
	b, err := a.Store.GetTrendsSummary(r.Context(), period)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: "invalid_period"})
		return
	}
	var pct *float64
	if b.PrevJobCount != nil && *b.PrevJobCount > 0 {
		v := float64(b.JobCount-*b.PrevJobCount) / float64(*b.PrevJobCount) * 100
		pct = &v
	}
	respondJSON(w, http.StatusOK, TrendsSummaryResponse{
		Period:           b.Period.Format("2006-01-02"),
		CurrentJobs:      b.JobCount,
		PrevJobs:         orInt64(b.PrevJobCount),
		PctChange:        pct,
		AvgSalaryVND:     b.AvgSalaryVND,
		PrevAvgSalaryVND: b.PrevAvgSalaryVND,
		// work_mode ratios computed from facet data; placeholder until dedicated query added.
		RemoteRatio: 0,
		HybridRatio: 0,
		OnsiteRatio: 0,
	})
}

// handleTrendsSkills GET /api/trends/skills
func (a *App) handleTrendsSkills(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "week"
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	role := r.URL.Query().Get("role")
	level := r.URL.Query().Get("level")
	items, err := a.Store.GetTopSkills(r.Context(), period, limit, role, level)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: "invalid_period"})
		return
	}
	out := make([]SkillTrendItem, len(items))
	for i, it := range items {
		out[i] = SkillTrendItem{
			Skill:        it.Skill,
			CurrentCount: it.CurrentCount,
			PrevCount:    it.PrevCount,
			PctChange:    it.PctChange,
		}
	}
	respondJSON(w, http.StatusOK, TrendsSkillsResponse{Period: period, Items: out})
}

// handleTrendsSeries GET /api/trends/series
func (a *App) handleTrendsSeries(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "week"
	}
	from := time.Now().AddDate(0, -1, 0) // default 1 month back
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse("2006-01-02", v); err == nil {
			from = t
		}
	}
	points, err := a.Store.GetTrendsSeries(r.Context(), period, from)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: err.Error(), Code: "invalid_period"})
		return
	}
	out := make([]TrendSeriesPoint, len(points))
	for i, p := range points {
		out[i] = TrendSeriesPoint{
			Period:       p.Period.Format("2006-01-02"),
			JobCount:     p.JobCount,
			AvgSalaryVND: p.AvgSalaryVND,
		}
	}
	respondJSON(w, http.StatusOK, TrendsSeriesResponse{Period: period, Points: out})
}

func orInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
