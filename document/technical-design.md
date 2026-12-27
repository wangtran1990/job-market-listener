# Technical Design — Vietnam IT Job Market Listener

## 1. Nguyên tắc & Stack công nghệ
- **Kiến trúc tổng thể**: 1 binary Go duy nhất (`jml`) với 5 subcommands `serve | tui | crawl | reprocess | migrate`. Không sử dụng message broker riêng, không tách microservice.
- **Triển khai Docker (2 containers)**:
  - `db`: `pgvector/pgvector:pg18-trixie` (PostgreSQL 18 + `pgvector 0.8.7` + `pg_trgm`).
  - `app`: Multi-stage build (`node:26-trixie-slim` build React/Vite TS -> `golang:1.27-trixie` build Go binary -> runtime `debian:trixie-slim` cài sẵn `chromium` và `poppler-utils`).
  - Bảo mật & tài nguyên: Biến `BIND_ADDR` mặc định `127.0.0.1` khi chạy cục bộ trên host và đặt `0.0.0.0` trong container kết hợp port mapping `127.0.0.1:8080:8080` trên host; cấu hình `shm_size: 1gb` cho Chromium; chạy container `app` với non-root user, `cap_drop: [ALL]`, `no-new-privileges:true`; bảo vệ các endpoint quản trị bằng `ADMIN_TOKEN` (fail-closed `503` khi chưa cấu hình).
- **Backend & TUI (Go 1.27)**:
  - HTTP router: `net/http` (`ServeMux` chuẩn Go).
  - Database: `pgx/v5`, `pgvector-go`, `goose` (nhúng SQL migrations qua `embed`).
  - Crawling & Rate limit: `go-rod` + `go-rod/stealth` (khởi tạo lazy khi gặp Cloudflare/anti-bot), `golang.org/x/time/rate`, `log/slog`.
  - AI/LLM: Custom OpenAI-compatible HTTP client (~150 LOC) dùng `net/http` chuẩn, hỗ trợ OpenRouter hoặc các provider tương thích OpenAI.
  - Terminal UI (`jml tui`): Bubble Tea (`github.com/charmbracelet/bubbletea`, `github.com/charmbracelet/bubbles`, `github.com/charmbracelet/lipgloss`) hoạt động như thin REST client kết nối tới `JML_API_URL` (mặc định `http://127.0.0.1:8080`).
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
| Bubble Tea Stack | `bubbletea`, `bubbles`, `lipgloss` | `github.com/charmbracelet/*` (Terminal UI `jml tui`, pin trong `go.mod`) |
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
├── Dockerfile
├── docker-compose.yml
├── .env.example
├── AGENTS.md
├── README.md
├── document/
│   ├── business-requirements.md
│   ├── technical-design.md
│   ├── implementation-plan.md
│   └── tracking.md
├── backend/
│   ├── cmd/jml/                 # Entrypoint CLI (serve, tui, crawl, reprocess, migrate)
│   ├── migrations/              # SQL migrations (goose: 00001_init, 00002_perf_and_recovery, 00003_effective_posted_idx, 00004_remove_topcv_source)
│   ├── prompts/                 # System/user prompt templates cho Extract, Dedup, CV Match
│   └── internal/
│       ├── config/              # Đọc & validate env (BIND_ADDR, PORT, JML_API_URL, ADMIN_TOKEN, ...)
│       ├── store/               # Leaf package: PostgreSQL queries, tx, pgvector
│       ├── llm/                 # Leaf package: OpenAI-compatible client & token tracking
│       ├── crawler/
│       │   ├── crawler.go       # Duy nhất 1 custom interface Source & shared HTTP/Rod/SSRF-safe helpers
│       │   ├── vietnamworks/
│       │   ├── topdev/
│       │   └── itviec/
│       ├── runner/              # CrawlRunner tách khỏi cmd/jml (điều phối crawl, advisory lock, cô lập lỗi nguồn)
│       ├── pipeline/            # Worker pool (extract -> embed -> dedup + stale 'processing' recovery)
│       ├── dedup/               # Tier 1, Tier 2 blocking, Tier 3 LLM adjudication
│       ├── analytics/           # WoW / MoM / YoY aggregation, work_mode ratios & facets
│       ├── cv/                  # Parse PDF/DOCX hardened, filter, pre-score, LLM match
│       ├── api/                 # REST handlers, security/CSRF/ADMIN_TOKEN middleware, static SPA
│       ├── scheduler/           # Cron 2 lần/ngày + advisory lock
│       └── tui/                 # Bubble Tea thin REST client (4 màn hình: Dashboard, Jobs, CV Match, Ops)
└── frontend/
    └── src/
        ├── app/                 # Router, QueryClient provider, App shell bootstrap
        ├── api/                 # Typed fetch client, DTO types & TanStack Query hooks
        ├── components/
        │   ├── layout/          # AppShell, Sidebar/Header navigation
        │   └── ui/              # Shared primitives (cards, badges, drawers, charts, safe links)
        └── features/
            ├── dashboard/       # Màn hình Dashboard / Trends (WoW, MoM, YoY)
            ├── jobs/            # Màn hình Job Explorer & Detail Drawer
            ├── cv-match/        # Màn hình CV Matching tức thời
            └── ops/             # Màn hình Ops Control Center
