# Technical Design — Vietnam IT Job Market Listener

## 1. Nguyên tắc & Stack công nghệ
- **Kiến trúc tổng thể**: 1 binary Go duy nhất (`jml`) với các subcommand `serve | crawl | reprocess | migrate`. Không sử dụng message broker riêng, không tách microservice.
- **Triển khai Docker (2 containers)**:
  - `db`: `pgvector/pgvector:pg18-trixie` (PostgreSQL 18 + `pgvector 0.8.7` + `pg_trgm`).
  - `app`: Multi-stage build (`node:26-trixie-slim` build React/Vite TS -> `golang:1.27-trixie` build Go binary -> runtime `debian:trixie-slim` cài sẵn `chromium` và `poppler-utils`).
  - Bảo mật & tài nguyên: Bind `127.0.0.1:8080:8080`, cấu hình `shm_size: 1gb` cho Chromium, bảo vệ các endpoint quản trị bằng `ADMIN_TOKEN` (tùy chọn tắt ở môi trường dev).
- **Backend (Go 1.27)**:
  - HTTP router: `net/http` (`ServeMux` chuẩn Go).
  - Database: `pgx/v5`, `pgvector-go`, `goose` (nhúng SQL migrations qua `embed`).
  - Crawling & Rate limit: `go-rod` + `go-rod/stealth` (khởi tạo lazy khi gặp Cloudflare/anti-bot), `golang.org/x/time/rate`, `log/slog`.
  - AI/LLM: Custom OpenAI-compatible HTTP client (~150 LOC) dùng `net/http` chuẩn, hỗ trợ OpenRouter hoặc các provider tương thích OpenAI.
- **Frontend**:
  - React 19 + Vite 8 + TypeScript 7 + TanStack Query 5 + React Router 8 (`react-router` unified package) + Recharts 3.
  - Build thành static assets và phục vụ trực tiếp từ Go binary (`embed.FS`).

### Bảng phiên bản chuẩn (Pinned Stable Targets)
| Thành phần | Phiên bản / Docker Tag | Ghi chú |
| :--- | :--- | :--- |
| Go | `1.27.4` (`golang:1.27-trixie`) | Builder image |
| PostgreSQL + pgvector | `18` + `0.8.7` (`pgvector/pgvector:pg18-trixie`) | Database + `pg_trgm` |
| Runtime Base Image | `debian:trixie-slim` | Kèm `chromium`, `poppler-utils` |
| Node.js (LTS) | `26.14.0` (`node:26-trixie-slim`) | Frontend builder |
| `pgx/v5` | `v5.13.x` | `github.com/jackc/pgx/v5` |
| `pgvector-go` | `v0.4.1` | `github.com/pgvector/pgvector-go` |
| `goose` | `v3.30.2` | `github.com/pressly/goose/v3` |
| `go-rod` / `stealth` | `v0.116.2` / `v0.4.9` | `github.com/go-rod/rod`, `stealth` |
| `react` | `19.2.8` | Kèm `react-is` nếu Recharts yêu cầu |
| `vite` / `@vitejs/plugin-react` | `8.4.1` / `6.2.1` | Bundler |
| `typescript` | `7.0.2` | Type-checking |
| `@tanstack/react-query` | `5.105.0` | Server state & caching |
| `react-router` | `8.5.2` | Unified package (không dùng `react-router-dom`) |
| `recharts` | `3.11.3` | Biểu đồ Dashboard |

---

## 2. Cấu trúc Repository & Package Go

```text
job-market-listener/
├── docker-compose.yml
├── .env.example
├── document/
│   ├── business-requirements.md
│   ├── technical-design.md
│   └── tracking.md
├── backend/
│   ├── cmd/jml/                 # Entrypoint CLI (serve, crawl, reprocess, migrate)
│   ├── migrations/              # SQL migrations (goose)
│   ├── prompts/                 # System/user prompt templates cho Extract, Dedup, CV Match
│   └── internal/
│       ├── config/              # Đọc & validate env
│       ├── store/               # Leaf package: PostgreSQL queries, tx, pgvector
│       ├── llm/                 # Leaf package: OpenAI-compatible client & token tracking
│       ├── crawler/
│       │   ├── crawler.go       # Interface Source & shared HTTP/Rod helpers
│       │   ├── vietnamworks/
│       │   ├── topdev/
│       │   ├── topcv/
│       │   └── itviec/
│       ├── pipeline/            # Worker pool (extract -> embed -> dedup)
│       ├── dedup/               # Tier 1, Tier 2 blocking, Tier 3 LLM adjudication
│       ├── analytics/           # WoW / MoM / YoY aggregation & facets
│       ├── cv/                  # Parse PDF/DOCX, filter, pre-score, LLM match
│       ├── api/                 # REST handlers, middleware ADMIN_TOKEN, static SPA
│       └── scheduler/           # Cron 2 lần/ngày + advisory lock
└── frontend/
    └── src/
        ├── api/                 # Typed fetch client & TanStack Query hooks
        ├── components/          # Shared UI components, charts, drawers
        └── pages/               # Dashboard, JobExplorer, CVMatch, Ops
```

