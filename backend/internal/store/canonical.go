package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
)

// FindDedupCandidates implements Tier 2 candidate blocking (§3.2 pattern 2).
func (s *Store) FindDedupCandidates(
	ctx context.Context,
	title string,
	embedding []float32,
	companyNorm string,
	city *string,
	postedAt *time.Time,
	excludeSource string,
) ([]DedupCandidate, error) {
	var vecParam any
	if len(embedding) > 0 {
		vecParam = pgvector.NewVector(embedding)
	}
	const q = `
SELECT id, title, company_raw, skills, summary,
       similarity(title, $1) AS title_sim,
       COALESCE(CASE WHEN embedding IS NOT NULL AND $2::vector IS NOT NULL
                     THEN 1 - (embedding <=> $2::vector)
                     ELSE 0 END, 0) AS vec_sim
FROM canonical_jobs
WHERE company_norm = $3
  AND ($4::TEXT IS NULL OR city IS NULL OR city = $4)
  AND ($6::TEXT = '' OR NOT ($6 = ANY(sources)))
  AND (posted_at IS NULL OR $5::TIMESTAMPTZ IS NULL
       OR posted_at BETWEEN $5::TIMESTAMPTZ - INTERVAL '21 days'
                        AND $5::TIMESTAMPTZ + INTERVAL '21 days')
  AND (
      similarity(title, $1) >= 0.45
      OR (embedding IS NOT NULL AND $2::vector IS NOT NULL AND 1 - (embedding <=> $2::vector) >= 0.82)
  )
ORDER BY GREATEST(
    similarity(title, $1),
    COALESCE(CASE WHEN embedding IS NOT NULL AND $2::vector IS NOT NULL
                  THEN 1 - (embedding <=> $2::vector)
                  ELSE 0 END, 0)
) DESC
LIMIT 5
`
	rows, err := s.pool.Query(ctx, q, title, vecParam, companyNorm, city, postedAt, excludeSource)
	if err != nil {
		return nil, fmt.Errorf("find dedup candidates: %w", err)
	}
	defer rows.Close()

	var out []DedupCandidate
	for rows.Next() {
		var c DedupCandidate
		var summary sql.NullString
		if err := rows.Scan(&c.CanonicalJobID, &c.Title, &c.CompanyRaw, &c.Skills, &summary, &c.TitleSim, &c.VecSim); err != nil {
			return nil, fmt.Errorf("scan dedup candidate: %w", err)
		}
		if summary.Valid {
			c.Summary = &summary.String
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateCanonical(ctx context.Context, c CanonicalJob, embedding []float32) (int64, error) {
	const q = `
INSERT INTO canonical_jobs (
    title, company_raw, company_norm, role, level, skills,
    salary_min, salary_max, salary_currency, salary_negotiable,
    salary_min_vnd, salary_max_vnd, city, district, work_mode,
    exp_years_min, exp_years_max, language_req, domain, summary,
    sources, posted_at, embedding, embedding_model, extraction_version
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10,
    $11, $12, $13, $14, $15,
    $16, $17, $18, $19, $20,
    $21, $22, $23, $24, $25
)
RETURNING id
`
	var id int64
	err := s.pool.QueryRow(ctx, q,
		c.Title, c.CompanyRaw, c.CompanyNorm, c.Role, c.Level, c.Skills,
		c.SalaryMin, c.SalaryMax, c.SalaryCurrency, c.SalaryNegotiable,
		c.SalaryMinVND, c.SalaryMaxVND, c.City, c.District, c.WorkMode,
		c.ExpYearsMin, c.ExpYearsMax, c.LanguageReq, c.Domain, c.Summary,
		c.Sources, c.PostedAt, pgvector.NewVector(embedding), c.EmbeddingModel, c.ExtractionVersion,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create canonical: %w", err)
	}
	return id, nil
}

// MergeIntoCanonical adds source/skills to an existing canonical job and refreshes last_seen_at.
func (s *Store) MergeIntoCanonical(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error {
	const q = `
UPDATE canonical_jobs
SET sources = ARRAY(SELECT DISTINCT x FROM unnest(sources || ARRAY[$2::TEXT]) AS x),
    skills = ARRAY(SELECT DISTINCT x FROM unnest(skills || $3::TEXT[]) AS x),
    last_seen_at = $4,
    updated_at = now()
WHERE id = $1
`
	if _, err := s.pool.Exec(ctx, q, canonicalID, source, skills, lastSeen); err != nil {
		return fmt.Errorf("merge into canonical: %w", err)
	}
	return nil
}

// ListJobs returns canonical jobs matching the filter, never raw JD/payload.
func (s *Store) ListJobs(ctx context.Context, f JobFilter) ([]CanonicalJob, int64, error) {
	page := f.Page
	if page < 1 {
		page = 1
	}
	pageSize := f.PageSize
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize

	args := []any{}
	conds := []string{}

	addCond := func(cond string, arg any) {
		args = append(args, arg)
		conds = append(conds, cond+" = $"+fmt.Sprint(len(args)))
	}

	if f.Query != "" {
		args = append(args, f.Query)
		conds = append(conds, "title ILIKE $"+fmt.Sprint(len(args)))
	}
	if f.Role != "" {
		addCond("role", f.Role)
	}
	if f.Level != "" {
		addCond("level", f.Level)
	}
	if f.City != "" {
		addCond("city", f.City)
	}
	if f.WorkMode != "" {
		addCond("work_mode", f.WorkMode)
	}
	if f.Source != "" {
		args = append(args, f.Source)
		conds = append(conds, "$"+fmt.Sprint(len(args))+" = ANY(sources)")
	}
	if f.Skill != "" {
		args = append(args, f.Skill)
		conds = append(conds, "$"+fmt.Sprint(len(args))+" = ANY(skills)")
	}
	if f.SalaryMinVND != nil {
		addCond("salary_min_vnd", *f.SalaryMinVND)
	}
	if f.PostedWithinDays > 0 {
		args = append(args, f.PostedWithinDays)
		conds = append(conds, "posted_at >= now() - make_interval(days => $"+fmt.Sprint(len(args))+")")
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	order := "ORDER BY last_seen_at DESC"
	switch f.Sort {
	case "posted_at_desc":
		order = "ORDER BY posted_at DESC NULLS LAST"
	case "salary_desc":
		order = "ORDER BY COALESCE(salary_max_vnd, salary_min_vnd) DESC NULLS LAST"
	}

	countQ := "SELECT COUNT(*) FROM canonical_jobs " + where
	var total int64
	if err := s.pool.QueryRow(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count jobs: %w", err)
	}

	dataQ := `
SELECT id, title, company_raw, company_norm, role, level, skills,
       salary_min, salary_max, salary_currency, salary_negotiable,
       salary_min_vnd, salary_max_vnd, city, district, work_mode,
       exp_years_min, exp_years_max, language_req, domain, summary,
       sources, posted_at, first_seen_at, last_seen_at, embedding,
       embedding_model, extraction_version, created_at, updated_at
FROM canonical_jobs ` + where + ` ` + order + `
LIMIT $` + fmt.Sprint(len(args)+1) + ` OFFSET $` + fmt.Sprint(len(args)+2)
	args = append(args, pageSize, offset)

	rows, err := s.pool.Query(ctx, dataQ, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	var out []CanonicalJob
	for rows.Next() {
		var c CanonicalJob
		if err := scanCanonicalJob(rows, &c); err != nil {
			return nil, 0, fmt.Errorf("scan job: %w", err)
		}
		out = append(out, c)
	}
	return out, total, rows.Err()
}

func scanCanonicalJob(rows pgx.Rows, c *CanonicalJob) error {
	var emb *pgvector.Vector
	if err := rows.Scan(
		&c.ID, &c.Title, &c.CompanyRaw, &c.CompanyNorm, &c.Role, &c.Level, &c.Skills,
		&c.SalaryMin, &c.SalaryMax, &c.SalaryCurrency, &c.SalaryNegotiable,
		&c.SalaryMinVND, &c.SalaryMaxVND, &c.City, &c.District, &c.WorkMode,
		&c.ExpYearsMin, &c.ExpYearsMax, &c.LanguageReq, &c.Domain, &c.Summary,
		&c.Sources, &c.PostedAt, &c.FirstSeenAt, &c.LastSeenAt, &emb,
		&c.EmbeddingModel, &c.ExtractionVersion, &c.CreatedAt, &c.UpdatedAt,
	); err != nil {
		return err
	}
	// pgvector's pgx codec only decodes into *pgvector.Vector (and the codec
	// rejects NULL); a **pgvector.Vector target is NULL-aware, so convert after.
	if emb != nil {
		c.Embedding = emb.Slice()
	}
	return nil
}

// GetJobDetail returns normalized metrics and source links, never raw JD/payload.
func (s *Store) GetJobDetail(ctx context.Context, id int64) (CanonicalJob, []SourceLink, error) {
	var c CanonicalJob
	var emb *pgvector.Vector
	err := s.pool.QueryRow(ctx, `
SELECT id, title, company_raw, company_norm, role, level, skills,
       salary_min, salary_max, salary_currency, salary_negotiable,
       salary_min_vnd, salary_max_vnd, city, district, work_mode,
       exp_years_min, exp_years_max, language_req, domain, summary,
       sources, posted_at, first_seen_at, last_seen_at, embedding,
       embedding_model, extraction_version, created_at, updated_at
FROM canonical_jobs WHERE id = $1
`, id).Scan(
		&c.ID, &c.Title, &c.CompanyRaw, &c.CompanyNorm, &c.Role, &c.Level, &c.Skills,
		&c.SalaryMin, &c.SalaryMax, &c.SalaryCurrency, &c.SalaryNegotiable,
		&c.SalaryMinVND, &c.SalaryMaxVND, &c.City, &c.District, &c.WorkMode,
		&c.ExpYearsMin, &c.ExpYearsMax, &c.LanguageReq, &c.Domain, &c.Summary,
		&c.Sources, &c.PostedAt, &c.FirstSeenAt, &c.LastSeenAt, &emb,
		&c.EmbeddingModel, &c.ExtractionVersion, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return CanonicalJob{}, nil, fmt.Errorf("get job detail: %w", err)
	}
	if emb != nil {
		c.Embedding = emb.Slice()
	}
	rows, err := s.pool.Query(ctx, `
SELECT source, url FROM job_postings WHERE canonical_job_id = $1 ORDER BY id
`, id)
	if err != nil {
		return CanonicalJob{}, nil, fmt.Errorf("get source links: %w", err)
	}
	defer rows.Close()
	var links []SourceLink
	for rows.Next() {
		var l SourceLink
		if err := rows.Scan(&l.Source, &l.URL); err != nil {
			return CanonicalJob{}, nil, fmt.Errorf("scan source link: %w", err)
		}
		links = append(links, l)
	}
	return c, links, rows.Err()
}

// GetFacets returns distinct filter values for the UI.
func (s *Store) GetFacets(ctx context.Context) (Facets, error) {
	var f Facets
	qs := []struct {
		dest *[]string
		q    string
	}{
		{&f.Cities, "SELECT DISTINCT city FROM canonical_jobs WHERE city IS NOT NULL ORDER BY city"},
		{&f.Roles, "SELECT DISTINCT role FROM canonical_jobs WHERE role IS NOT NULL ORDER BY role"},
		{&f.Levels, "SELECT DISTINCT level FROM canonical_jobs WHERE level IS NOT NULL ORDER BY level"},
		{&f.Sources, "SELECT DISTINCT source FROM source_configs ORDER BY source"},
		{&f.WorkModes, "SELECT DISTINCT work_mode FROM canonical_jobs WHERE work_mode IS NOT NULL ORDER BY work_mode"},
		{&f.Skills, "SELECT DISTINCT x FROM canonical_jobs, unnest(skills) AS x ORDER BY x"},
	}
	for _, q := range qs {
		rows, err := s.pool.Query(ctx, q.q)
		if err != nil {
			return Facets{}, fmt.Errorf("facets: %w", err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return Facets{}, fmt.Errorf("scan facet: %w", err)
			}
			*q.dest = append(*q.dest, v)
		}
		rows.Close()
	}
	return f, nil
}

// MatchCandidates implements §3.2 pattern 4 (hybrid filter + iterative HNSW scan).
func (s *Store) MatchCandidates(ctx context.Context, embedding []float32, f CVMatchFilter, limit int) ([]CVMatchCandidate, error) {
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	var out []CVMatchCandidate
	err := s.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL hnsw.iterative_scan = relaxed_order"); err != nil {
			return fmt.Errorf("set iterative_scan: %w", err)
		}
		if _, err := tx.Exec(ctx, "SET LOCAL hnsw.ef_search = 100"); err != nil {
			return fmt.Errorf("set ef_search: %w", err)
		}

		args := []any{pgvector.NewVector(embedding)}
		conds := []string{"c.embedding IS NOT NULL"}

		if f.PostedWithin > 0 {
			args = append(args, f.PostedWithin)
			conds = append(conds, "COALESCE(c.posted_at, c.first_seen_at) >= now() - make_interval(days => $"+fmt.Sprint(len(args))+")")
		}
		if f.City != nil {
			args = append(args, *f.City)
			conds = append(conds, "c.city = $"+fmt.Sprint(len(args)))
		}
		if f.WorkMode != nil {
			args = append(args, *f.WorkMode)
			conds = append(conds, "c.work_mode = $"+fmt.Sprint(len(args)))
		}
		if f.Level != nil {
			args = append(args, *f.Level)
			conds = append(conds, "c.level = $"+fmt.Sprint(len(args)))
		}
		if f.Role != nil {
			args = append(args, *f.Role)
			conds = append(conds, "c.role = $"+fmt.Sprint(len(args)))
		}
		if f.Source != nil {
			args = append(args, *f.Source)
			conds = append(conds, "$"+fmt.Sprint(len(args))+" = ANY(c.sources)")
		}
		if f.MinSalary != nil {
			args = append(args, *f.MinSalary)
			conds = append(conds, "COALESCE(c.salary_max_vnd, c.salary_min_vnd) >= $"+fmt.Sprint(len(args)))
		}

		where := strings.Join(conds, " AND ")
		q := `
SELECT c.id, c.title, c.company_raw, c.city, c.work_mode, c.level, c.role,
       c.skills, c.salary_min_vnd, c.salary_max_vnd, c.posted_at,
       1 - (c.embedding <=> $1) AS vector_sim,
       COALESCE(
           jsonb_agg(jsonb_build_object('source', jp.source, 'url', jp.url))
           FILTER (WHERE jp.id IS NOT NULL), '[]'::jsonb
       ) AS source_links
FROM canonical_jobs c
LEFT JOIN job_postings jp ON jp.canonical_job_id = c.id
WHERE ` + where + `
GROUP BY c.id
ORDER BY c.embedding <=> $1
LIMIT $` + fmt.Sprint(len(args)+1)
		args = append(args, limit)

		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("match candidates: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var c CVMatchCandidate
			var linksJSON []byte
			if err := rows.Scan(
				&c.ID, &c.Title, &c.CompanyRaw, &c.City, &c.WorkMode, &c.Level, &c.Role,
				&c.Skills, &c.SalaryMinVND, &c.SalaryMaxVND, &c.PostedAt,
				&c.VectorSim, &linksJSON,
			); err != nil {
				return fmt.Errorf("scan candidate: %w", err)
			}
			if err := json.Unmarshal(linksJSON, &c.SourceLinks); err != nil {
				return fmt.Errorf("unmarshal source links: %w", err)
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