```

- **Quy tắc phụ thuộc (Dependency Rules)**:
  - `store` và `llm` là các **leaf packages** (không import ngược các package nghiệp vụ khác).
  - Loại bỏ toàn bộ interface/adapter dư thừa: chỉ định nghĩa duy nhất **1 custom interface là `crawler.Source`** cho 3 adapter nguồn tuyển dụng (`vietnamworks`, `topdev`, `itviec`); các module còn lại (`runner`, `pipeline`, `dedup`, `analytics`, `cv`, `api`, `scheduler`, `tui`) dùng struct/function cụ thể.
  - `internal/tui` là **thin REST client**: chỉ gọi HTTP API của `jml serve` qua `JML_API_URL`, không kết nối trực tiếp DB hay import `store`/`pipeline`/`crawler`.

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

- **Ghi chú Embedding Dimension & Tương thích**: Schema chuẩn sử dụng `vector(1536)` + HNSW index (`vector_cosine_ops`). Client LLM luôn gửi `"dimensions": EMBEDDING_DIMS` khi provider/model hỗ trợ (ví dụ `text-embedding-3-*`, Gemini/Qwen Matryoshka), đồng thời áp dụng cắt gọn prefix + chuẩn hóa L2 (**MRL prefix truncation + L2-norm**) nếu model trả về `> 1536` chiều để luôn khớp `vector(1536)` + HNSW.
- **Migrations mở rộng an toàn (giữ nguyên đúng 6 bảng cốt lõi)**:
  - `00002_perf_and_recovery.sql` (`SET lock_timeout = '3s';`): bổ sung cột nullable `claimed_at TIMESTAMPTZ` trên `job_postings` (cùng partial index cho trạng thái `'processing'`) để worker pool phát hiện và tự thu hồi các bản ghi bị treo (`stale 'processing'`) khi tiến trình bị dừng đột ngột.
  - `00003_effective_posted_idx.sql` (`-- +goose NO TRANSACTION`, `SET lock_timeout = '3s';`): tạo `CREATE INDEX CONCURRENTLY idx_canonical_effective_posted ON canonical_jobs (COALESCE(posted_at, first_seen_at) DESC)` nhằm tối ưu hóa các truy vấn lọc theo cửa sổ thời gian (WoW/MoM/YoY trending & `posted_within` của CV matching) mà không chặn ghi.
  - `00004_remove_topcv_source.sql` (`SET lock_timeout = '3s';`): xóa bản ghi `'topcv'` khỏi `source_configs` sau khi gỡ bỏ adapter TopCV do bị Cloudflare anti-bot chặn triệt để.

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

4. **CV Matching Hybrid Filter + Iterative HNSW Scan (`MatchCandidates`)**:
   Bật `SET LOCAL hnsw.iterative_scan = relaxed_order;` trong transaction đọc và tách CTE `WITH top_jobs AS (...)` lọc + xếp hạng `ORDER BY c.embedding <=> $1 LIMIT 30` trực tiếp trên `canonical_jobs` để PostgreSQL planner kích hoạt HNSW index scan (tránh `LEFT JOIN` + `GROUP BY` ở cùng block làm mất HNSW scan), sau đó mới join `job_postings` ở outer query để tổng hợp `source_links` gốc.
   ```sql
   SET LOCAL hnsw.iterative_scan = relaxed_order;

   WITH top_jobs AS (
       SELECT c.id, c.title, c.company_raw, c.city, c.work_mode, c.level, c.role,
              c.skills, c.salary_min_vnd, c.salary_max_vnd, c.posted_at,
              1 - (c.embedding <=> $1) AS vector_sim,
              (c.embedding <=> $1) AS vector_dist
       FROM canonical_jobs c
       WHERE c.embedding IS NOT NULL
         AND COALESCE(c.posted_at, c.first_seen_at) >= now() - make_interval(days => $2)
         AND ($3::TEXT IS NULL OR c.city = $3)
         AND ($4::TEXT IS NULL OR c.work_mode = $4)
         AND ($5::TEXT IS NULL OR c.level = $5)
         AND ($6::TEXT IS NULL OR c.role = $6)
         AND ($7::TEXT IS NULL OR $7 = ANY(c.sources))
         AND ($8::BIGINT IS NULL OR COALESCE(c.salary_max_vnd, c.salary_min_vnd) >= $8)
       ORDER BY c.embedding <=> $1
       LIMIT 30
   )
   SELECT t.id, t.title, t.company_raw, t.city, t.work_mode, t.level, t.role,
          t.skills, t.salary_min_vnd, t.salary_max_vnd, t.posted_at,
          t.vector_sim,
          COALESCE(
              jsonb_agg(jsonb_build_object('source', jp.source, 'url', jp.url))
              FILTER (WHERE jp.id IS NOT NULL), '[]'::jsonb
          ) AS source_links
   FROM top_jobs t
   LEFT JOIN job_postings jp ON jp.canonical_job_id = t.id
   GROUP BY t.id, t.title, t.company_raw, t.city, t.work_mode, t.level, t.role,
            t.skills, t.salary_min_vnd, t.salary_max_vnd, t.posted_at,
            t.vector_sim, t.vector_dist
   ORDER BY t.vector_dist;
   ```

### 3.3. Migration Safety
- Thiết lập `SET lock_timeout = '3s';` đầu mỗi migration để tránh treo lock trên bảng lớn.
- Các index bổ sung sau giai đoạn khởi tạo phải dùng `CREATE INDEX CONCURRENTLY` (tách file migration với `-- +goose NO TRANSACTION`).
- Thay đổi schema theo nguyên tắc **expand/contract**: thêm cột nullable/index mới trước, backfill xong mới bỏ cột cũ ở migration sau.

---

## 4. Pipeline thu thập, chuẩn hóa & khử trùng lặp 3 tầng

### 4.1. Scheduler & Crawler Adapters
- **Scheduler**: Chạy 2 lần/ngày tại `07:00` và `19:00` (`Asia/Ho_Chi_Minh`) kèm jitter ngẫu nhiên `±20 phút`. Dùng PostgreSQL `pg_try_advisory_lock` để đảm bảo tại một thời điểm chỉ có 1 tiến trình crawl chạy (kể cả khi trigger tay qua Ops UI hoặc CLI).
- **3 Adapters (`vietnamworks`, `topdev`, `itviec`)**: *(Đã loại bỏ `topcv` do bị Cloudflare anti-bot chặn triệt để).*
  - Chiến lược **HTTP/API-first**: ưu tiên gọi JSON API hoặc parse HTML trực tiếp bằng `net/http`.
  - **Browser fallback lazy**: chỉ khởi tạo `go-rod` + `go-rod/stealth` khi gặp challenge Cloudflare/anti-bot.
  - **Rate limit & An toàn**: khoảng nghỉ 3–6 giây có jitter giữa các request; dừng phân trang sớm (early stop) khi toàn bộ tin trên trang đã tồn tại và không đổi `content_hash`; cô lập lỗi theo từng nguồn (1 nguồn lỗi không làm dừng các nguồn còn lại).

### 4.2. Worker Pool & Deduplication 3 tầng
- **Worker pool (`N = 4`)**: Lấy batch từ `job_postings` với `FOR UPDATE SKIP LOCKED` (`extraction_status = 'pending'`).
- **Bước 1 — Extract (`LLM_MODEL_EXTRACT`)**:
  - Bỏ qua nếu `content_hash` không đổi.
  - Kiểm tra ngân sách ngày trong `llm_usage` so với `LLM_DAILY_TOKEN_BUDGET`; nếu vượt ngưỡng thì tạm dừng xử lý LLM và ghi log cảnh báo.
  - Trích xuất JSON có cấu trúc: `role`, `level`, `skills`, `salary_min/max/currency/negotiable`, quy đổi `salary_min_vnd/max_vnd` theo `USD_TO_VND_RATE`, `city`, `district`, `work_mode`, `exp_years_min/max`, `language_req`, `domain`, `summary`.
- **Bước 2 — Embed (`EMBEDDING_MODEL`)**: Tạo vector biểu diễn từ `title + role + level + skills + summary`. Request embedding gửi kèm `"dimensions": EMBEDDING_DIMS` khi model hỗ trợ; nếu response trả về vector có số chiều `> 1536`, thực hiện cắt gọn prefix và chuẩn hóa L2 (**MRL prefix truncation + L2-norm**) về `1536` chiều để khớp `vector(1536)` + HNSW index.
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

## 6. API Contract, Web Dashboard & Terminal UI (`jml tui`)

### 6.1. REST Endpoints
*(Lưu ý: API không trả nguyên văn nội dung JD gốc để tuân thủ mục đích sử dụng cá nhân).*

| Method | Endpoint | Mô tả | Auth |
| :--- | :--- | :--- | :--- |
| `GET` | `/api/healthz` | Kiểm tra sức khỏe app & kết nối DB | Public |
| `GET` | `/api/trends/summary` | Tổng hợp KPI theo cửa sổ WoW / MoM / YoY, bao gồm tỷ lệ `remote_ratio` / `hybrid_ratio` / `onsite_ratio` tính thực tế từ `canonical_jobs.work_mode` | Public |
| `GET` | `/api/trends/skills` | Top skills tăng/giảm theo kỳ | Public |
| `GET` | `/api/trends/series` | Chuỗi thời gian số lượng job & mức lương trung bình | Public |
| `GET` | `/api/jobs` | Danh sách `canonical_jobs` có phân trang & bộ lọc (tham số lương chuẩn `min_salary`, có fallback `salary_min`) | Public |
| `GET` | `/api/jobs/{id}` | Chi tiết metrics `canonical_job` + danh sách `source_links` | Public |
| `GET` | `/api/facets` | Giá trị filter sẵn có (`cities`, `roles`, `levels`, `sources`) | Public |
| `POST` | `/api/cv/match` | Upload CV (`multipart/form-data`, trường `cv`) + bộ lọc (`min_salary` với fallback `salary_min`) -> trả Top 10 match | Public |
| `GET` | `/api/crawl/runs` | Lịch sử các lần chạy crawl theo nguồn (bổ sung `duration_seconds`) | `ADMIN_TOKEN` |
| `POST` | `/api/crawl/trigger` | Kích hoạt chạy crawl bất đồng bộ qua `runner`: trả `202 Accepted` ngay khi khởi chạy, hoặc `409 Conflict` nếu đang bị lock bởi lần chạy khác | `ADMIN_TOKEN` |
| `GET` | `/api/pipeline/status` | Số lượng `pending/processing/done/failed/dead`, `llm_usage` & telemetry thời gian thực (`progress`, `crawl`) | `ADMIN_TOKEN` |
| `POST` | `/api/pipeline/retry-dead` | Đưa các bản ghi `dead` về `pending` để chạy lại | `ADMIN_TOKEN` |
| `GET` / `PATCH` | `/api/sources` | Xem và bật/tắt từng nguồn crawl | `ADMIN_TOKEN` |

**Chi tiết Telemetry Ops (`GET /api/pipeline/status` & `GET /api/crawl/runs`)**:
- **`GET /api/crawl/runs`**: Mỗi bản ghi trả thêm `duration_seconds` (khoảng thời gian từ `started_at` tới `finished_at`, hoặc tới thời điểm hiện tại nếu `status = 'running'`).
- **`GET /api/pipeline/status`**: Ngoài bộ đếm hàng đợi (`pending`, `processing`, `done`, `failed`, `dead`) và thống kê `llm_usage`, payload trả thêm 2 khối telemetry không chứa raw JD:
  - `progress`:
    - Tiến độ tổng hợp: tổng số mục cần xử lý (`total`), số đã hoàn thành (`completed`), số còn lại (`remaining`), và phần trăm hoàn thành (`percent`).
    - Bước hiện tại (`step` / `stage`): `recovering` | `extracting` | `deduping` | `budget_paused` (hoặc `idle` khi nhàn rỗi).
    - Thời gian & thông lượng: thời gian đã chạy (`elapsed_seconds`), tốc độ xử lý (`items_per_minute`), ước lượng thời gian còn lại (`eta_seconds`).
    - Chi tiết worker: số lượng `active_workers` / `worker_capacity`, danh sách `current_items` đang được từng worker xử lý theo từng bước chi tiết (chỉ gồm metadata an toàn như ID, nguồn, tên bước, tiêu đề rút gọn, thời gian chạy — tuyệt đối không trả nguyên văn JD).
    - Trạng thái vận hành: `last_error` (lỗi gần nhất nếu có) và `next_scheduled_crawl` (mốc thời gian chạy lịch kế tiếp).
  - `crawl`:
    - Tiến trình điều phối `runner`: `stage`, `elapsed_seconds`, `total_sources`, `completed_sources` và danh sách `active_sources` đang crawl.

### 6.2. 4 Màn hình Web Dashboard
1. **Dashboard (`/`)**: KPI tổng quan với chỉ số tăng trưởng WoW / MoM / YoY, tỷ lệ `remote_ratio` / `hybrid_ratio` / `onsite_ratio` thực, biểu đồ chuỗi thời gian nhu cầu tuyển dụng và top skills (Recharts).
2. **Job Explorer (`/jobs`)**: Bảng tìm kiếm & lọc `canonical_jobs` đồng bộ trạng thái lên URL query params (`min_salary`, `city`, `work_mode`, `role`, `level`, `source`, `q`); click mở detail drawer xem đầy đủ metrics chuẩn hóa và link tới các sàn gốc (lọc scheme `http:`/`https:`).
3. **CV Match (`/cv-match`)**: Khu vực upload PDF/DOCX, bộ lọc (`posted_within` 7/14/30d, city, work_mode, level, role, `min_salary`, source), hiển thị Top 10 card kết quả với `match_score`, lý do khớp, `skill_gaps`, `cv_suggestions` và link job gốc.
4. **Ops (`/ops`)**: Theo dõi lịch sử `crawl_runs` (có cột **Thời lượng** hiển thị `duration_seconds`), trạng thái hàng đợi pipeline, mức tiêu thụ token `llm_usage` theo ngày, bật/tắt nguồn, nút trigger crawl bất đồng bộ (`202 Accepted` / `409 Conflict`) và retry các job `dead`. Khu vực tiến trình thời gian thực tích hợp:
   - **Live stepper 4 bước** (`recovering` → `extracting` → `deduping` → hoàn tất / `budget_paused`) kèm tiến trình `crawl` theo nguồn.
   - **Thanh tiến trình tổng** hiển thị `%`, số `hoàn thành / tổng xử lý` và số còn lại.
   - **Elapsed timer 1s** đếm trực tiếp mỗi giây trên UI, cùng tốc độ (`items_per_minute`) và **ETA** (`eta_seconds`).
   - **Danh sách Active Workers** (`active_workers / worker_capacity` và `current_items` từng bước chi tiết không lộ raw JD), hiển thị `last_error` và `next_scheduled_crawl`.
   - **Auto-refresh 3s** tự động cập nhật telemetry từ `/api/pipeline/status` và `/api/crawl/runs`.

### 6.3. Terminal UI (`jml tui`)
- **Kiến trúc**: Ứng dụng Bubble Tea (`internal/tui`) chạy như **thin REST client** kết nối tới `JML_API_URL` (mặc định `http://127.0.0.1:8080`, đọc `ADMIN_TOKEN` từ env/flag cho tab Ops). Không truy cập DB trực tiếp.
- **Đầy đủ 4 màn hình chức năng tương đương Web Dashboard**:
  1. **Dashboard / Trends**: Hiển thị KPI WoW / MoM / YoY, tỷ lệ Remote/Hybrid/Onsite, top skills và chuỗi xu hướng dạng bảng/bar trong terminal; hỗ trợ đổi cửa sổ (`wow`/`mom`/`yoy`) và làm mới dữ liệu.
  2. **Job Explorer + Detail**: Tìm kiếm, lọc (`q`, `city`, `work_mode`, `role`, `level`, `min_salary`, `source`), phân trang danh sách `canonical_jobs` và mở pane/modal chi tiết xem metrics + `source_links`.
  3. **CV Matching tức thời**: Nhập đường dẫn file PDF/DOCX cục bộ + cấu hình bộ lọc (`posted_within`, `city`, `work_mode`, `level`, `role`, `min_salary`, `source`), gửi `multipart/form-data` lên `POST /api/cv/match` và hiển thị Top 10 kết quả gồm `match_score`, `match_reasons`, `skill_gaps`, `cv_suggestions`, `source_links`.
  4. **Ops Control Center**: Xem `crawl_runs` (kèm thời lượng), trạng thái pipeline (`pending`/`processing`/`done`/`failed`/`dead`), telemetry tiến trình thực (`progress` & `crawl`: bước hiện tại, %, elapsed, `items_per_minute`, `eta_seconds`, `active_workers`/`worker_capacity`, `next_scheduled_crawl`, `last_error`), `llm_usage`, bật/tắt `sources`, kích hoạt `POST /api/crawl/trigger` (`202`/`409`) và `POST /api/pipeline/retry-dead`. Tab 4 hỗ trợ:
     - **Bảng trạng thái tiến trình đa dòng thích ứng chiều cao**: tự động điều chỉnh số dòng hiển thị theo chiều cao terminal, giữ an toàn box-model.
     - **Xoay 3 chế độ bảng bên phải bằng phím `[u]`**: chuyển tuần tự qua `Crawl Runs` → `Workers đang chạy` (`current_items`) → `LLM Usage`.