- **Quy tắc phụ thuộc (Dependency Rules)**:
  - `store` và `llm` là các **leaf packages** (không import ngược các package nghiệp vụ khác).
  - Chỉ định nghĩa duy nhất 1 interface là `crawler.Source` cho 4 adapter nguồn tuyển dụng; các module còn lại dùng struct/function cụ thể.

---

## 3. Cơ sở dữ liệu (PostgreSQL 18 + `pgvector 0.8.7` + `pg_trgm`)

Hệ thống sử dụng đúng **6 bảng cốt lõi** sau:

### 3.1. Schema DDL

```sql
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- 1. Theo dõi lịch sử chạy cào theo từng nguồn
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

-- 2. Cấu hình bật/tắt nguồn qua Ops UI
CREATE TABLE source_configs (
    source     TEXT PRIMARY KEY,
    enabled    BOOLEAN NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 3. Bảng job chuẩn hóa (nguồn chân lý cho Trending & CV Matching, không đếm trùng)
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
    )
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

-- 4. Raw data lake & khử trùng lặp Tầng 1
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
    CONSTRAINT uq_job_postings_source_id UNIQUE (source, source_job_id)
);

CREATE INDEX idx_job_postings_url_norm ON job_postings (url_norm);
CREATE INDEX idx_job_postings_canonical ON job_postings (canonical_job_id);
CREATE INDEX idx_job_postings_extract_pending ON job_postings (id)
    WHERE extraction_status = 'pending';
CREATE INDEX idx_job_postings_dedup_pending ON job_postings (id)
    WHERE extraction_status = 'done' AND dedup_status = 'pending';

-- 5. Audit log & cache kết quả Tier 3 LLM adjudication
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

-- 6. Theo dõi ngân sách LLM theo ngày
CREATE TABLE llm_usage (
    day               DATE NOT NULL,
    purpose           TEXT NOT NULL,
    model             TEXT NOT NULL,
    prompt_tokens     BIGINT NOT NULL DEFAULT 0,
    completion_tokens BIGINT NOT NULL DEFAULT 0,
    requests          INT NOT NULL DEFAULT 0,
    PRIMARY KEY (day, purpose, model)
);
```

- **Ghi chú Embedding Dimension**: Mặc định dùng `vector(1536)` (tương thích `text-embedding-3-small` và đa số model phổ biến). Nếu cấu hình `EMBEDDING_MODEL` có số chiều > 2000 (ví dụ `3072`), dùng kiểu `halfvec(3072)` với `halfvec_cosine_ops` cho HNSW index (pgvector giới hạn `vector` HNSW tối đa 2000 chiều).

### 3.2. 4 Key Query Patterns

1. **Tier 1 Upsert (`job_postings`)**:
   Khi `content_hash` không đổi, chỉ cập nhật `last_seen_at`, `last_crawl_run_id`, `posted_at`; giữ nguyên `extracted_metrics` và không đẩy lại vào hàng đợi LLM. Khi `content_hash` thay đổi, reset `extraction_status = 'pending'`, `extraction_attempts = 0` để trích xuất lại.
   ```sql
   INSERT INTO job_postings (
       source, source_job_id, last_crawl_run_id, url, url_norm,
       content_hash, raw_payload, raw_title, company_raw, company_norm, city, posted_at
   ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
   ON CONFLICT (source, source_job_id) DO UPDATE SET
       last_crawl_run_id  = EXCLUDED.last_crawl_run_id,
       url                = EXCLUDED.url,
       url_norm           = EXCLUDED.url_norm,
       last_seen_at       = now(),
       posted_at          = COALESCE(EXCLUDED.posted_at, job_postings.posted_at),
       raw_payload        = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                 THEN EXCLUDED.raw_payload ELSE job_postings.raw_payload END,
       content_hash       = EXCLUDED.content_hash,
       extraction_status  = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                 THEN 'pending' ELSE job_postings.extraction_status END,
       extraction_attempts = CASE WHEN job_postings.content_hash IS DISTINCT FROM EXCLUDED.content_hash
                                  THEN 0 ELSE job_postings.extraction_attempts END;
   ```

