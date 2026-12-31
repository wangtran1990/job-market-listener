package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	if strings.TrimSpace(companyNorm) == "" {
		return nil, nil
	}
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
  AND ($6::TEXT = '' OR NOT (sources @> ARRAY[$6::TEXT]))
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
	skills := c.Skills
	if skills == nil {
		skills = []string{}
	}
	langReq := c.LanguageReq
	if langReq == nil {
		langReq = []string{}
	}
	sources := c.Sources
	if sources == nil {
		sources = []string{}
	}
	var vecParam any
	if len(embedding) > 0 {
		vecParam = pgvector.NewVector(embedding)
	}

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
		c.Title, c.CompanyRaw, c.CompanyNorm, c.Role, c.Level, skills,
		c.SalaryMin, c.SalaryMax, c.SalaryCurrency, c.SalaryNegotiable,
		c.SalaryMinVND, c.SalaryMaxVND, c.City, c.District, c.WorkMode,
		c.ExpYearsMin, c.ExpYearsMax, langReq, c.Domain, c.Summary,
		sources, c.PostedAt, vecParam, c.EmbeddingModel, c.ExtractionVersion,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create canonical: %w", err)
	}
	return id, nil
}

// MergeIntoCanonical adds source/skills to an existing canonical job and refreshes last_seen_at.
func (s *Store) MergeIntoCanonical(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error {
	if skills == nil {
		skills = []string{}
	}
	const q = `
UPDATE canonical_jobs
SET sources = ARRAY(SELECT DISTINCT x FROM unnest(COALESCE(sources, '{}') || ARRAY[$2::TEXT]) AS x WHERE x IS NOT NULL),
    skills = ARRAY(SELECT DISTINCT x FROM unnest(COALESCE(skills, '{}') || COALESCE($3::TEXT[], '{}')) AS x WHERE x IS NOT NULL),
    last_seen_at = GREATEST(last_seen_at, $4),
    updated_at = now()
WHERE id = $1
`
	if _, err := s.pool.Exec(ctx, q, canonicalID, source, skills, lastSeen); err != nil {
		return fmt.Errorf("merge into canonical: %w", err)
	}
	return nil
}

// UpdateCanonical updates an existing canonical job in place when a linked posting is
// re-extracted after its content_hash changed, preserving cross-source metadata and
// returning (false, 0, nil) if the canonical row no longer exists.
func (s *Store) UpdateCanonical(ctx context.Context, id int64, c CanonicalJob, embedding []float32, lastSeen time.Time) (updated bool, sourceCount int, err error) {
	skills := c.Skills
	if skills == nil {
		skills = []string{}
	}
	langReq := c.LanguageReq
	if langReq == nil {
		langReq = []string{}
	}
	sources := c.Sources
	if sources == nil {
		sources = []string{}
	}
	if lastSeen.IsZero() {
		lastSeen = time.Now().UTC()
	}
	var vecParam any
	if len(embedding) > 0 {
		vecParam = pgvector.NewVector(embedding)
	}

	const q = `
UPDATE canonical_jobs
SET title              = $2,
    company_raw        = $3,
    company_norm       = $4,
    role               = $5,
    level              = $6,
    skills             = CASE
                           WHEN cardinality(COALESCE(sources, '{}')) > 1
                           THEN ARRAY(SELECT DISTINCT x FROM unnest(COALESCE(skills, '{}') || COALESCE($7::TEXT[], '{}')) AS x WHERE x IS NOT NULL)
                           ELSE $7::TEXT[]
                         END,
    salary_min         = $8,
    salary_max         = $9,
    salary_currency    = $10,
    salary_negotiable  = $11,
    salary_min_vnd     = $12,
    salary_max_vnd     = $13,
    city               = $14,
    district           = $15,
    work_mode          = $16,
    exp_years_min      = $17,
    exp_years_max      = $18,
    language_req       = $19,
    domain             = $20,
    summary            = $21,
    sources            = ARRAY(SELECT DISTINCT x FROM unnest(COALESCE(sources, '{}') || COALESCE($22::TEXT[], '{}')) AS x WHERE x IS NOT NULL),
    posted_at          = COALESCE($23, posted_at),
    embedding          = COALESCE($24::vector, embedding),
    embedding_model    = COALESCE($25, embedding_model),
    extraction_version = $26,
    last_seen_at       = GREATEST(last_seen_at, first_seen_at, $27),
    updated_at         = now()
WHERE id = $1
RETURNING cardinality(sources)
`
	err = s.pool.QueryRow(ctx, q,
		id,
		c.Title, c.CompanyRaw, c.CompanyNorm, c.Role, c.Level, skills,
		c.SalaryMin, c.SalaryMax, c.SalaryCurrency, c.SalaryNegotiable,
		c.SalaryMinVND, c.SalaryMaxVND, c.City, c.District, c.WorkMode,
		c.ExpYearsMin, c.ExpYearsMax, langReq, c.Domain, c.Summary,
		sources, c.PostedAt, vecParam, c.EmbeddingModel, c.ExtractionVersion, lastSeen,
	).Scan(&sourceCount)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, 0, nil
		}
		return false, 0, fmt.Errorf("update canonical: %w", err)
	}
	return true, sourceCount, nil
}