- **Trải nghiệm điều hướng & Thiết kế Layout Box-Model chuẩn**:
  - **Box-Model & Rendering an toàn**: Tách rõ `Border`/`Padding` khỏi inner content width bằng phép đo hiển thị `lipgloss.Width` và hàm cắt chuỗi ANSI-safe (`Truncate`); tránh gán `Background` xung đột giữa outer/inner style để không vỡ màu trên các terminal emulator; đảm bảo Tab 1–4 quản lý focus nhất quán, table padding chuẩn và keybindings không xung đột.
  - Phím tắt nhất quán (`1`–`4` hoặc `Tab`/`Shift+Tab` chuyển tab, `j`/`k`/mũi tên di chuyển, `Enter` xem chi tiết/xác nhận, `/` tìm kiếm, `r` refresh, `?` trợ giúp, `q`/`Ctrl+C` thoát).

---

## 7. Biến môi trường (`.env`), Bảo mật Hardening, Rủi ro vận hành & Phạm vi lược bỏ

### 7.1. Biến môi trường chính
- **Database**: `DATABASE_URL`
- **LLM & Embedding**: `LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL_EXTRACT`, `LLM_MODEL_MATCH`, `EMBEDDING_MODEL`, `EMBEDDING_DIMS` (mặc định `1536`; gửi `"dimensions": EMBEDDING_DIMS` trong request khi model hỗ trợ và tự động áp dụng MRL prefix truncation + L2-norm xuống `1536` chiều nếu model trả về > `1536` để khớp `vector(1536)` + HNSW), `LLM_DAILY_TOKEN_BUDGET`
- **Nghiệp vụ & Lịch**: `USD_TO_VND_RATE`, `CRAWL_SCHEDULE` (mặc định `0 7,19 * * *`), `CRAWL_JITTER_MINUTES` (mặc định `20`)
- **Bảo mật, Server & TUI**:
  - `BIND_ADDR`: mặc định `127.0.0.1` khi chạy cục bộ; đặt `0.0.0.0` trong container Docker kết hợp bind `127.0.0.1:8080:8080` trên host.
  - `PORT`: mặc định `8080`.
  - `ADMIN_TOKEN`: bắt buộc để truy cập các endpoint quản trị `/api/crawl/*`, `/api/pipeline/*`, `/api/sources` (fail-closed trả `503 Service Unavailable` nếu chưa cấu hình).
  - `JML_API_URL`: địa chỉ REST API mà `jml tui` kết nối tới (mặc định `http://127.0.0.1:8080`).

