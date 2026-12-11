// Package api provides HTTP trend handlers (§6.1).
package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"job-market-listener/backend/internal/store"
)

const maxTrendsSkillsLimit = 100

// handleTrendsSummary GET /api/trends/summary
func (a *App) handleTrendsSummary(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "week"
	}

	var (
		b   store.TrendBucket
		err error
	)
	if a.ops != nil && a.ops.getTrendsSummary != nil {
		b, err = a.ops.getTrendsSummary(r.Context(), period)
	} else {
		b, err = a.analytics().GetTrendsSummary(r.Context(), period)
	}
	if err != nil {
		if errors.Is(err, store.ErrInvalidPeriod) {
			respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid period", Code: "invalid_period"})
			return
		}
		a.log().Error("get trends summary failed", "period", period, "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load trends summary", Code: "trends_failed"})
		return
	}

	var pct *float64
	if b.PrevJobCount != nil && *b.PrevJobCount > 0 {
		v := float64(b.JobCount-*b.PrevJobCount) / float64(*b.PrevJobCount) * 100
		pct = &v
	}
	respondJSON(w, http.StatusOK, TrendsSummaryResponse{
		Period:           period,
		CurrentJobs:      b.JobCount,
		PrevJobs:         orInt64(b.PrevJobCount),
		PctChange:        pct,
		AvgSalaryVND:     b.AvgSalaryVND,
		PrevAvgSalaryVND: b.PrevAvgSalaryVND,
		RemoteRatio:      b.RemoteRatio,
		HybridRatio:      b.HybridRatio,
		OnsiteRatio:      b.OnsiteRatio,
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
			if n > maxTrendsSkillsLimit {
				n = maxTrendsSkillsLimit
			}
			limit = n
		}
	}
	role := r.URL.Query().Get("role")
	level := r.URL.Query().Get("level")

	var (
		items []store.SkillTrend
		err   error
	)
	if a.ops != nil && a.ops.getTopSkills != nil {
		items, err = a.ops.getTopSkills(r.Context(), period, limit, role, level)
	} else {
		items, err = a.analytics().GetTopSkills(r.Context(), period, limit, role, level)
	}
	if err != nil {
		if errors.Is(err, store.ErrInvalidPeriod) {
			respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid period", Code: "invalid_period"})
			return
		}
		a.log().Error("get top skills failed", "period", period, "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load skill trends", Code: "trends_failed"})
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
	from := defaultSeriesFrom(period, time.Now())
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse("2006-01-02", v); err == nil {
			from = t
		}
	}

	var (
		points []store.TrendBucket
		err    error
	)
	if a.ops != nil && a.ops.getTrendsSeries != nil {
		points, err = a.ops.getTrendsSeries(r.Context(), period, from)
	} else {
		points, err = a.analytics().GetTrendsSeries(r.Context(), period, from)
	}
	if err != nil {
		if errors.Is(err, store.ErrInvalidPeriod) {
			respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid period", Code: "invalid_period"})
			return
		}
		a.log().Error("get trends series failed", "period", period, "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load trends series", Code: "trends_failed"})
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

func defaultSeriesFrom(period string, now time.Time) time.Time {
	switch period {
	case "month":
		return now.AddDate(0, -6, 0)
	case "year":
		return now.AddDate(-3, 0, 0)
	default:
		return now.AddDate(0, 0, -84)
	}
}

func orInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