// PruneOrphanCanonicals deletes canonical_jobs rows older than 1 minute that have no
// referencing job_postings rows. Related dedup_decisions rows cascade cleanly.
func (s *Store) PruneOrphanCanonicals(ctx context.Context) (int64, error) {
	const q = `
DELETE FROM canonical_jobs c
WHERE c.created_at < NOW() - INTERVAL '1 minute'
  AND NOT EXISTS (
      SELECT 1 FROM job_postings jp
      WHERE jp.canonical_job_id = c.id
  )
`
	cmd, err := s.pool.Exec(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("prune orphan canonicals: %w", err)
	}
	return cmd.RowsAffected(), nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLikePattern(q string) string {
	return "%" + likeEscaper.Replace(q) + "%"
}

// ListJobs returns canonical jobs matching the filter, never raw JD/payload or embedding.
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

	addEq := func(col string, arg any) {
		args = append(args, arg)
		conds = append(conds, col+" = $"+fmt.Sprint(len(args)))
	}

	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, escapeLikePattern(q))
		p := "$" + fmt.Sprint(len(args))
		conds = append(conds, `(title ILIKE `+p+` ESCAPE '\' OR company_raw ILIKE `+p+` ESCAPE '\')`)
	}
	if f.Role != "" {
		addEq("role", f.Role)
	}
	if f.Level != "" {
		addEq("level", f.Level)
	}
	if f.City != "" {
		addEq("city", f.City)
	}
	if f.WorkMode != "" {
		addEq("work_mode", f.WorkMode)
	}
	if f.Source != "" {
		args = append(args, f.Source)
		conds = append(conds, "sources @> ARRAY[$"+fmt.Sprint(len(args))+"::TEXT]")
	}
	if f.Skill != "" {
		args = append(args, f.Skill)
		conds = append(conds, "skills @> ARRAY[$"+fmt.Sprint(len(args))+"::TEXT]")
	}
	if f.SalaryMinVND != nil {
		args = append(args, *f.SalaryMinVND)
		conds = append(conds, "COALESCE(salary_max_vnd, salary_min_vnd) >= $"+fmt.Sprint(len(args)))
	}
	if f.PostedWithinDays > 0 {
		args = append(args, f.PostedWithinDays)
		conds = append(conds, "COALESCE(posted_at, first_seen_at) >= now() - make_interval(days => $"+fmt.Sprint(len(args))+")")
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	order := "ORDER BY last_seen_at DESC"
	switch f.Sort {
	case "posted_at_desc":
		order = "ORDER BY COALESCE(posted_at, first_seen_at) DESC"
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
       sources, posted_at, first_seen_at, last_seen_at,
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
	return rows.Scan(
		&c.ID, &c.Title, &c.CompanyRaw, &c.CompanyNorm, &c.Role, &c.Level, &c.Skills,
		&c.SalaryMin, &c.SalaryMax, &c.SalaryCurrency, &c.SalaryNegotiable,
		&c.SalaryMinVND, &c.SalaryMaxVND, &c.City, &c.District, &c.WorkMode,
		&c.ExpYearsMin, &c.ExpYearsMax, &c.LanguageReq, &c.Domain, &c.Summary,
		&c.Sources, &c.PostedAt, &c.FirstSeenAt, &c.LastSeenAt,
		&c.EmbeddingModel, &c.ExtractionVersion, &c.CreatedAt, &c.UpdatedAt,
	)
}

// GetJobDetail returns normalized metrics and source links, never raw JD/payload or embedding.
func (s *Store) GetJobDetail(ctx context.Context, id int64) (CanonicalJob, []SourceLink, error) {
	var c CanonicalJob
	err := s.pool.QueryRow(ctx, `
SELECT id, title, company_raw, company_norm, role, level, skills,
       salary_min, salary_max, salary_currency, salary_negotiable,
       salary_min_vnd, salary_max_vnd, city, district, work_mode,
       exp_years_min, exp_years_max, language_req, domain, summary,
       sources, posted_at, first_seen_at, last_seen_at,
       embedding_model, extraction_version, created_at, updated_at
FROM canonical_jobs WHERE id = $1
`, id).Scan(
		&c.ID, &c.Title, &c.CompanyRaw, &c.CompanyNorm, &c.Role, &c.Level, &c.Skills,
		&c.SalaryMin, &c.SalaryMax, &c.SalaryCurrency, &c.SalaryNegotiable,
		&c.SalaryMinVND, &c.SalaryMaxVND, &c.City, &c.District, &c.WorkMode,
		&c.ExpYearsMin, &c.ExpYearsMax, &c.LanguageReq, &c.Domain, &c.Summary,
		&c.Sources, &c.PostedAt, &c.FirstSeenAt, &c.LastSeenAt,
		&c.EmbeddingModel, &c.ExtractionVersion, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return CanonicalJob{}, nil, fmt.Errorf("get job detail: %w", err)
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
	f := Facets{
		Cities:    []string{},
		Roles:     []string{},
		Levels:    []string{},
		Sources:   []string{},
		WorkModes: []string{},
		Skills:    []string{},
	}
	qs := []struct {
		dest *[]string
		q    string
	}{
		{&f.Cities, "SELECT DISTINCT city FROM canonical_jobs WHERE city IS NOT NULL ORDER BY city"},
		{&f.Roles, "SELECT DISTINCT role FROM canonical_jobs WHERE role IS NOT NULL ORDER BY role"},
		{&f.Levels, "SELECT DISTINCT level FROM canonical_jobs WHERE level IS NOT NULL ORDER BY level"},
		{&f.Sources, "SELECT DISTINCT source FROM source_configs ORDER BY source"},
		{&f.WorkModes, "SELECT DISTINCT work_mode FROM canonical_jobs WHERE work_mode IS NOT NULL ORDER BY work_mode"},
		{&f.Skills, "SELECT x FROM canonical_jobs, unnest(skills) AS x GROUP BY x ORDER BY COUNT(*) DESC, x ASC LIMIT 200"},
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
		if err := rows.Err(); err != nil {
			rows.Close()
			return Facets{}, fmt.Errorf("facets rows: %w", err)
		}
		rows.Close()
	}
	return f, nil
}

// MatchCandidates implements §3.2 pattern 4 (hybrid filter + iterative HNSW scan).
func (s *Store) MatchCandidates(ctx context.Context, embedding []float32, f CVMatchFilter, limit int) ([]CVMatchCandidate, error) {
	if len(embedding) == 0 {
		return nil, errors.New("match candidates: empty embedding")
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin read-only tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SET LOCAL hnsw.iterative_scan = relaxed_order"); err != nil {
		return nil, fmt.Errorf("set iterative_scan: %w", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL hnsw.ef_search = 100"); err != nil {
		return nil, fmt.Errorf("set ef_search: %w", err)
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
		conds = append(conds, "c.sources @> ARRAY[$"+fmt.Sprint(len(args))+"::TEXT]")
	}
	if f.MinSalary != nil {
		args = append(args, *f.MinSalary)
		conds = append(conds, "COALESCE(c.salary_max_vnd, c.salary_min_vnd) >= $"+fmt.Sprint(len(args)))
	}

	where := strings.Join(conds, " AND ")
	q := `
WITH top_jobs AS (
    SELECT c.id, c.title, c.company_raw, c.city, c.work_mode, c.level, c.role,
           c.skills, c.salary_negotiable, c.salary_min_vnd, c.salary_max_vnd,
           c.sources, c.posted_at, c.last_seen_at,
           1 - (c.embedding <=> $1) AS vector_sim
    FROM canonical_jobs c
    WHERE ` + where + `
    ORDER BY c.embedding <=> $1
    LIMIT $` + fmt.Sprint(len(args)+1) + `
)
SELECT t.id, t.title, t.company_raw, t.city, t.work_mode, t.level, t.role,
       t.skills, t.salary_negotiable, t.salary_min_vnd, t.salary_max_vnd,
       t.sources, t.posted_at, t.last_seen_at,
       t.vector_sim,
       COALESCE(
           (SELECT jsonb_agg(jsonb_build_object('source', jp.source, 'url', jp.url) ORDER BY jp.id)
            FROM job_postings jp
            WHERE jp.canonical_job_id = t.id),
           '[]'::jsonb
       ) AS source_links
FROM top_jobs t
ORDER BY t.vector_sim DESC
`
	args = append(args, limit)

	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("match candidates: %w", err)
	}
	defer rows.Close()

	var out []CVMatchCandidate
	for rows.Next() {
		var c CVMatchCandidate
		var linksJSON []byte
		if err := rows.Scan(
			&c.ID, &c.Title, &c.CompanyRaw, &c.City, &c.WorkMode, &c.Level, &c.Role,
			&c.Skills, &c.SalaryNegotiable, &c.SalaryMinVND, &c.SalaryMaxVND,
			&c.Sources, &c.PostedAt, &c.LastSeenAt,
			&c.VectorSim, &linksJSON,
		); err != nil {
			return nil, fmt.Errorf("scan candidate: %w", err)
		}
		if err := json.Unmarshal(linksJSON, &c.SourceLinks); err != nil {
			return nil, fmt.Errorf("unmarshal source links: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("match candidates rows: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit read-only tx: %w", err)
	}
	return out, nil
}

// PruneOldEmbeddings clears embedding vectors on canonical jobs older than olderThanDays.
func (s *Store) PruneOldEmbeddings(ctx context.Context, olderThanDays int) (int64, error) {
	if olderThanDays <= 0 {
		return 0, nil
	}
	const q = `
UPDATE canonical_jobs
SET embedding = NULL,
    embedding_model = NULL
WHERE embedding IS NOT NULL
  AND COALESCE(posted_at, first_seen_at) < NOW() - make_interval(days => $1)
`
	cmd, err := s.pool.Exec(ctx, q, olderThanDays)
	if err != nil {
		return 0, fmt.Errorf("prune old embeddings: %w", err)
	}
	return cmd.RowsAffected(), nil
}