### 7.2. Security Hardening
- **HTTP Security Headers**: Middleware gắn mặc định `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Permissions-Policy` và `Content-Security-Policy` chặt chẽ cho SPA/API.
- **CSRF Protection**: Chặn cross-site state-changing requests (`POST`/`PATCH`/`PUT`/`DELETE`) bằng kiểm tra `Sec-Fetch-Site` và `Origin` khớp same-origin (trừ các non-browser client không gửi header trình duyệt như CLI/TUI dùng `Authorization: Bearer`).
- **SSRF & DNS-Rebinding Protection**: Crawler HTTP client dùng custom `DialContext` phân giải DNS và chặn kết nối tới các dải IP loopback (`127.0.0.0/8`, `::1`), private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), link-local/metadata (`169.254.0.0/16`, `fe80::/10`) trước khi mở socket TCP; kết hợp allowlist host theo từng sàn, giới hạn redirect `≤ 3` hop cùng host và giới hạn response body (`io.LimitReader`).
- **CV Parser Hardening**: Giới hạn upload `≤ 5MB` (`http.MaxBytesReader`), xác thực magic bytes (`%PDF` / `PK`), giới hạn giải nén DOCX (`≤ 10MB` XML, `≤ 200,000` ký tự) chống zip-bomb/XML-bomb, chạy `pdftotext` với timeout 20s, xóa file tạm trong `defer`, và không bao giờ ghi CV vào DB.
- **Frontend URL Allowlist**: Mọi liên kết ngoài (`source_links`) trước khi render `href` đều phải qua kiểm tra scheme allowlist chỉ chấp nhận `http:` hoặc `https:` (loại bỏ `javascript:`, `data:`, `vbscript:`).
- **Docker Hardening**: Container `app` chạy dưới non-root user, cấu hình `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`, chỉ ánh xạ cổng host `127.0.0.1:8080:8080`, `shm_size: 1gb`, tuyệt đối không copy `.env` vào image.

