package store

import (
	"context"
	"fmt"
	"time"
)

// validPeriod whitelists trend buckets.
func validPeriod(period string) bool {
	switch period {
	case "week", "month", "year":
		return true
	}
	return false
}

// GetTrendsSummary returns KPI delta vs previous period (§3.2 pattern 3).
func (s *Store) GetTrendsSummary(ctx context.Context, period string) (TrendBucket, error) {
	if !validPeriod(period) {
		return TrendBucket{}, fmt.Errorf("invalid period %q (week|month|year)", period)
	}
	var b TrendBucket
	err := s.pool.QueryRow(ctx, `
WITH bucketed AS (
    SELECT date_trunc($1::TEXT, COALESCE(posted_at, first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh') AS period,
           COUNT(*) AS job_count,
           ROUND(AVG((salary_min_vnd + salary_max_vnd) / 2.0)) AS avg_salary_vnd
    FROM canonical_jobs
    WHERE COALESCE(posted_at, first_seen_at) >= now() - interval '2 years'
    GROUP BY 1
),
ordered AS (
    SELECT period, job_count, avg_salary_vnd,
           LAG(job_count) OVER (ORDER BY period) AS prev_job_count,
           LAG(avg_salary_vnd) OVER (ORDER BY period) AS prev_avg_salary_vnd
    FROM bucketed
)
SELECT period, job_count, prev_job_count, avg_salary_vnd, prev_avg_salary_vnd
FROM ordered
ORDER BY period DESC
LIMIT 1
`, period).Scan(
		&b.Period, &b.JobCount, &b.PrevJobCount, &b.AvgSalaryVND, &b.PrevAvgSalaryVND,
	)
	if err != nil {
		return TrendBucket{}, fmt.Errorf("trends summary: %w", err)
	}
	return b, nil
}

// GetTopSkills returns top skills with current vs previous period counts.
func (s *Store) GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]SkillTrend, error) {
	if !validPeriod(period) {
		return nil, fmt.Errorf("invalid period %q (week|month|year)", period)
	}
	if limit < 1 {
		limit = 20
	}
	args := []any{period, limit}
	conds := []string{}
	if role != "" {
		args = append(args, role)
		conds = append(conds, "c.role = $"+fmt.Sprint(len(args)))
	}
	if level != "" {
		args = append(args, level)
		conds = append(conds, "c.level = $"+fmt.Sprint(len(args)))
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + stringsJoin(conds, " AND ")
	}
	q := `
WITH periods AS (
    SELECT DISTINCT date_trunc($1::TEXT, COALESCE(c.posted_at, c.first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh') AS period
    FROM canonical_jobs c ` + where + `
    ORDER BY period DESC
    LIMIT 2
),
unnested AS (
    SELECT unnest(c.skills) AS skill,
           date_trunc($1::TEXT, COALESCE(c.posted_at, c.first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh') AS period
    FROM canonical_jobs c ` + where + `
),
cur AS (
    SELECT skill, COUNT(*) AS cur_count
    FROM unnested
    WHERE period = (SELECT max(period) FROM periods)
    GROUP BY skill
),
prev AS (
    SELECT skill, COUNT(*) AS prev_count
    FROM unnested
    WHERE period = (SELECT min(period) FROM periods)
    GROUP BY skill
)
SELECT c.skill, c.cur_count, COALESCE(p.prev_count, 0)
FROM cur c
LEFT JOIN prev p ON p.skill = c.skill
ORDER BY c.cur_count DESC
LIMIT $2
`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("top skills: %w", err)
	}
	defer rows.Close()
	var out []SkillTrend
	for rows.Next() {
		var s SkillTrend
		if err := rows.Scan(&s.Skill, &s.CurrentCount, &s.PrevCount); err != nil {
			return nil, fmt.Errorf("scan skill trend: %w", err)
		}
		if s.CurrentCount > 0 {
			pct := float64(s.CurrentCount-s.PrevCount) / float64(s.PrevCount) * 100
			s.PctChange = &pct
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func stringsJoin(ss []string, sep string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}

// GetTrendsSeries returns time series of job count and avg salary.
func (s *Store) GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]TrendBucket, error) {
	if !validPeriod(period) {
		return nil, fmt.Errorf("invalid period %q (week|month|year)", period)
	}
	rows, err := s.pool.Query(ctx, `
SELECT date_trunc($1::TEXT, COALESCE(posted_at, first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh') AS period,
       COUNT(*) AS job_count,
       ROUND(AVG((salary_min_vnd + salary_max_vnd) / 2.0)) AS avg_salary_vnd
FROM canonical_jobs
WHERE COALESCE(posted_at, first_seen_at) >= $2
GROUP BY 1
ORDER BY 1
`, period, from)
	if err != nil {
		return nil, fmt.Errorf("trends series: %w", err)
	}
	defer rows.Close()
	var out []TrendBucket
	for rows.Next() {
		var b TrendBucket
		if err := rows.Scan(&b.Period, &b.JobCount, &b.AvgSalaryVND); err != nil {
			return nil, fmt.Errorf("scan trend bucket: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
