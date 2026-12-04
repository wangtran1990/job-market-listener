package store

import (
	"context"
	"fmt"
	"time"
)

// RecordLLMUsage upserts daily token usage for a (day, purpose, model) bucket.
func (s *Store) RecordLLMUsage(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error {
	day := time.Now().UTC().Truncate(24 * time.Hour)
	_, err := s.pool.Exec(ctx, `
INSERT INTO llm_usage (day, purpose, model, prompt_tokens, completion_tokens, requests)
VALUES ($1, $2, $3, $4, $5, 1)
ON CONFLICT (day, purpose, model) DO UPDATE SET
    prompt_tokens = llm_usage.prompt_tokens + EXCLUDED.prompt_tokens,
    completion_tokens = llm_usage.completion_tokens + EXCLUDED.completion_tokens,
    requests = llm_usage.requests + 1
`, day, purpose, model, promptTokens, completionTokens)
	if err != nil {
		return fmt.Errorf("record llm usage: %w", err)
	}
	return nil
}

// TokensUsedToday returns total tokens used today (UTC).
func (s *Store) TokensUsedToday(ctx context.Context) (int64, error) {
	day := time.Now().UTC().Truncate(24 * time.Hour)
	var total int64
	err := s.pool.QueryRow(ctx, `
SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0)
FROM llm_usage
WHERE day = $1
`, day).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("tokens used today: %w", err)
	}
	return total, nil
}
