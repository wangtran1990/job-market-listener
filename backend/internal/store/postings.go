package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// UpsertPosting implements Tier 1 deterministic upsert (§3.2 pattern 1).
// When content_hash is unchanged, extracted_metrics / extraction_status are preserved.
// When content_hash changes, extraction_status, dedup_status, extraction_error, and claimed_at reset.
func (s *Store) UpsertPosting(ctx context.Context, p JobPosting) (id int64, isNew bool, changed bool, err error) {
	rawPayload := p.RawPayload
	if len(rawPayload) == 0 {
		rawPayload = json.RawMessage(`{}`)
	}
	const q = `
WITH existing AS (
    SELECT id, content_hash
    FROM job_postings
    WHERE source = $1 AND source_job_id = $2
),
upserted AS (
    INSERT INTO job_postings (
        source, source_job_id, last_crawl_run_id, url, url_norm,
        content_hash, raw_payload, raw_title, company_raw, company_norm, city, posted_at
    ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
    ON CONFLICT (source, source_job_id) DO UPDATE SET
        last_crawl_run_id   = EXCLUDED.last_crawl_run_id,
        url                 = EXCLUDED.url,
        url_norm            = EXCLUDED.url_norm,
        last_seen_at        = now(),
        posted_at           = COALESCE(EXCLUDED.posted_at, job_postings.posted_at),
        raw_title           = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN EXCLUDED.raw_title ELSE job_postings.raw_title END,
        company_raw         = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN EXCLUDED.company_raw ELSE job_postings.company_raw END,
        company_norm        = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN EXCLUDED.company_norm ELSE job_postings.company_norm END,
        city                = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN EXCLUDED.city ELSE job_postings.city END,
        content_hash        = EXCLUDED.content_hash,
        raw_payload         = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN EXCLUDED.raw_payload ELSE job_postings.raw_payload END,
        extraction_status   = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN 'pending' ELSE job_postings.extraction_status END,
        extraction_attempts = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN 0 ELSE job_postings.extraction_attempts END,
        extraction_error    = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN NULL ELSE job_postings.extraction_error END,
        claimed_at          = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN NULL ELSE job_postings.claimed_at END,
        dedup_status        = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                   THEN 'pending' ELSE job_postings.dedup_status END
    RETURNING id
)
SELECT u.id, e.id IS NULL, e.content_hash IS DISTINCT FROM $6
FROM upserted u
LEFT JOIN existing e ON true
`
	err = s.pool.QueryRow(ctx, q,
		p.Source, p.SourceJobID, p.LastCrawlRunID, p.URL, p.URLNorm,
		p.ContentHash, rawPayload, p.RawTitle, p.CompanyRaw, p.CompanyNorm, p.City, p.PostedAt,
	).Scan(&id, &isNew, &changed)
	if err != nil {
		return 0, false, false, fmt.Errorf("upsert posting: %w", err)
	}
	return id, isNew, changed, nil
}

func (s *Store) ClaimPendingExtraction(ctx context.Context, limit int) ([]JobPosting, error) {
	if limit < 1 {
		return nil, nil
	}
	const q = `
UPDATE job_postings
SET extraction_status = 'processing',
    claimed_at = now()
WHERE id IN (
    SELECT id FROM job_postings
    WHERE extraction_status = 'pending'
    ORDER BY id
    FOR UPDATE SKIP LOCKED
    LIMIT $1
)
RETURNING id, source, source_job_id, canonical_job_id, last_crawl_run_id,
          url, url_norm, content_hash, raw_payload, raw_title, company_raw,
          company_norm, city, extraction_version, extraction_status,
          extraction_attempts, extraction_error, claimed_at, extracted_at, dedup_status,
          posted_at, first_seen_at, last_seen_at
`
	rows, err := s.pool.Query(ctx, q, limit)
	return scanPostings(rows, err)
}

// ReleaseToPending returns a claimed 'processing' posting back to 'pending' (e.g. on
// graceful shutdown or daily token budget exhaustion) without burning an attempt.
func (s *Store) ReleaseToPending(ctx context.Context, id int64) error {
	const q = `
UPDATE job_postings
SET extraction_status = 'pending',
    claimed_at = NULL
WHERE id = $1
  AND extraction_status = 'processing'
`
	if _, err := s.pool.Exec(ctx, q, id); err != nil {
		return fmt.Errorf("release to pending: %w", err)
	}
	return nil
}