2. **Tier 2 Candidate Blocking (`canonical_jobs`)**:
   Lọc ứng viên cùng `company_norm`, cùng `city` (hoặc một bên null), `posted_at` lệch trong khoảng `±21 days`, và đạt ngưỡng `pg_trgm` `similarity(title, $title) >= 0.45` hoặc `1 - (embedding <=> $vec) >= 0.82`.
   ```sql
   SELECT id, title, skills,
          similarity(title, $1) AS title_sim,
          1 - (embedding <=> $2) AS vec_sim
   FROM canonical_jobs
   WHERE company_norm = $3
     AND ($4::TEXT IS NULL OR city IS NULL OR city = $4)
     AND (posted_at IS NULL OR $5::TIMESTAMPTZ IS NULL
          OR posted_at BETWEEN $5::TIMESTAMPTZ - INTERVAL '21 days'
                           AND $5::TIMESTAMPTZ + INTERVAL '21 days')
     AND (
         similarity(title, $1) >= 0.45
         OR (embedding IS NOT NULL AND 1 - (embedding <=> $2) >= 0.82)
     )
   ORDER BY GREATEST(similarity(title, $1), COALESCE(1 - (embedding <=> $2), 0)) DESC
   LIMIT 5;
   ```

3. **WoW / MoM / YoY Trending (`canonical_jobs`)**:
   Chuẩn hóa cửa sổ thời gian theo múi giờ `Asia/Ho_Chi_Minh` (`date_trunc('week' | 'month' | 'year', COALESCE(posted_at, first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh')`) và tính biến động kỳ hiện tại so với kỳ trước (`LAG()`).
   ```sql
   WITH bucketed AS (
       SELECT date_trunc($1, COALESCE(posted_at, first_seen_at) AT TIME ZONE 'Asia/Ho_Chi_Minh') AS period,
              COUNT(*) AS job_count,
              ROUND(AVG((salary_min_vnd + salary_max_vnd) / 2.0)) AS avg_salary_vnd
       FROM canonical_jobs
       WHERE COALESCE(posted_at, first_seen_at) >= $2
       GROUP BY 1
   )
   SELECT period, job_count, avg_salary_vnd,
          LAG(job_count) OVER (ORDER BY period) AS prev_job_count
   FROM bucketed
   ORDER BY period DESC;
   ```

4. **CV Matching Hybrid Filter + Iterative HNSW Scan**:
   Bật `SET LOCAL hnsw.iterative_scan = relaxed_order;` trong transaction đọc để đảm bảo vẫn đủ Top 30 ứng viên sau khi áp dụng bộ lọc cứng (`posted_within`, `city`, `work_mode`, `level`, `role`, `source`, `salary_min_vnd`), đồng thời join `job_postings` trả về `source_links` gốc.
   ```sql
   SET LOCAL hnsw.iterative_scan = relaxed_order;

   SELECT c.id, c.title, c.company_raw, c.city, c.work_mode, c.level, c.role,
          c.skills, c.salary_min_vnd, c.salary_max_vnd, c.posted_at,
          1 - (c.embedding <=> $1) AS vector_sim,
          COALESCE(
              jsonb_agg(jsonb_build_object('source', jp.source, 'url', jp.url))
              FILTER (WHERE jp.id IS NOT NULL), '[]'::jsonb
          ) AS source_links
   FROM canonical_jobs c
   LEFT JOIN job_postings jp ON jp.canonical_job_id = c.id
   WHERE c.embedding IS NOT NULL
     AND COALESCE(c.posted_at, c.first_seen_at) >= now() - make_interval(days => $2)
     AND ($3::TEXT IS NULL OR c.city = $3)
     AND ($4::TEXT IS NULL OR c.work_mode = $4)
     AND ($5::TEXT IS NULL OR c.level = $5)
     AND ($6::TEXT IS NULL OR c.role = $6)
     AND ($7::TEXT IS NULL OR $7 = ANY(c.sources))
     AND ($8::BIGINT IS NULL OR COALESCE(c.salary_max_vnd, c.salary_min_vnd) >= $8)
   GROUP BY c.id
   ORDER BY c.embedding <=> $1
   LIMIT 30;
   ```

