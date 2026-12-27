-- +goose Up
SET lock_timeout = '3s';
INSERT INTO source_configs (source, enabled)
VALUES
    ('greenhouse', true),
    ('smartrecruiters', true),
    ('ashby', true)
ON CONFLICT (source) DO NOTHING;

-- +goose Down
SET lock_timeout = '3s';
DELETE FROM source_configs
WHERE source IN ('greenhouse', 'smartrecruiters', 'ashby');
