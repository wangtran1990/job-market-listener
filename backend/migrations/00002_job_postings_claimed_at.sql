-- +goose Up
SET lock_timeout = '3s';

ALTER TABLE job_postings
    ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ;

-- +goose Down
SET lock_timeout = '3s';

ALTER TABLE job_postings
    DROP COLUMN IF EXISTS claimed_at;