### 3.3. Migration Safety
- Thiết lập `SET lock_timeout = '3s';` đầu mỗi migration để tránh treo lock trên bảng lớn.
- Các index bổ sung sau giai đoạn khởi tạo phải dùng `CREATE INDEX CONCURRENTLY` (tách file migration với `-- +goose NO TRANSACTION`).
- Thay đổi schema theo nguyên tắc **expand/contract**: thêm cột nullable/index mới trước, backfill xong mới bỏ cột cũ ở migration sau.

---

## 4. Pipeline thu thập, chuẩn hóa & khử trùng lặp 3 tầng

### 4.1. Scheduler & Crawler Adapters
- **Scheduler**: Chạy 2 lần/ngày tại `07:00` và `19:00` (`Asia/Ho_Chi_Minh`) kèm jitter ngẫu nhiên `±20 phút`. Dùng PostgreSQL `pg_try_advisory_lock` để đảm bảo tại một thời điểm chỉ có 1 tiến trình crawl chạy (kể cả khi trigger tay qua Ops UI hoặc CLI).
- **4 Adapters (`vietnamworks`, `topdev`, `topcv`, `itviec`)**:
  - Chiến lược **HTTP/API-first**: ưu tiên gọi JSON API hoặc parse HTML trực tiếp bằng `net/http`.
  - **Browser fallback lazy**: chỉ khởi tạo `go-rod` + `go-rod/stealth` khi gặp challenge Cloudflare/anti-bot.
  - **Rate limit & An toàn**: khoảng nghỉ 3–6 giây có jitter giữa các request; dừng phân trang sớm (early stop) khi toàn bộ tin trên trang đã tồn tại và không đổi `content_hash`; cô lập lỗi theo từng nguồn (1 nguồn lỗi không làm dừng 3 nguồn còn lại).

### 4.2. Worker Pool & Deduplication 3 tầng
- **Worker pool (`N = 4`)**: Lấy batch từ `job_postings` với `FOR UPDATE SKIP LOCKED` (`extraction_status = 'pending'`).
- **Bước 1 — Extract (`LLM_MODEL_EXTRACT`)**:
  - Bỏ qua nếu `content_hash` không đổi.
  - Kiểm tra ngân sách ngày trong `llm_usage` so với `LLM_DAILY_TOKEN_BUDGET`; nếu vượt ngưỡng thì tạm dừng xử lý LLM và ghi log cảnh báo.
  - Trích xuất JSON có cấu trúc: `role`, `level`, `skills`, `salary_min/max/currency/negotiable`, quy đổi `salary_min_vnd/max_vnd` theo `USD_TO_VND_RATE`, `city`, `district`, `work_mode`, `exp_years_min/max`, `language_req`, `domain`, `summary`.
- **Bước 2 — Embed (`EMBEDDING_MODEL`)**: Tạo vector biểu diễn từ `title + role + level + skills + summary`.
- **Bước 3 — Dedup 3 tầng**:
  - **Tầng 1 (Deterministic)**: Khớp `(source, source_job_id)` khi upsert (hoặc `url_norm` nếu đã tồn tại từ nguồn) → cập nhật `last_seen_at`.
  - **Tầng 2 (Candidate Blocking)**: Tìm tối đa 5 ứng viên từ `canonical_jobs` cùng `company_norm`, `city`, `posted_at ±21 ngày`, `pg_trgm >= 0.45` hoặc `cosine >= 0.82`.
    - **Auto-merge**: Nếu `cosine >= 0.95` và `title_sim >= 0.80` → gộp thẳng vào `canonical_job_id` đó (bổ sung `sources`, hợp nhất `skills`, cập nhật `last_seen_at`).
  - **Tầng 3 (AI/LLM Adjudication)**: Với các cặp nghi ngờ còn lại, kiểm tra cache `dedup_decisions`; nếu chưa có thì gọi `LLM_MODEL_EXTRACT` đánh giá cặp JD và lưu kết quả. Nếu `verdict = 'duplicate'` và `confidence >= 0.70` → gộp vào `canonical_job_id`; ngược lại → tạo bản ghi `canonical_jobs` mới.