// ReleaseClaimedPosting returns a claimed 'processing' posting back to 'pending'
// while recording extraction_error for diagnostics, without incrementing extraction_attempts.
func (s *Store) ReleaseClaimedPosting(ctx context.Context, id int64, errMsg string) error {
	const q = `
UPDATE job_postings
SET extraction_status = 'pending',
    claimed_at = NULL,
    extraction_error = $2
WHERE id = $1
  AND extraction_status = 'processing'
`
	if _, err := s.pool.Exec(ctx, q, id, errMsg); err != nil {
		return fmt.Errorf("release claimed posting: %w", err)
	}
	return nil
}

// RecoverStaleProcessing resets postings stuck in 'processing' longer than olderThan back to 'pending'.
func (s *Store) RecoverStaleProcessing(ctx context.Context, olderThan time.Duration) (int64, error) {
	if olderThan <= 0 {
		olderThan = 15 * time.Minute
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	const q = `
UPDATE job_postings
SET extraction_status = 'pending',
    claimed_at = NULL
WHERE extraction_status = 'processing'
  AND COALESCE(claimed_at, last_seen_at) < $1
`
	cmd, err := s.pool.Exec(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("recover stale processing: %w", err)
	}
	return cmd.RowsAffected(), nil
}

// ListPendingDedup returns extracted postings whose deduplication is still 'pending'.
func (s *Store) ListPendingDedup(ctx context.Context, limit int) ([]JobPosting, error) {
	if limit < 1 {
		return nil, nil
	}
	const q = `
SELECT id, source, source_job_id, canonical_job_id, last_crawl_run_id,
       url, url_norm, content_hash, raw_payload, raw_title, company_raw,
       company_norm, city, extracted_metrics, extraction_version, extraction_status,
       extraction_attempts, extraction_error, claimed_at, extracted_at, dedup_status,
       posted_at, first_seen_at, last_seen_at
FROM job_postings
WHERE extraction_status = 'done'
  AND dedup_status = 'pending'
ORDER BY id
LIMIT $1
`
	rows, err := s.pool.Query(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("list pending dedup: %w", err)
	}
	defer rows.Close()

	var out []JobPosting
	for rows.Next() {
		var p JobPosting
		var metricsJSON []byte
		var extractionError sql.NullString
		var lastSeen sql.NullTime
		if err := rows.Scan(
			&p.ID, &p.Source, &p.SourceJobID, &p.CanonicalJobID, &p.LastCrawlRunID,
			&p.URL, &p.URLNorm, &p.ContentHash, &p.RawPayload, &p.RawTitle,
			&p.CompanyRaw, &p.CompanyNorm, &p.City, &metricsJSON, &p.ExtractionVersion,
			&p.ExtractionStatus, &p.ExtractionAttempts, &extractionError, &p.ClaimedAt,
			&p.ExtractedAt, &p.DedupStatus, &p.PostedAt, &p.FirstSeenAt, &lastSeen,
		); err != nil {
			return nil, fmt.Errorf("scan pending dedup posting: %w", err)
		}
		if extractionError.Valid {
			p.ExtractionError = &extractionError.String
		}
		if lastSeen.Valid {
			p.LastSeenAt = lastSeen.Time
		}
		if len(metricsJSON) > 0 {
			var m ExtractedMetrics
			if err := json.Unmarshal(metricsJSON, &m); err != nil {
				return nil, fmt.Errorf("unmarshal extracted metrics: %w", err)
			}
			p.ExtractedMetrics = &m
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) MarkExtracted(ctx context.Context, id int64, metrics ExtractedMetrics, version int) error {
	metricsJSON, err := json.Marshal(metrics)
	if err != nil {
		return fmt.Errorf("marshal metrics: %w", err)
	}
	const q = `
UPDATE job_postings
SET extraction_status = 'done',
    extraction_error = NULL,
    claimed_at = NULL,
    extracted_at = now(),
    extracted_metrics = $2,
    extraction_version = $3
WHERE id = $1
`
	if _, err := s.pool.Exec(ctx, q, id, metricsJSON, version); err != nil {
		return fmt.Errorf("mark extracted: %w", err)
	}
	return nil
}

func (s *Store) MarkExtractFailed(ctx context.Context, id int64, errMsg string, maxAttempts int) error {
	const q = `
UPDATE job_postings
SET extraction_attempts = extraction_attempts + 1,
    extraction_error = $2,
    claimed_at = NULL,
    extraction_status = CASE WHEN extraction_attempts + 1 >= $3 THEN 'dead' ELSE 'pending' END
WHERE id = $1
`
	if _, err := s.pool.Exec(ctx, q, id, errMsg, maxAttempts); err != nil {
		return fmt.Errorf("mark extract failed: %w", err)
	}
	return nil
}

func (s *Store) MarkDedupResult(ctx context.Context, postingID int64, canonicalID *int64, status string) error {
	const q = `
UPDATE job_postings
SET canonical_job_id = $2,
    dedup_status = $3
WHERE id = $1
`
	if _, err := s.pool.Exec(ctx, q, postingID, canonicalID, status); err != nil {
		return fmt.Errorf("mark dedup result: %w", err)
	}
	return nil
}

// CompactFinalizedPostings clears raw_payload and extracted_metrics for postings
// that have finished both extraction and deduplication.
func (s *Store) CompactFinalizedPostings(ctx context.Context) (int64, error) {
	const q = `
UPDATE job_postings
SET raw_payload = '{}'::jsonb,
    extracted_metrics = NULL
WHERE extraction_status = 'done'
  AND dedup_status IN ('linked', 'canonical_created')
  AND (raw_payload <> '{}'::jsonb OR extracted_metrics IS NOT NULL)
`
	cmd, err := s.pool.Exec(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("compact finalized postings: %w", err)
	}
	return cmd.RowsAffected(), nil
}

func (s *Store) RetryDead(ctx context.Context) (int64, error) {
	const q = `
UPDATE job_postings
SET extraction_status   = CASE WHEN extraction_status = 'dead' THEN 'pending' ELSE extraction_status END,
    extraction_attempts = CASE WHEN extraction_status = 'dead' THEN 0 ELSE extraction_attempts END,
    extraction_error    = NULL,
    claimed_at          = CASE WHEN extraction_status = 'dead' THEN NULL ELSE claimed_at END,
    dedup_status        = 'pending'
WHERE extraction_status = 'dead'
   OR (extraction_status = 'done' AND dedup_status = 'failed')
`
	cmd, err := s.pool.Exec(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("retry dead: %w", err)
	}
	return cmd.RowsAffected(), nil
}

// ListKnownPostingTimestamps returns source_job_id -> COALESCE(posted_at, first_seen_at)
// for already-extracted postings of a source so adapters can skip redundant detail fetches.
func (s *Store) ListKnownPostingTimestamps(ctx context.Context, source string) (map[string]time.Time, error) {
	const q = `
SELECT source_job_id, COALESCE(posted_at, first_seen_at)
FROM job_postings
WHERE source = $1
  AND extraction_status = 'done'
`
	rows, err := s.pool.Query(ctx, q, source)
	if err != nil {
		return nil, fmt.Errorf("list known posting timestamps: %w", err)
	}
	defer rows.Close()

	out := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var ts time.Time
		if err := rows.Scan(&id, &ts); err != nil {
			return nil, fmt.Errorf("scan known posting timestamp: %w", err)
		}
		out[id] = ts
	}
	return out, rows.Err()
}

// TouchPostingsLastSeen refreshes last_seen_at and last_crawl_run_id for known postings
// skipped during incremental crawling, and advances linked canonical_jobs.last_seen_at.
func (s *Store) TouchPostingsLastSeen(ctx context.Context, source string, runID int64, sourceJobIDs []string) (int64, error) {
	if len(sourceJobIDs) == 0 {
		return 0, nil
	}
	var touched int64
	err := s.WithTx(ctx, func(tx pgx.Tx) error {
		var runIDArg *int64
		if runID > 0 {
			runIDArg = &runID
		}
		const qPostings = `
UPDATE job_postings
SET last_seen_at = GREATEST(last_seen_at, now()),
    last_crawl_run_id = COALESCE($2, last_crawl_run_id)
WHERE source = $1
  AND source_job_id = ANY($3::text[])
`
		cmd, err := tx.Exec(ctx, qPostings, source, runIDArg, sourceJobIDs)
		if err != nil {
			return fmt.Errorf("touch job_postings last_seen_at: %w", err)
		}
		touched = cmd.RowsAffected()

		const qCanon = `
WITH target AS (
    SELECT DISTINCT jp.canonical_job_id AS id
    FROM job_postings jp
    WHERE jp.source = $1
      AND jp.source_job_id = ANY($2::text[])
      AND jp.canonical_job_id IS NOT NULL
),
locked AS (
    SELECT c.id
    FROM canonical_jobs c
    JOIN target t ON t.id = c.id
    ORDER BY c.id
    FOR NO KEY UPDATE
)
UPDATE canonical_jobs c
SET last_seen_at = GREATEST(c.last_seen_at, now()),
    updated_at   = now()
FROM locked l
WHERE c.id = l.id
`
		if _, err := tx.Exec(ctx, qCanon, source, sourceJobIDs); err != nil {
			return fmt.Errorf("touch canonical_jobs last_seen_at: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return touched, nil
}

func (s *Store) GetPipelineStatus(ctx context.Context, dailyBudget int64) (PipelineStatus, error) {
	const q = `
SELECT
    COUNT(*) AS total_postings,
    COUNT(*) FILTER (WHERE extraction_status = 'pending') AS pending,
    COUNT(*) FILTER (WHERE extraction_status = 'processing') AS processing,
    COUNT(*) FILTER (WHERE extraction_status = 'done') AS done,
    COUNT(*) FILTER (WHERE extraction_status = 'failed') AS failed,
    COUNT(*) FILTER (WHERE extraction_status = 'dead') AS dead,
    COUNT(*) FILTER (WHERE extraction_status = 'done' AND dedup_status = 'pending') AS dedup_pending,
    COUNT(*) FILTER (WHERE dedup_status IN ('canonical_created', 'linked')) AS dedup_completed,
    COUNT(*) FILTER (WHERE dedup_status = 'linked') AS dedup_linked,
    COUNT(*) FILTER (WHERE dedup_status = 'failed') AS dedup_failed,
    (SELECT COUNT(*) FROM canonical_jobs) AS canonical_jobs_count
FROM job_postings
`
	var st PipelineStatus
	st.DailyTokenBudget = dailyBudget
	err := s.pool.QueryRow(ctx, q).Scan(
		&st.TotalPostings,
		&st.Pending, &st.Processing, &st.Done, &st.Failed, &st.Dead,
		&st.DedupPending, &st.DedupCompleted, &st.DedupLinked, &st.DedupFailed,
		&st.CanonicalJobsCount,
	)
	if err != nil {
		return PipelineStatus{}, fmt.Errorf("pipeline status counts: %w", err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	const usageQ = `
SELECT day, purpose, model, prompt_tokens, completion_tokens, requests
FROM llm_usage
WHERE day = $1
ORDER BY purpose, model
`
	rows, err := s.pool.Query(ctx, usageQ, today)
	if err != nil {
		return PipelineStatus{}, fmt.Errorf("llm usage today: %w", err)
	}
	defer rows.Close()
	var used int64
	for rows.Next() {
		var u LLMUsage
		if err := rows.Scan(&u.Day, &u.Purpose, &u.Model, &u.PromptTokens, &u.CompletionTokens, &u.Requests); err != nil {
			return PipelineStatus{}, fmt.Errorf("scan llm usage: %w", err)
		}
		used += u.PromptTokens + u.CompletionTokens
		st.LLMUsage = append(st.LLMUsage, u)
	}
	st.DailyTokensUsed = used
	return st, rows.Err()
}

func (s *Store) ResetForReprocess(ctx context.Context, since *time.Time) (int64, error) {
	if since == nil {
		const q = `
UPDATE job_postings
SET extraction_status = 'pending',
    extraction_attempts = 0,
    extraction_error = NULL,
    claimed_at = NULL,
    dedup_status = 'pending'
WHERE extraction_status IN ('failed', 'dead')
`
		cmd, err := s.pool.Exec(ctx, q)
		if err != nil {
			return 0, fmt.Errorf("reset reprocess: %w", err)
		}
		return cmd.RowsAffected(), nil
	}
	const q = `
UPDATE job_postings
SET extraction_status = 'pending',
    extraction_attempts = 0,
    extraction_error = NULL,
    claimed_at = NULL,
    dedup_status = 'pending'
WHERE extraction_status IN ('failed', 'dead')
  AND last_seen_at >= $1
`
	cmd, err := s.pool.Exec(ctx, q, *since)
	if err != nil {
		return 0, fmt.Errorf("reset reprocess: %w", err)
	}
	return cmd.RowsAffected(), nil
}

func scanPostings(rows pgx.Rows, err error) ([]JobPosting, error) {
	if err != nil {
		return nil, fmt.Errorf("query postings: %w", err)
	}
	defer rows.Close()
	var out []JobPosting
	for rows.Next() {
		var p JobPosting
		var extractionError sql.NullString
		var lastSeen sql.NullTime
		if err := rows.Scan(
			&p.ID, &p.Source, &p.SourceJobID, &p.CanonicalJobID, &p.LastCrawlRunID,
			&p.URL, &p.URLNorm, &p.ContentHash, &p.RawPayload, &p.RawTitle,
			&p.CompanyRaw, &p.CompanyNorm, &p.City, &p.ExtractionVersion,
			&p.ExtractionStatus, &p.ExtractionAttempts, &extractionError, &p.ClaimedAt,
			&p.ExtractedAt, &p.DedupStatus, &p.PostedAt, &p.FirstSeenAt, &lastSeen,
		); err != nil {
			return nil, fmt.Errorf("scan posting: %w", err)
		}
		if extractionError.Valid {
			p.ExtractionError = &extractionError.String
		}
		if lastSeen.Valid {
			p.LastSeenAt = lastSeen.Time
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
