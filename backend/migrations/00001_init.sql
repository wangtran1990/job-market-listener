-- +goose Up
SET lock_timeout = '3s';

CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- 1. Crawl run history per source
CREATE TABLE crawl_runs (
    id            BIGSERIAL PRIMARY KEY,
    source        TEXT NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('running', 'success', 'partial', 'failed')),
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ,
    fetched_count INT NOT NULL DEFAULT 0,
    new_count     INT NOT NULL DEFAULT 0,
    updated_count INT NOT NULL DEFAULT 0,
    skipped_count INT NOT NULL DEFAULT 0,
    failed_count  INT NOT NULL DEFAULT 0,
    error_summary TEXT
);

CREATE INDEX idx_crawl_runs_source_started ON crawl_runs (source, started_at DESC);

-- 2. Source enable/disable configuration for Ops UI
CREATE TABLE source_configs (
    source     TEXT PRIMARY KEY,
    enabled    BOOLEAN NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO source_configs (source, enabled) VALUES
    ('vietnamworks', true),
    ('topdev', true),
    ('topcv', true),
    ('itviec', true)
ON CONFLICT (source) DO NOTHING;

-- 3. Canonical deduplicated jobs (source of truth for trending & CV matching)
CREATE TABLE canonical_jobs (
    id                 BIGSERIAL PRIMARY KEY,
    title              TEXT NOT NULL,
    company_raw        TEXT NOT NULL,
    company_norm       TEXT NOT NULL,
    role               TEXT,
    level              TEXT,
    skills             TEXT[] NOT NULL DEFAULT '{}',
    salary_min         NUMERIC(14,2),
    salary_max         NUMERIC(14,2),
    salary_currency    TEXT CHECK (salary_currency IN ('VND', 'USD') OR salary_currency IS NULL),
    salary_negotiable  BOOLEAN NOT NULL DEFAULT false,
    salary_min_vnd     BIGINT,
    salary_max_vnd     BIGINT,
    city               TEXT,
    district           TEXT,
    work_mode          TEXT CHECK (work_mode IN ('remote', 'hybrid', 'onsite', 'unknown')),
    exp_years_min      SMALLINT,
    exp_years_max      SMALLINT,
    language_req       TEXT[] NOT NULL DEFAULT '{}',
    domain             TEXT,
    summary            TEXT,
    sources            TEXT[] NOT NULL DEFAULT '{}',
    posted_at          TIMESTAMPTZ,
    first_seen_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    embedding          vector(1536),
    embedding_model    TEXT,
    extraction_version INT NOT NULL DEFAULT 1,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_canonical_salary_range CHECK (
        salary_min IS NULL OR salary_max IS NULL OR salary_min <= salary_max
    ),
    CONSTRAINT chk_canonical_salary_vnd_range CHECK (
        salary_min_vnd IS NULL OR salary_max_vnd IS NULL OR salary_min_vnd <= salary_max_vnd
    ),
    CONSTRAINT chk_canonical_exp_range CHECK (
        exp_years_min IS NULL OR exp_years_max IS NULL OR exp_years_min <= exp_years_max
    ),
    CONSTRAINT chk_canonical_seen CHECK (first_seen_at <= last_seen_at)
);

CREATE INDEX idx_canonical_posted_at ON canonical_jobs (posted_at DESC NULLS LAST);
CREATE INDEX idx_canonical_last_seen ON canonical_jobs (last_seen_at DESC);
CREATE INDEX idx_canonical_company_city ON canonical_jobs (company_norm, city);
CREATE INDEX idx_canonical_role_level ON canonical_jobs (role, level);
CREATE INDEX idx_canonical_work_mode ON canonical_jobs (work_mode);
CREATE INDEX idx_canonical_salary_vnd ON canonical_jobs (salary_min_vnd, salary_max_vnd);
CREATE INDEX idx_canonical_skills_gin ON canonical_jobs USING GIN (skills);
CREATE INDEX idx_canonical_sources_gin ON canonical_jobs USING GIN (sources);
CREATE INDEX idx_canonical_title_trgm ON canonical_jobs USING GIN (title gin_trgm_ops);
CREATE INDEX idx_canonical_embedding_hnsw ON canonical_jobs
    USING hnsw (embedding vector_cosine_ops) WITH (m = 16, ef_construction = 64);

-- 4. Raw data lake & Tier 1 deduplication
CREATE TABLE job_postings (
    id                  BIGSERIAL PRIMARY KEY,
    source              TEXT NOT NULL,
    source_job_id       TEXT NOT NULL,
    canonical_job_id    BIGINT REFERENCES canonical_jobs(id) ON DELETE SET NULL,
    last_crawl_run_id   BIGINT REFERENCES crawl_runs(id) ON DELETE SET NULL,
    url                 TEXT NOT NULL,
    url_norm            TEXT NOT NULL,
    content_hash        CHAR(64) NOT NULL,
    raw_payload         JSONB NOT NULL,
    raw_title           TEXT NOT NULL,
    company_raw         TEXT,
    company_norm        TEXT,
    city                TEXT,
    extracted_metrics   JSONB,
    extraction_version  INT NOT NULL DEFAULT 1,
    extraction_status   TEXT NOT NULL DEFAULT 'pending'
                        CHECK (extraction_status IN ('pending', 'processing', 'done', 'failed', 'dead')),
    extraction_attempts SMALLINT NOT NULL DEFAULT 0,
    extraction_error    TEXT,
    extracted_at        TIMESTAMPTZ,
    dedup_status        TEXT NOT NULL DEFAULT 'pending'
                        CHECK (dedup_status IN ('pending', 'linked', 'canonical_created', 'failed')),
    posted_at           TIMESTAMPTZ,
    first_seen_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_postings_seen CHECK (first_seen_at <= last_seen_at),
    CONSTRAINT uq_job_postings_source_id UNIQUE (source, source_job_id)
);

CREATE INDEX idx_job_postings_url_norm ON job_postings (url_norm);
CREATE INDEX idx_job_postings_canonical ON job_postings (canonical_job_id);
CREATE INDEX idx_job_postings_extract_pending ON job_postings (id)
    WHERE extraction_status = 'pending';
CREATE INDEX idx_job_postings_dedup_pending ON job_postings (id)
    WHERE extraction_status = 'done' AND dedup_status = 'pending';

-- 5. Audit log & cache for Tier 3 LLM adjudication
CREATE TABLE dedup_decisions (
    id                         BIGSERIAL PRIMARY KEY,
    job_posting_id             BIGINT NOT NULL REFERENCES job_postings(id) ON DELETE CASCADE,
    candidate_canonical_job_id BIGINT NOT NULL REFERENCES canonical_jobs(id) ON DELETE CASCADE,
    title_similarity           REAL NOT NULL,
    vector_similarity          REAL,
    verdict                    TEXT NOT NULL CHECK (verdict IN ('duplicate', 'distinct', 'uncertain')),
    confidence                 REAL NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    model                      TEXT NOT NULL,
    reason                     TEXT,
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_dedup_pair UNIQUE (job_posting_id, candidate_canonical_job_id)
);

-- 6. Daily LLM token usage budget tracking
CREATE TABLE llm_usage (
    day               DATE NOT NULL,
    purpose           TEXT NOT NULL,
    model             TEXT NOT NULL,
    prompt_tokens     BIGINT NOT NULL DEFAULT 0,
    completion_tokens BIGINT NOT NULL DEFAULT 0,
    requests          INT NOT NULL DEFAULT 0,
    PRIMARY KEY (day, purpose, model)
);

-- +goose Down
SET lock_timeout = '3s';

DROP TABLE IF EXISTS llm_usage;
DROP TABLE IF EXISTS dedup_decisions;
DROP TABLE IF EXISTS job_postings;
DROP TABLE IF EXISTS canonical_jobs;
DROP TABLE IF EXISTS source_configs;
DROP TABLE IF EXISTS crawl_runs;