### 7.3. Rủi ro vận hành & Biện pháp giảm thiểu
| Rủi ro | Biện pháp giảm thiểu |
| :--- | :--- |
| Cloudflare / Anti-bot chặn HTTP client | Dùng `go-rod` + `go-rod/stealth` fallback lazy khi gặp challenge |
| Khóa IP do crawl dày | Rate limit 3–6s có jitter, dừng phân trang sớm khi gặp toàn tin đã biết |
| Sàn thay đổi cấu trúc HTML/API | Cô lập lỗi theo từng `source`, log `error_summary` vào `crawl_runs`, lưu `raw_payload` |
| Vượt chi phí LLM | Bỏ qua khi `content_hash` không đổi, tách model Extract/Match, giới hạn `LLM_DAILY_TOKEN_BUDGET` |
| Sai lệch tiền tệ / kỳ lương (tháng/năm/USD) | Chuẩn hóa về VND/tháng theo `USD_TO_VND_RATE` và kiểm tra bằng `CHECK` constraint |
| Chromium ngốn RAM trên server cá nhân | Khởi tạo lazy, đóng page ngay sau khi lấy HTML, giới hạn `shm_size: 1gb` và concurrency |
| Bản ghi bị treo ở trạng thái `'processing'` khi app crash | Cột `claimed_at` (`00002_perf_and_recovery.sql`) cho phép worker tự thu hồi stale jobs quá hạn về `'pending'` |
| Mất dữ liệu raw data lake | Lưu `raw_payload JSONB` lâu dài trong volume PostgreSQL và backup `pg_dump` định kỳ |

