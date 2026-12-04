package store

import (
	"context"
	"fmt"
)

// GetDedupDecision returns a cached Tier 3 adjudication decision if present.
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
		return nil, fmt.Errorf("get dedup decision: %w", err)
	}
	return &d, nil
}

// SaveDedupDecision inserts a Tier 3 adjudication decision (upsert on unique pair).
func (s *Store) SaveDedupDecision(ctx context.Context, d DedupDecision) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO dedup_decisions (
    job_posting_id, candidate_canonical_job_id, title_similarity,
    vector_similarity, verdict, confidence, model, reason, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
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
		d.VectorSimilarity, d.Verdict, d.Confidence, d.Model, d.Reason, d.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("save dedup decision: %w", err)
	}
	return nil
}