- **Retry & Dead-letter**: Thất bại tạm thời tăng `extraction_attempts`; tối đa 3 lần trước khi chuyển sang trạng thái `dead` (có thể retry lại từ Ops UI).

---

## 5. Luồng CV Matching (Tức thời — Mức nâng cao)

1. **Upload & Validation**:
   - Giới hạn kích thước 5 MB qua `http.MaxBytesReader`.
   - Kiểm tra magic bytes (`%PDF` cho PDF, `PK` cho DOCX).
   - Lưu tạm vào `/tmp` nếu cần cho `pdftotext`, xóa ngay trong `defer`; **tuyệt đối không lưu nội dung CV vào DB**.
2. **Trích xuất text**:
   - **PDF**: Chạy `pdftotext -layout` (timeout 20s). Từ chối ngay nếu text trích xuất < 200 ký tự (CV dạng ảnh/scan).
   - **DOCX**: Đọc bằng stdlib `archive/zip` + `encoding/xml` (`word/document.xml`).
3. **Phân tích & Embedding song song**:
   - Gọi đồng thời `LLM_MODEL_EXTRACT` (trích xuất `skills`, `level`, `role`, `exp_years`, `languages`, `summary`) và `EMBEDDING_MODEL` (tạo vector CV).
4. **Truy xuất & Pre-score**:
   - Chạy query SQL hybrid filter (`posted_within` 7/14/30 ngày, `city`, `work_mode`, `level`, `role`, `source`, `min_salary`) kết hợp `pgvector` lấy **Top 30**.
   - Tính điểm sơ bộ (kết hợp tỷ lệ trùng `skills` tất định + `vector_sim`) để chọn **Top 15**.
5. **Chấm điểm nâng cao (`LLM_MODEL_MATCH`)**:
   - Gọi `LLM_MODEL_MATCH` song song với semaphore `4` cho Top 15:
     - Tính **skill gap** tất định trước (tập `job.skills \ cv.skills`) rồi để LLM bổ sung ngữ cảnh/kỹ năng tương đương.
     - Trả về `match_score`, `match_reasons`, `skill_gaps`, và `cv_suggestions` (gợi ý chỉnh sửa/bổ sung CV cụ thể cho từng job).
   - Xếp hạng theo `match_score` giảm dần và trả về **Top 10** kèm `source_links` gốc.

---

## 6. API Contract & Web Dashboard

### 6.1. REST Endpoints
*(Lưu ý: API không trả nguyên văn nội dung JD gốc để tuân thủ mục đích sử dụng cá nhân).*

| Method | Endpoint | Mô tả | Auth |
| :--- | :--- | :--- | :--- |
| `GET` | `/api/healthz` | Kiểm tra sức khỏe app & kết nối DB | Public |
| `GET` | `/api/trends/summary` | Tổng hợp KPI theo cửa sổ WoW / MoM / YoY | Public |
| `GET` | `/api/trends/skills` | Top skills tăng/giảm theo kỳ | Public |
| `GET` | `/api/trends/series` | Chuỗi thời gian số lượng job & mức lương trung bình | Public |
| `GET` | `/api/jobs` | Danh sách `canonical_jobs` có phân trang & bộ lọc | Public |
| `GET` | `/api/jobs/{id}` | Chi tiết metrics `canonical_job` + danh sách `source_links` | Public |
| `GET` | `/api/facets` | Giá trị filter sẵn có (`cities`, `roles`, `levels`, `sources`) | Public |
| `POST` | `/api/cv/match` | Upload CV (multipart) + bộ lọc -> trả Top 10 match | Public |
| `GET` | `/api/crawl/runs` | Lịch sử các lần chạy crawl theo nguồn | `ADMIN_TOKEN` |
| `POST` | `/api/crawl/trigger` | Kích hoạt chạy crawl thủ công | `ADMIN_TOKEN` |
| `GET` | `/api/pipeline/status` | Số lượng `pending/processing/done/failed/dead` & `llm_usage` | `ADMIN_TOKEN` |
| `POST` | `/api/pipeline/retry-dead` | Đưa các bản ghi `dead` về `pending` để chạy lại | `ADMIN_TOKEN` |
| `GET` / `PATCH` | `/api/sources` | Xem và bật/tắt từng nguồn crawl | `ADMIN_TOKEN` |

