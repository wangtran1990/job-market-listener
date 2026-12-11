-- +goose Up
SET lock_timeout = '3s';
DELETE FROM source_configs WHERE source = 'topcv';

-- +goose Down
SET lock_timeout = '3s';
INSERT INTO source_configs (source, enabled)
VALUES ('topcv', false)
ON CONFLICT (source) DO NOTHING;