### 7.4. Các hạng mục cố tình lược bỏ (YAGNI)
- Không dùng message broker / queue riêng (Redis, RabbitMQ, Kafka).
- Không tích hợp OCR cho CV dạng ảnh/scan (chỉ hỗ trợ text-based PDF/DOCX).
- Không lưu lịch sử nhiều phiên bản CV trong DB.
- Không làm hệ thống đăng nhập đa người dùng / RBAC (chỉ dùng `ADMIN_TOKEN` cho Ops).
- Không dùng OpenAPI codegen.
- Không dùng Materialized View (query trực tiếp trên `canonical_jobs` có index phù hợp cho quy mô dữ liệu cá nhân).
- Không tự động gộp bắc cầu (transitive merge) giữa các `canonical_jobs` đã tồn tại.

---

## 8. Phụ lục: Kiến trúc triển khai Free-Tier Low-Storage (Option 2)

### 8.1. Tách vai trò triển khai (Web-Only + Scheduled Worker)
Nhằm vận hành trong giới hạn RAM/storage của gói miễn phí mà vẫn giữ 1 codebase và 1 binary `jml`:
- **Web Service (Render / Koyeb)**: Build từ Docker multi-stage target `runtime-web` (base `debian:trixie-slim`, **không** cài Chromium và `poppler-utils`), chạy `jml serve` với `WEB_ONLY=true` và `ENABLE_CV_MATCH=false`. Không khởi động in-process scheduler, không cần `LLM_API_KEY`.
- **Scheduled Crawler & Pipeline (GitHub Actions)**: Workflow chạy định kỳ theo lịch `0 18 * * *` (UTC, tương đương `01:00` giờ Việt Nam hàng ngày) và hỗ trợ chạy thủ công qua `workflow_dispatch`. Runner thực thi `jml migrate` → `jml crawl` (bao gồm extract, dedup và post-crawl maintenance).
- **Managed PostgreSQL (Neon / Supabase)**: Sử dụng kết nối direct hoặc session-mode pooler (hỗ trợ `pgvector`, `pg_trgm`, advisory locks và `SET LOCAL` trong transaction).

### 8.2. Biến môi trường mới & Chế độ nạp cấu hình
- **Feature Flags & Deployment Mode**:
  - `ENABLE_CV_MATCH` (mặc định `true`): bật/tắt tính năng CV upload & matching. Khi `false`, `POST /api/cv/match` trả `404`/`503` (disabled) và không yêu cầu `pdftotext`/LLM cho web service.
  - `WEB_ONLY` (mặc định `false`): khi `true`, `jml serve` không khởi động background scheduler và vô hiệu hóa trigger crawl qua HTTP (`POST /api/crawl/trigger`).
- **Compaction & Retention**:
  - `COMPACT_AFTER_DEDUP` (mặc định `true`): dọn payload thô sau khi dedup hoàn tất.
  - `EMBEDDING_RETENTION_DAYS` (mặc định `30`): số ngày giữ `canonical_jobs.embedding` trước khi dọn khi `ENABLE_CV_MATCH=false`.
  - `DEDUP_DECISION_RETENTION_DAYS` (mặc định `30`): số ngày giữ bản ghi `dedup_decisions`.
  - `CRAWL_RUN_RETENTION_DAYS` (mặc định `90`): số ngày giữ lịch sử `crawl_runs`.
- **Mode-aware Config Loading**:
  - `config.Load()`: kiểm tra biến bắt buộc theo ngữ cảnh vận hành — chỉ yêu cầu `LLM_API_KEY` khi cần chạy LLM (tức khi `!WEB_ONLY` hoặc `ENABLE_CV_MATCH=true`).
  - `config.LoadDBOnly()`: chỉ nạp và validate cấu hình DB (`DATABASE_URL`) cho các lệnh chỉ chạm DB như `jml migrate` hoặc tác vụ bảo trì độc lập.

### 8.3. Feature Discovery trên `GET /api/healthz`
`GET /api/healthz` bổ sung đối tượng `features` để Frontend và TUI tự điều chỉnh UI theo cấu hình runtime:
```json
{
  "status": "ok",
  "features": {
    "cv_match": true,
    "web_only": false
  }
}
```
- Khi `features.cv_match == false`: ẩn route/navigation CV Match trên Web Dashboard.
- Khi `features.web_only == true`: ẩn nút kích hoạt crawl trên trang Ops (vẫn cho xem trạng thái/lịch sử khi có `ADMIN_TOKEN`).

### 8.4. Post-Crawl Maintenance Queries (Compaction & Retention)
Sau mỗi chu kỳ crawl + dedup (trong `runner` / CLI), thực thi chuỗi truy vấn bảo trì an toàn (không thêm bảng mới, giữ nguyên 6 bảng cốt lõi):
1. **Compact finalized postings** (khi `COMPACT_AFTER_DEDUP=true`): đặt `raw_payload = NULL` và `extracted_metrics = NULL` cho các `job_postings` đã `extraction_status = 'done'` và đã được gán `canonical_job_id IS NOT NULL` (vẫn giữ `content_hash`, `source_job_id`, `source_url`, `first_seen_at`, `last_seen_at` để chặn crawl/extract trùng lặp).
2. **Prune stale embeddings** (khi `!ENABLE_CV_MATCH` và `EMBEDDING_RETENTION_DAYS > 0`): đặt `embedding = NULL` trên `canonical_jobs` có `COALESCE(posted_at, first_seen_at) < NOW() - make_interval(days => $1)` để thu hồi dung lượng vector sau khi qua cửa sổ dedup xuyên sàn.
3. **Prune operational logs**: xóa `dedup_decisions` cũ hơn `DEDUP_DECISION_RETENTION_DAYS` và `crawl_runs` cũ hơn `CRAWL_RUN_RETENTION_DAYS`.