### 6.2. 4 Màn hình Web Dashboard
1. **Dashboard (`/`)**: KPI tổng quan với chỉ số tăng trưởng WoW / MoM / YoY, biểu đồ chuỗi thời gian nhu cầu tuyển dụng, top skills và phân bố mức lương/hình thức làm việc (Recharts).
2. **Job Explorer (`/jobs`)**: Bảng tìm kiếm & lọc `canonical_jobs` đồng bộ trạng thái lên URL query params; click mở detail drawer xem đầy đủ metrics chuẩn hóa và link tới các sàn gốc.
3. **CV Match (`/cv-match`)**: Khu vực upload PDF/DOCX, bộ lọc (`posted_within` 7/14/30d, city, work_mode, level, role, min_salary, source), hiển thị Top 10 card kết quả với `match_score`, lý do khớp, `skill_gaps`, `cv_suggestions` và link job gốc.
4. **Ops (`/ops`)**: Theo dõi lịch sử `crawl_runs`, trạng thái hàng đợi pipeline, mức tiêu thụ token `llm_usage` theo ngày, bật/tắt nguồn, nút trigger crawl và retry các job `dead`.

---

## 7. Biến môi trường (`.env`), Rủi ro vận hành & Phạm vi lược bỏ

### 7.1. Biến môi trường chính
- **Database**: `DATABASE_URL`
- **LLM & Embedding**: `LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL_EXTRACT`, `LLM_MODEL_MATCH`, `EMBEDDING_MODEL`, `EMBEDDING_DIMS` (mặc định `1536`), `LLM_DAILY_TOKEN_BUDGET`
- **Nghiệp vụ & Lịch**: `USD_TO_VND_RATE`, `CRAWL_SCHEDULE` (mặc định `0 7,19 * * *`), `CRAWL_JITTER_MINUTES` (mặc định `20`)
- **Bảo mật & Server**: `PORT` (mặc định `8080`), `ADMIN_TOKEN` (rỗng = tắt auth ở dev)

### 7.2. Rủi ro vận hành & Biện pháp giảm thiểu
| Rủi ro | Biện pháp giảm thiểu |
| :--- | :--- |
| Cloudflare / Anti-bot chặn HTTP client | Dùng `go-rod` + `go-rod/stealth` fallback lazy khi gặp challenge |
| Khóa IP do crawl dày | Rate limit 3–6s có jitter, dừng phân trang sớm khi gặp toàn tin đã biết |
| Sàn thay đổi cấu trúc HTML/API | Cô lập lỗi theo từng `source`, log `error_summary` vào `crawl_runs`, lưu `raw_payload` |
| Vượt chi phí LLM | Bỏ qua khi `content_hash` không đổi, tách model Extract/Match, giới hạn `LLM_DAILY_TOKEN_BUDGET` |
| Sai lệch tiền tệ / kỳ lương (tháng/năm/USD) | Chuẩn hóa về VND/tháng theo `USD_TO_VND_RATE` và kiểm tra bằng `CHECK` constraint |
| Chromium ngốn RAM trên server cá nhân | Khởi tạo lazy, đóng page ngay sau khi lấy HTML, giới hạn `shm_size: 1gb` và concurrency |
| Mất dữ liệu raw data lake | Lưu `raw_payload JSONB` lâu dài trong volume PostgreSQL và backup `pg_dump` định kỳ |

### 7.3. Các hạng mục cố tình lược bỏ (YAGNI)
- Không dùng message broker / queue riêng (Redis, RabbitMQ, Kafka).
- Không tích hợp OCR cho CV dạng ảnh/scan (chỉ hỗ trợ text-based PDF/DOCX).
- Không lưu lịch sử nhiều phiên bản CV trong DB.
- Không làm hệ thống đăng nhập đa người dùng / RBAC (chỉ dùng `ADMIN_TOKEN` cho Ops).
- Không dùng OpenAPI codegen.
- Không dùng Materialized View (query trực tiếp trên `canonical_jobs` có index phù hợp cho quy mô dữ liệu cá nhân).
- Không tự động gộp bắc cầu (transitive merge) giữa các `canonical_jobs` đã tồn tại.
