-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '3s';

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_canonical_effective_posted_at
    ON canonical_jobs (COALESCE(posted_at, first_seen_at) DESC);

-- +goose Down
SET lock_timeout = '3s';

DROP INDEX CONCURRENTLY IF EXISTS idx_canonical_effective_posted_at;