### 8.5. Hardening Pipeline Resilience, Observability & Crawler Reliability (Phase 13)
Bổ sung các cơ chế chống chịu lỗi, quan sát vận hành và sửa lỗi thu thập thực tế cho cả chế độ self-host và Free-Tier CI (không thêm bảng hay migration mới):
- **Tách `MarkExtracted` trước bước `Embed`**: Sau khi trích xuất metrics thành công từ LLM, pipeline ghi nhận kết quả qua `MarkExtracted` trước khi gọi `Embed`. Nếu bước `Embed` gặp lỗi hoặc timeout, bản ghi đã lưu `extracted_metrics` và sẽ được nối tiếp ở vòng `drainPendingDedup` sau mà không gọi trùng LLM extraction.
- **Circuit Breaker & Fast-Fail trên lỗi provider không thể retry**:
  - `llm.Client` phân loại lỗi provider không thể retry (HTTP `401`/`402`/`403`/`404` như sai API key, hết credit, sai tên model) và hỗ trợ rate limit phía client (`LLM_RPM_LIMIT`) cùng timeout tùy chỉnh (`LLM_TIMEOUT_SECONDS`).
  - Trong `pipeline`, khi gặp lỗi không thể retry hoặc vượt ngưỡng lỗi liên tiếp `PIPELINE_MAX_CONSECUTIVE_ERRORS`, circuit breaker ngắt sớm lượt chạy hiện tại; các bản ghi đang claim được trả về `pending` qua `store.ReleaseClaimedPosting` (ghi `extraction_error` để chẩn đoán nhưng **không** tăng `extraction_attempts` nên không đốt bản ghi thành `dead`).
- **Biến môi trường tùy chọn mới (`backend/internal/config/config.go`)**:
  - `PIPELINE_WORKERS` (mặc định `4`, hợp lệ `1–32`): số worker trích xuất/dedup chạy song song.
  - `LLM_TIMEOUT_SECONDS` (mặc định `60`, hợp lệ `5–600`): timeout HTTP cho mỗi request LLM/Embedding.
  - `LLM_RPM_LIMIT` (mặc định `0`, không giới hạn): giới hạn requests/phút phía client cho LLM/Embedding.
  - `PIPELINE_MAX_CONSECUTIVE_ERRORS` (mặc định `5`, `0` để tắt): số lỗi liên tiếp kích hoạt circuit breaker của một lượt chạy.
  - `EMBEDDING_BASE_URL`, `EMBEDDING_API_KEY` (tùy chọn): cho phép tách endpoint/API key riêng cho Embedding; bỏ trống sẽ tự động kế thừa `LLM_BASE_URL` / `LLM_API_KEY`.
- **Always-Run Post-Crawl Maintenance & Stale Recovery**:
  - Trong `jml crawl`, tác vụ compaction/retention (`runPostCrawlMaintenance`) luôn chạy trong context mới có timeout riêng (`2m`) ngay cả khi lượt crawl/pipeline bị timeout hoặc ngắt circuit (chỉ bỏ qua nếu process nhận `SIGINT`/`SIGTERM`).
  - `RunDrain` chủ động chạy `RecoverStaleProcessing` để thu hồi các tin bị kẹt ở trạng thái `processing` từ lần chạy trước bị ngắt đột ngột.
- **Crawler Diagnostics, 0-Job `partial` & Sửa lỗi Adapter**:
  - `crawler.Fetcher` bổ sung `WithLogger` ghi log cảnh báo khi gặp HTTP `>= 400`, anti-bot challenge, lỗi khởi tạo/chạy browser fallback hoặc HTML trả về bất thường (`< 512` bytes hoặc còn dấu hiệu challenge).
  - `runner.CrawlRunner` phân loại lượt crawl thu được `0` job dù không có exception thành trạng thái `partial` kèm `error_summary` chẩn đoán (`fetched 0 jobs (possible markup change or anti-bot block)`).
  - `vietnamworks`: khử trùng lặp xuyên trang theo `source_job_id` và dừng sớm khi gặp trang lặp/toàn bộ đã biết.
  - `topdev`: chuyển sang danh sách IT tổng quát (`/viec-lam/tim-kiem?page=N`, bỏ filter cố định `keyword=go`), bổ sung parser dự phòng (`__NEXT_DATA__` JSON và trích xuất link `/viec-lam/<slug>-<id>` không phụ thuộc CSS class) kèm khử trùng lặp xuyên trang.

### 8.6. Nâng cấp Crawler JSON Search API & `NormalizeCompany` (Phase 14)
Chuyển `vietnamworks` và `topdev` sang tiêu thụ trực tiếp JSON Search API công khai để đảm bảo 100% việc làm ngành IT/Telecom, đầy đủ trường `posted_at`/mô tả/kỹ năng/mức lương và miễn nhiễm với đổi HTML markup/Cloudflare trên GitHub Actions runner:
- **`crawler.Fetcher` JSON helpers (`backend/internal/crawler/crawler.go`)**:
  - Bổ sung `FetchJSON`, `PostJSON`, `HTTPStatusError` và `StripHTML`; tái sử dụng hoàn toàn `DialContext` chống SSRF DNS-rebinding, `CheckRedirect` (≤ 3 hop cùng host), rate limiter và giới hạn đọc 10 MiB (`io.LimitReader`) mà **không** kích hoạt browser fallback cho endpoint JSON.
