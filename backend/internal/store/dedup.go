package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// GetDedupDecision returns a cached Tier 3 adjudication decision, or (nil, nil) on cache miss.
func (s *Store) GetDedupDecision(ctx context.Context, postingID, canonicalID int64) (*DedupDecision, error) {
	var d DedupDecision
	err := s.pool.QueryRow(ctx, `
SELECT id, job_posting_id, candidate_canonical_job_id, title_similarity,
       vector_similarity, verdict, confidence, model, reason, created_at
FROM dedup_decisions
WHERE job_posting_id = $1 AND candidate_canonical_job_id = $2
`, postingID, canonicalID).Scan(
		&d.ID, &d.JobPostingID, &d.CandidateCanonicalID, &d.TitleSimilarity,
		&d.VectorSimilarity, &d.Verdict, &d.Confidence, &d.Model, &d.Reason, &d.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get dedup decision: %w", err)
	}
	return &d, nil
}

// SaveDedupDecision inserts a Tier 3 adjudication decision (upsert on unique pair).
// When d.CreatedAt is zero, PostgreSQL's now() is used.
func (s *Store) SaveDedupDecision(ctx context.Context, d DedupDecision) error {
	var createdAt *time.Time
	if !d.CreatedAt.IsZero() {
		t := d.CreatedAt
		createdAt = &t
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO dedup_decisions (
    job_posting_id, candidate_canonical_job_id, title_similarity,
    vector_similarity, verdict, confidence, model, reason, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, COALESCE($9, now()))
ON CONFLICT (job_posting_id, candidate_canonical_job_id) DO UPDATE SET
    title_similarity = EXCLUDED.title_similarity,
    vector_similarity = EXCLUDED.vector_similarity,
    verdict = EXCLUDED.verdict,
    confidence = EXCLUDED.confidence,
    model = EXCLUDED.model,
    reason = EXCLUDED.reason,
    created_at = now()
`,
		d.JobPostingID, d.CandidateCanonicalID, d.TitleSimilarity,
		d.VectorSimilarity, d.Verdict, d.Confidence, d.Model, d.Reason, createdAt,
	)
	if err != nil {
		return fmt.Errorf("save dedup decision: %w", err)
	}
	return nil
}

// PruneOldDedupDecisions deletes cached Tier 3 dedup decisions older than olderThanDays.
func (s *Store) PruneOldDedupDecisions(ctx context.Context, olderThanDays int) (int64, error) {
	if olderThanDays <= 0 {
		return 0, nil
	}
	const q = `
DELETE FROM dedup_decisions
WHERE created_at < NOW() - make_interval(days => $1)
`
	cmd, err := s.pool.Exec(ctx, q, olderThanDays)
	if err != nil {
		return 0, fmt.Errorf("prune old dedup decisions: %w", err)
	}
	return cmd.RowsAffected(), nil
}