- **`vietnamworks` (`POST https://ms.vietnamworks.com/job-search/v1.0/search`)**:
  - Lọc chặt theo nhóm ngành IT/Telecom (`jobFunction` `parentId: 5`), phân trang 0-based với `hitsPerPage: 50`, ánh xạ `approvedOn` sang `posted_at`, bỏ qua tin ẩn danh (`isAnonymous`), và chuẩn hóa URL tin gốc qua `ResolveURL` trên `webBaseURL` (`https://www.vietnamworks.com`).
- **`topdev` (`GET https://api.topdev.vn/td/v2/jobs/search/v2`)**:
  - Hỗ trợ fallback ở trang 1 sang `/td/v2/jobs` khi gặp HTTP `403`/`404`, phân trang 1-based với `page_size=50`, giải mã JSON đa hình từ backend PHP (mảng rỗng `[]` vs object/string), parse `DD-MM-YYYY` + chuỗi tương đối `since` sang `posted_at`, và chuẩn hóa URL qua `ResolveURL` trên `webBaseURL` (`https://topdev.vn`).
- **`NormalizeCompany` phrase-level stripping**:
  - Chuẩn hóa hậu tố/tiền tố pháp nhân theo cụm từ nguyên vẹn thay vì xóa từ đơn lẻ, bảo toàn các cụm từ mang nghĩa ngành nghề như `"cong nghiep"`, `"phan mem"`.
- **`itviec`**:
  - Giữ nguyên adapter hiện có cho các lượt chạy cục bộ/self-hosted (trên datacenter IP của GitHub Actions có thể gặp anti-bot và được phân loại `partial`).
- **Free-Tier CI (`.github/workflows/crawl.yml`)**:
  - Điều chỉnh mặc định `max_pages` từ `10` xuống `5` (50 IT jobs/trang → tối đa 250 IT jobs/nguồn ≈ 500 IT jobs/lượt) để tối ưu thời gian chạy và hạn mức token LLM hàng ngày; vẫn cho phép override qua `workflow_dispatch`.

### 8.7. Tối ưu Chất lượng Dữ liệu & Mở rộng Nguồn ATS Chính thức (Phase 15)
Nâng cao tính nhất quán của dữ liệu trích xuất (M15.1) và mở rộng thêm 3 nguồn ATS JSON API công khai, thân thiện với GitHub Actions runner mà không thêm bảng DB mới (M15.3):
- **M15.1 — Chất lượng dữ liệu, CLI & Lịch chạy off-peak**:
  - **Làm tròn `exp_years` float**: hỗ trợ parse giá trị thập phân từ LLM (ví dụ `1.5` → `2`) an toàn trước khi lưu vào `SMALLINT`.
  - **Chuẩn hóa `NormalizeCity` & `NormalizeLevel` (`internal/pipeline/normalize.go`)**: hợp nhất biến thể tên tỉnh/thành phố (ví dụ `Ha Noi`/`Hà Nội` → `Hanoi`, `TP.HCM`/`HCM` → `Ho Chi Minh`) và chuẩn hóa taxonomy `level` (`Intern`, `Fresher`, `Junior`, `Mid-level`, `Senior`, `Lead`, `Manager`, `Director`) đồng bộ với prompt `extract_jd.txt`.
  - **Cờ `jml reprocess --dead-only`**: cho phép reset có chọn lọc các bản ghi `dead`/`failed` về `pending` (dùng trực tiếp từ CLI hoặc qua input `retry_dead` trên GitHub Actions).
  - **Lịch chạy off-peak `23 18 * * *` UTC (`01:23` giờ Việt Nam)**: dịch khỏi phút `:00` để tránh hàng đợi chậm của GitHub Actions.
- **M15.3 — 3 Nguồn ATS Chính thức (`greenhouse`, `smartrecruiters`, `ashby`)**:
  - **Bộ lọc VN + IT dùng chung (`internal/crawler/atsfilter.go`)**: lọc tin tuyển dụng tại Việt Nam và thuộc nhóm kỹ thuật/IT, chuẩn hóa city/work_mode nhất quán trước khi phát `RawJob`.
  - **3 Adapters tuân thủ duy nhất interface `crawler.Source`**:
    - `greenhouse`, `smartrecruiters`, `ashby` gọi trực tiếp JSON public board APIs (qua `Fetcher.FetchJSON` chống SSRF), hỗ trợ cấu hình danh sách board tùy chọn qua `GREENHOUSE_BOARDS`, `SMARTRECRUITERS_BOARDS`, `ASHBY_BOARDS` (mặc định dùng danh sách các công ty công nghệ tại Việt Nam đã chọn lọc).
  - **Tối ưu skipping khi tin ATS không đổi (`ListKnownPostingTimestamps`, `TouchPostingsLastSeen`)**: đối chiếu mốc `updated_at` trên board với DB để bỏ qua việc tải lại chi tiết tin chưa thay đổi và chỉ cập nhật hàng loạt `last_seen_at`.
  - **Migration `00005_add_ats_sources.sql`**: seed 3 dòng `greenhouse`, `smartrecruiters`, `ashby` vào bảng `source_configs` (`SET lock_timeout = '3s'`, `ON CONFLICT DO NOTHING`; giữ nguyên đúng 6 bảng cốt lõi).
  - **CI mặc định & UI/TUI**: `.github/workflows/crawl.yml` đặt nguồn mặc định `vietnamworks,greenhouse,smartrecruiters,ashby` (giữ `topdev`, `itviec` cho chế độ chạy cục bộ/self-hosted), hỗ trợ `vars.{GREENHOUSE,SMARTRECRUITERS,ASHBY}_BOARDS` và input `retry_dead`; Web Dashboard và Bubble Tea TUI bổ sung nhãn/badge màu và bộ lọc cho 3 nguồn ATS mới.
