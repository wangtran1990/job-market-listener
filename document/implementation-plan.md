# Implementation Plan — Vietnam IT Job Market Listener

## 0. Nguyên tắc chung cho Phase 4

### 0.1. Chiến lược Phiên bản Host vs Docker
- **Docker / CI target (chuẩn production)**: Pin chính xác phiên bản theo `document/technical-design.md`:
  - `golang:1.27-trixie` (Go `1.27.4`)
  - `node:26-trixie-slim` (Node.js `26.14.0`)
  - `pgvector/pgvector:pg18-trixie` (PostgreSQL `18` + `pgvector 0.8.7` + `pg_trgm`)
  - `debian:trixie-slim` (kèm `chromium`, `poppler-utils`)
- **Host phát triển (local)**: Nếu máy host chưa cài Go/pdftotext hoặc chạy phiên bản Node khác (`node v24`), mọi thao tác build, test Go và chạy tích hợp DB/Chromium sẽ thực thi qua Docker container (`docker compose run` / `docker build`) để đảm bảo tính nhất quán tuyệt đối.

### 0.2. Ràng buộc YAGNI & Kiến trúc
- `internal/store` và `internal/llm` là **leaf packages** (không import các package nghiệp vụ khác).
- Chỉ định nghĩa 1 interface duy nhất là `crawler.Source`; các module còn lại dùng struct/function cụ thể.
- Giữ đúng **6 bảng cốt lõi**: `crawl_runs`, `source_configs`, `canonical_jobs`, `job_postings`, `dedup_decisions`, `llm_usage`.
- Không thêm message broker, OCR, lịch sử nhiều phiên bản CV, multi-user auth/RBAC, OpenAPI codegen hay materialized view.
- Không trả nguyên văn JD qua API; không lưu file/nội dung CV vào DB.

### 0.3. Sơ đồ phụ thuộc & 3 Lane song song
Sau khi hoàn thành **M1 (Foundation)**, công việc được chia thành 3 lane song song trước khi hội tụ ở **M5**:

```text
          ┌──▶ Lane A (@go-specialist): M2 (store, llm, prompts) ──▶ M4 (pipeline, dedup, analytics, cv) ──┐
M1 ───────┼──▶ Lane B (@go-specialist): M3 (4 crawlers + fetcher + scheduler) ─────────────────────────────┼──▶ M5 (api + cmd/jml)
          └──▶ Lane C (@ts-specialist + @designer): M6 (Frontend React/Vite 4 màn hình) ───────────────────┘
```

---

## 1. Kế hoạch chi tiết Phase 4 (Milestones M1–M6)

### M1: Foundation, API Contract & Docker Skeleton
- **Phụ trách**: `@fixer` + `@go-specialist` + `@ts-specialist`
- **Phụ thuộc**: Không (bước đầu tiên của Phase 4)
- **Phạm vi file**:
  - `backend/go.mod`, `backend/internal/config/config.go`
  - `backend/internal/api/dto.go` (cố định REST DTOs khớp 100% với Frontend)
  - `backend/migrations/00001_init.sql` (đặt `SET lock_timeout = '3s';`, tạo 6 bảng + extensions `vector`, `pg_trgm` + toàn bộ indexes/constraints)
  - `backend/migrations/embed.go` (`//go:embed *.sql`)
  - `frontend/package.json`, `frontend/tsconfig.json`, `frontend/vite.config.ts`, `frontend/src/api/types.ts` (khớp 1:1 với `dto.go`)
  - `Dockerfile` (multi-stage: `node:26-trixie-slim` -> `golang:1.27-trixie` -> `debian:trixie-slim`), `docker-compose.yml`, `.env.example`, `.gitignore`, `.dockerignore`
- **Verification Gate M1**:
  - `docker compose config` hợp lệ.
  - `db` container khởi động healthy (`pgvector/pgvector:pg18-trixie`), chạy `goose` migration `00001_init.sql` thành công, kiểm tra đủ 6 bảng và extensions.
  - Frontend skeleton cài dependencies (`npm ci` / `npm install`) và `tsc --noEmit` pass.
  - Go module biên dịch sạch (`go build ./...` trong `golang:1.27-trixie`).

### M2: Leaf Packages (`store`, `llm`) & Prompts
- **Phụ trách**: `@go-specialist` (Lane A)
- **Phụ thuộc**: M1
- **Phạm vi file**:
  - `backend/internal/store/`: `db.go`, `crawl_runs.go`, `sources.go`, `postings.go` (Tier 1 upsert), `canonical.go` (Tier 2 blocking + CRUD), `dedup.go`, `usage.go`, `store_test.go`
  - `backend/internal/llm/`: `client.go` (OpenAI-compatible HTTP client ~150 LOC, retry/backoff, usage tracking), `types.go`, `client_test.go`
  - `backend/prompts/`: `embed.go`, `extract_jd.txt`, `dedup_adjudicate.txt`, `extract_cv.txt`, `match_cv_jd.txt`
- **Verification Gate M2**:
  - `internal/store` và `internal/llm` không import bất kỳ package nội bộ nào khác ngoài `config` (hoặc nhận config qua struct).
  - Unit tests `internal/llm` (mock `httptest.Server` cho chat completion & embedding) pass.
  - Integration tests `internal/store` chạy với PostgreSQL 18 + pgvector container (Tier 1 upsert giữ nguyên `extracted_metrics` khi `content_hash` không đổi, reset khi đổi; Tier 2 blocking trả đúng ứng viên) pass.

### M3: Crawler Adapters & Scheduler
- **Phụ trách**: `@go-specialist` (Lane B)
- **Phụ thuộc**: M1
- **Phạm vi file**:
  - `backend/internal/crawler/crawler.go` (interface `Source`, `Fetcher` HTTP-first + lazy `go-rod`/`stealth`, `golang.org/x/time/rate` 3–6s + jitter, `NormalizeURL`, `ContentHash`)
  - `backend/internal/crawler/vietnamworks/` + `fixtures/` + `*_test.go`
  - `backend/internal/crawler/topdev/` + `fixtures/` + `*_test.go`
  - `backend/internal/crawler/topcv/` + `fixtures/` + `*_test.go`
  - `backend/internal/crawler/itviec/` + `fixtures/` + `*_test.go`
  - `backend/internal/scheduler/scheduler.go` (`07:00` & `19:00` `Asia/Ho_Chi_Minh`, jitter `±20m`, `pg_try_advisory_lock`) + `scheduler_test.go`
- **Verification Gate M3**:
  - Fixture unit tests cho cả 4 nguồn (HTML/JSON mẫu offline) pass 100%, trích xuất đúng `source_job_id`, `raw_title`, `company_raw`, `url`, `posted_at`.
  - Test early-stop khi trang toàn tin đã biết và test cô lập lỗi giữa các nguồn pass.
  - Test `scheduler` tính thời điểm chạy tiếp theo kèm jitter và `advisory_lock` pass.

### M4: Core Pipeline, Dedup 3 tầng, Analytics & CV Matching
- **Phụ trách**: `@go-specialist` (Lane A)
- **Phụ thuộc**: M2
- **Phạm vi file**:
  - `backend/internal/dedup/dedup.go` (auto-merge `cosine >= 0.95 && title_sim >= 0.80`, LLM adjudication merge `duplicate && confidence >= 0.70`, cache `dedup_decisions`) + `dedup_test.go`
  - `backend/internal/pipeline/worker.go` (worker pool `N=4`, `FOR UPDATE SKIP LOCKED`, kiểm tra `LLM_DAILY_TOKEN_BUDGET`, retry tối đa 3 lần -> `dead`, quy đổi lương VND theo `USD_TO_VND_RATE`) + `pipeline_test.go`
  - `backend/internal/analytics/analytics.go` (WoW/MoM/YoY timezone `Asia/Ho_Chi_Minh`, top skills, series, facets) + `analytics_test.go`
  - `backend/internal/cv/parser.go` (magic bytes `%PDF`/`PK`, `pdftotext -layout` timeout 20s, từ chối < 200 chars, DOCX `archive/zip` + `encoding/xml`, xóa file tạm trong `defer`) + `backend/internal/cv/matcher.go` (hnsw `iterative_scan = relaxed_order` Top 30 -> pre-score Top 15 -> `LLM_MODEL_MATCH` semaphore 4 -> Top 10) + `cv_test.go`
- **Verification Gate M4**:
  - Unit & integration tests cho `dedup`, `pipeline`, `analytics`, `cv` pass.
  - Kiểm tra `cv` từ chối file > 5MB, sai magic bytes, PDF scan < 200 ký tự, và không có bất kỳ thao tác ghi CV vào DB.

### M5: HTTP API & CLI Binary (`cmd/jml`)
- **Phụ trách**: `@go-specialist`
- **Phụ thuộc**: M2, M3, M4, M6 (nhúng static build từ `frontend/dist`)
- **Phạm vi file**:
  - `backend/internal/api/server.go`, `middleware.go` (`ADMIN_TOKEN` constant-time compare, `http.MaxBytesReader` 5MB cho CV), `handlers_trends.go`, `handlers_jobs.go`, `handlers_cv.go`, `handlers_ops.go`, `spa.go`, `api_test.go`
  - `backend/cmd/jml/main.go` (subcommands: `serve | crawl | reprocess | migrate`)
  - `frontend/dist_embed.go` (hoặc `backend/internal/api/static/`)
- **Verification Gate M5**:
  - `jml migrate`, `jml serve`, `jml crawl --dry-run` (hoặc mock), `jml reprocess` chạy đúng.
  - `api_test.go`: Kiểm tra `401` khi thiếu/sai `ADMIN_TOKEN` trên `/api/crawl/*`, `/api/pipeline/*`, `/api/sources`; kiểm tra `/api/jobs` và `/api/jobs/{id}` không trả nguyên văn `raw_payload`/JD; kiểm tra `/api/healthz` trả `200`.

### M6: Frontend Web Dashboard (4 Màn hình)
- **Phụ trách**: `@ts-specialist` + `@designer` (Lane C)
- **Phụ thuộc**: M1 (`frontend/src/api/types.ts`)
- **Phạm vi file**:
  - `frontend/src/api/client.ts`, `frontend/src/api/queries.ts`
  - `frontend/src/components/` (Layout, Sidebar/Navbar, KPI cards, Charts, FilterBar, JobDrawer, Toast/ErrorBoundary)
  - `frontend/src/pages/Dashboard.tsx` (KPI WoW/MoM/YoY, Recharts time-series & top skills)
  - `frontend/src/pages/JobExplorer.tsx` (URL-synced filters, pagination, detail drawer + `source_links`)
  - `frontend/src/pages/CVMatch.tsx` (upload PDF/DOCX, bộ lọc `posted_within` 7/14/30d, Top 10 cards hiển thị `match_score`, lý do, `skill_gaps`, `cv_suggestions`, `source_links`)
  - `frontend/src/pages/Ops.tsx` (`ADMIN_TOKEN` input lưu `sessionStorage`, `crawl_runs`, `pipeline_status`, `llm_usage`, source toggles, trigger crawl, retry dead)
  - `frontend/src/App.tsx`, `frontend/src/main.tsx`
- **Verification Gate M6**:
  - `npm run build` và `npx tsc --noEmit` không lỗi, không warning type.
  - Kiểm tra responsive layout và hoạt động đầy đủ với mock API / dev proxy.

---

## 2. Kế hoạch Phase 5 (Kiểm thử tích hợp, Review & Nghiệm thu)

- **P5.1 — Integration Test trên Docker**:
  - `docker compose build` và `docker compose up -d` toàn bộ stack (`db` + `app`).
  - Verify `/api/healthz`, chạy `jml migrate`, test pipeline end-to-end với dữ liệu mẫu, test upload CV thật (PDF/DOCX) qua `/api/cv/match`, kiểm tra 4 màn hình trên trình duyệt.
- **P5.2 — Code Review (`@reviewer`)**:
  - Kiểm tra toàn bộ codebase Go & TypeScript: error handling, concurrency/context cancellation, bảo mật (`ADMIN_TOKEN`, `MaxBytesReader`, không lộ secret/raw JD), tuân thủ dependency rules (`store`, `llm` leaf packages).
- **P5.3 — Database & Query Review (`@db-reviewer`)**:
  - Kiểm tra lại `00001_init.sql` (constraints, indexes, `lock_timeout`) và chạy `EXPLAIN (ANALYZE, BUFFERS)` cho 4 query pattern chính (Tier 1 upsert, Tier 2 blocking, WoW/MoM/YoY trending, CV matching iterative HNSW).
- **P5.4 — Cập nhật `README.md` (`@fixer`)**:
  - Bổ sung hướng dẫn cài đặt, cấu hình `.env`, các lệnh `docker compose` và CLI `jml` hoàn chỉnh.
- **P5.5 — Nghiệm thu & Commit cuối (`Orchestrator` + `@fixer`)**:
  - Verify toàn bộ tiêu chí Business Requirements & Technical Design, đánh dấu `[x]` Phase 5 trong `document/tracking.md` và commit hoàn tất dự án.

---

## 3. Kế hoạch Phase 7: Refactor Cấu trúc, Concurrency, Hiệu năng & DB

- **Mục tiêu**: Tái cấu trúc codebase Backend & Frontend gọn sạch, xử lý triệt để race condition & stale processing recovery, tối ưu truy vấn vector/thời gian trên PostgreSQL 18 mà vẫn giữ đúng 6 bảng cốt lõi, leaf packages (`store`, `llm`) và duy nhất 1 custom interface `crawler.Source`.
- **Các bước triển khai (Steps 28–30)**:
  - **Step 28 — Đồng bộ tài liệu dự án (`@fixer`)**: Cập nhật `document/business-requirements.md`, `document/technical-design.md`, `document/implementation-plan.md`, `AGENTS.md`, `document/tracking.md` theo quyết định kiến trúc, bảo mật và Bubble Tea TUI.
  - **Step 29 — Refactor Backend, Concurrency & Tối ưu DB (`@go-specialist`)**:
    - Tách `CrawlRunner` khỏi `backend/cmd/jml/main.go` sang `backend/internal/runner/`; loại bỏ toàn bộ interface/adapter dư thừa để giữ đúng 1 custom interface `crawler.Source` và bảo toàn `store`/`llm` là leaf packages.
    - Thêm 2 migration mở rộng an toàn (giữ nguyên đúng 6 bảng):
      - `backend/migrations/00002_perf_and_recovery.sql` (`SET lock_timeout = '3s';`): thêm cột nullable `claimed_at TIMESTAMPTZ` trên `job_postings` + partial index hỗ trợ worker pool thu hồi các bản ghi bị treo ở trạng thái `'processing'`.
      - `backend/migrations/00003_effective_posted_idx.sql` (`-- +goose NO TRANSACTION`, `SET lock_timeout = '3s';`): `CREATE INDEX CONCURRENTLY` trên `COALESCE(posted_at, first_seen_at)` của `canonical_jobs`.
    - Tối ưu `MatchCandidates` bằng CTE `WITH top_jobs AS (...)` trước khi `LEFT JOIN job_postings` để kích hoạt HNSW index scan kết hợp `SET LOCAL hnsw.iterative_scan = relaxed_order;`.
    - Chuyển `POST /api/crawl/trigger` sang chạy bất đồng bộ trả `202 Accepted` (`409 Conflict` khi đang có lần crawl giữ lock); đồng bộ filter lương `min_salary` (giữ fallback `salary_min`); tính `remote_ratio`/`hybrid_ratio`/`onsite_ratio` thực tế từ `canonical_jobs.work_mode`.
  - **Step 30 — Refactor Frontend Feature-based (`@ts-specialist`)**:
    - Tái tổ chức `frontend/src/` theo cấu trúc feature-based: `app/`, `api/`, `components/{layout,ui}/`, `features/{dashboard,jobs,cv-match,ops}/`.
    - Đồng bộ DTO/query params (`min_salary`, phản hồi `202 Accepted` / `409 Conflict` của trigger crawl, hiển thị tỷ lệ `remote_ratio`/`hybrid_ratio`/`onsite_ratio` thực).
- **Verification Gates Phase 7**:
  - `gofmt`, `go vet ./...`, `go test -race ./...` và `go build ./...` pass sạch không race, không cảnh báo.
  - Kiểm tra tĩnh xác nhận `internal/store` và `internal/llm` là leaf packages; chỉ có duy nhất 1 custom interface `crawler.Source`.
  - Migration `00001`→`00002`→`00003` chạy idempotent (`up`/`down`/`up`) trên PostgreSQL 18 + pgvector, tổng số bảng vẫn đúng 6; `EXPLAIN (ANALYZE, BUFFERS)` xác nhận `MatchCandidates` sử dụng HNSW scan và lọc thời gian dùng `idx_canonical_effective_posted`.
  - Frontend `npx tsc --noEmit` và `npm run build` pass hoàn toàn.

---

## 4. Kế hoạch Phase 8: Vá Lỗi An Ninh Bảo Mật Toàn Diện

- **Mục tiêu**: Hardening toàn bộ bề mặt tấn công trên HTTP API, Crawler, CV Parser, Frontend SPA và Docker runtime trước khi đưa dịch vụ vào vận hành thực tế.
- **Các bước triển khai (Steps 31–32)**:
  - **Step 31 — Triển khai Security Hardening (`@go-specialist`, `@ts-specialist`, `@fixer`)**:
    - **HTTP Security Headers**: gắn `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Permissions-Policy` và `Content-Security-Policy` chặt chẽ.
    - **CSRF Protection**: kiểm tra `Sec-Fetch-Site` và `Origin` cho các request thay đổi trạng thái (`POST`/`PATCH`/`PUT`/`DELETE`).
    - **SSRF & DNS-Rebinding Protection**: tích hợp custom `DialContext` trong crawler HTTP transport để phân giải DNS và chặn loopback/private/link-local/metadata IP trước khi dial TCP; duy trì allowlist host, giới hạn redirect `≤ 3` hop cùng host và `io.LimitReader`.
    - **CV Parser Hardening**: giữ giới hạn upload `≤ 5MB` (`http.MaxBytesReader`), kiểm tra magic bytes `%PDF`/`PK`, giới hạn giải nén DOCX (`≤ 10MB` XML, `≤ 200,000` ký tự, chặn XML entity expansion), timeout `pdftotext` 20s, xóa file tạm trong `defer`, không lưu DB.
    - **Frontend URL Allowlist**: lọc chặt scheme `http:`/`https:` trước khi render `href` cho toàn bộ `source_links`.
    - **Docker & Network Hardening**: hỗ trợ `BIND_ADDR` (mặc định `127.0.0.1` cục bộ, đặt `0.0.0.0` trong container kết hợp `127.0.0.1:8080:8080` trên host), chạy container `app` với non-root user, `cap_drop: [ALL]`, `no-new-privileges:true`, fail-closed `ADMIN_TOKEN` (`503`).
  - **Step 32 — Security Audit & Regression Sweep (`@reviewer`, `@db-reviewer`)**:
    - Rà soát toàn bộ mã nguồn Go, TypeScript, SQL, `Dockerfile`, `docker-compose.yml` và `.env.example`; chạy bộ test bảo mật cho từng vector tấn công.
- **Verification Gates Phase 8**:
  - Test bảo mật pass với `-race`: SSRF `DialContext` chặn loopback/RFC1918/link-local; CSRF chặn cross-site `POST`/`PATCH` với `403`; response có đủ security headers; CV parser chặn oversize/magic bytes sai/zip-bomb; Frontend chặn `javascript:`/`data:` URL.
  - Quét tĩnh xác nhận không rò rỉ secret/token/raw JD; `docker compose config` hợp lệ với non-root, `cap_drop: [ALL]`, `no-new-privileges:true` và chỉ publish `127.0.0.1:8080`.

---

## 5. Kế hoạch Phase 9: Bubble Tea TUI, Verification, Service Startup & Hướng dẫn Sử dụng

- **Mục tiêu**: Xây dựng giao diện dòng lệnh tương tác `jml tui` bằng Go Bubble Tea song song với Web Dashboard, kiểm định toàn bộ hệ thống trên Docker thực tế, khởi chạy dịch vụ ổn định và hoàn thiện tài liệu hướng dẫn sử dụng.
- **Các bước triển khai (Steps 33–36)**:
  - **Step 33 — Xây dựng Bubble Tea TUI (`@go-specialist`)**:
    - Bổ sung `backend/internal/tui/` (`github.com/charmbracelet/bubbletea`, `bubbles`, `lipgloss`) dưới dạng thin REST client gọi `JML_API_URL` (mặc định `http://127.0.0.1:8080`, hỗ trợ `ADMIN_TOKEN`).
    - Nối subcommand `jml tui` trong `backend/cmd/jml/main.go` (đủ 5 subcommands: `serve | tui | crawl | reprocess | migrate`).
    - Triển khai đầy đủ 4 màn hình: Dashboard/Trends (WoW/MoM/YoY + work mode ratios + top skills), Job Explorer + Detail (filter/search/pagination/detail), CV Matching tức thời (nhập đường dẫn PDF/DOCX + bộ lọc -> Top 10 match/skill gaps/cv suggestions), Ops Control Center (`crawl_runs`, pipeline status, `llm_usage`, bật/tắt sources, trigger crawl `202`/`409`, retry dead).
  - **Step 34 — Kiểm thử TUI & Regression Suite (`@go-specialist`, `@reviewer`)**:
    - Viết unit/integration tests cho `internal/tui` dùng `httptest.Server` kiểm tra cả 4 tab, luồng điều hướng phím tắt, xử lý lỗi API (`401`, `409`, `503`, timeout).
    - Chạy toàn bộ test suite Backend (`go test -race ./...`) & Frontend (`npx tsc --noEmit`, `npm run build`).
  - **Step 35 — Build Production, Khởi chạy Service & E2E Verification (`@fixer`)**:
    - Build & khởi chạy `docker compose up -d --build` (`db` + `app`), verify healthcheck, migrations `00001`–`00003`, các endpoint REST (`/api/healthz`, `/api/trends/*`, `/api/jobs`, `/api/facets`, `/api/crawl/trigger` `401`/`202`), Web Dashboard và kết nối thực tế của `jml tui` tới service đang chạy.
  - **Step 36 — Hoàn thiện `README.md` & Nghiệm thu (`@fixer`)**:
    - Cập nhật `README.md` với hướng dẫn cài đặt, cấu hình `.env` (`BIND_ADDR`, `JML_API_URL`, `ADMIN_TOKEN`, ...), vận hành Docker, Web Dashboard, đầy đủ 5 CLI subcommands và bảng phím tắt `jml tui`.
- **Verification Gates Phase 9**:
  - `gofmt`, `go vet ./...`, `go test -race ./...` (bao gồm `internal/tui`), Frontend `tsc --noEmit` & `npm run build` đều pass 100%.
  - `docker compose ps` cho thấy cả `db` và `app` đều `Up (healthy)`, cổng chỉ bind `127.0.0.1:8080`, `GET /api/healthz` trả `200`, Web Dashboard tải SPA bình thường, `jml tui` chạy và tương tác được với API cục bộ.
  - `README.md` khớp thực tế triển khai, không chứa giá trị bí mật từ `.env`.

---

## 6. Rủi ro chính & Cách xử lý

| Rủi ro | Tác động | Cách xử lý trong quá trình triển khai |
| :--- | :--- | :--- |
| Môi trường host thiếu Go / `pdftotext` hoặc lệch phiên bản Node | Không chạy test trực tiếp trên host | Chạy `go test`, `go build` và integration test bên trong Docker container (`golang:1.27-trixie` / `app` image) |
| Thay đổi cấu trúc HTML/API của 4 sàn tuyển dụng | Crawler parse lỗi hoặc thiếu field | Dùng fixture tests offline trong M3; cô lập lỗi theo nguồn; lưu `raw_payload` để `jml reprocess` |
| Sai lệch DTO giữa Go backend và TS frontend | Lỗi runtime khi tích hợp ở M5 | Cố định `dto.go` và `types.ts` ngay tại M1 trước khi chia 3 lane song song |
| Chromium + Go worker vượt RAM trên máy cá nhân | OOM container `app` | Khởi tạo `go-rod` lazy, đóng page ngay sau fetch, giới hạn `shm_size: 1gb` và worker concurrency `N=4` |
| Chi phí hoặc rate limit API LLM (OpenRouter) | Gián đoạn pipeline hoặc tốn phí | Kiểm tra `LLM_DAILY_TOKEN_BUDGET` trước mỗi batch, bỏ qua khi `content_hash` không đổi, dùng mock LLM cho unit test |

---

## 7. Kế hoạch Phase 12: Free-Tier Low-Storage Deployment & CV Feature Flag

- **Mục tiêu**: Hỗ trợ triển khai tiết kiệm dung lượng trên hạ tầng miễn phí theo kiến trúc Option 2 (Render/Koyeb web-only + GitHub Actions daily crawl + Neon/Supabase Postgres) mà vẫn giữ tương thích ngược 100% với chế độ self-host Docker mặc định.
- **Các hạng mục triển khai**:
  1. **Tài liệu & cấu hình mẫu (`@planner`)**: Cập nhật `.env.example`, `document/business-requirements.md`, `document/technical-design.md`, `document/implementation-plan.md`, `document/tracking.md`.
  2. **Backend Config, Feature Gates & Maintenance (`@go-specialist`)**:
     - Bổ sung 6 biến môi trường tùy chọn (`ENABLE_CV_MATCH`, `WEB_ONLY`, `COMPACT_AFTER_DEDUP`, `EMBEDDING_RETENTION_DAYS`, `DEDUP_DECISION_RETENTION_DAYS`, `CRAWL_RUN_RETENTION_DAYS`) cùng `config.Load()` mode-aware và `config.LoadDBOnly()`.
     - Bổ sung `features: { cv_match, web_only }` trong `GET /api/healthz`; gate `POST /api/cv/match` theo `ENABLE_CV_MATCH` và `POST /api/crawl/trigger` + scheduler theo `WEB_ONLY`.
     - Thêm post-crawl maintenance queries trong `internal/store` và gọi sau dedup trong `internal/runner` (compact finalized `raw_payload`/`extracted_metrics`, prune `embedding` > N ngày khi `!ENABLE_CV_MATCH`, prune `dedup_decisions` & `crawl_runs` cũ).
  3. **Frontend Feature-Aware UI (`@ts-specialist`)**:
     - Đọc `features` từ `GET /api/healthz`; ẩn tab/route CV Match khi `cv_match=false` và ẩn nút Trigger Crawl trên Ops khi `web_only=true`.
  4. **Docker & GitHub Actions (`@fixer`)**:
     - Bổ sung stage `runtime-web` trong `Dockerfile` (không cài Chromium/Poppler cho Render/Koyeb).
     - Tạo workflow GitHub Actions chạy crawl + pipeline hàng ngày lúc `0 18 * * *` UTC (`01:00` VN) kèm `workflow_dispatch`.
- **Verification Gates Phase 12**:
  - `gofmt`, `go vet ./...`, `go test -race ./...` và `go build ./...` pass sạch (bao gồm test config modes, feature flags và maintenance queries).
  - Frontend `npx tsc --noEmit` và `npm run build` pass sạch.
  - Build Docker target `runtime-web` thành công, không chứa Chromium/Poppler; YAML workflow hợp lệ.
  - Kiểm tra ràng buộc `AGENTS.md`: vẫn đúng 6 bảng DB, `internal/store` & `internal/llm` là leaf packages, duy nhất 1 interface `crawler.Source`, không rò rỉ secret.

---

## 8. Kế hoạch Phase 13: Hardening Pipeline Resilience & Crawler Observability

- **Mục tiêu**: Nâng cao khả năng chống chịu lỗi LLM/Embedding cho pipeline chạy tự động (đặc biệt trên Free-Tier CI), tăng khả năng chẩn đoán crawler khi gặp anti-bot/đổi markup, sửa lỗi phân trang/parser ở `vietnamworks` & `topdev`, và cập nhật GitHub Actions workflow sang Node 24 native.
- **Các hạng mục triển khai**:
  1. **Gói 1 — Pipeline Resilience, LLM/Config & Maintenance (`@go-specialist`)**:
     - Tách bước lưu `MarkExtracted` trước khi gọi `Embed` để tránh gọi trùng LLM extraction khi embedding thất bại.
     - Thêm `store.ReleaseClaimedPosting` và cơ chế circuit breaker + fast-fail cho lỗi provider không thể retry (trả về `pending` mà không tăng `extraction_attempts` thành `dead`).
     - Thêm 6 biến cấu hình tùy chọn (`PIPELINE_WORKERS`, `LLM_TIMEOUT_SECONDS`, `LLM_RPM_LIMIT`, `PIPELINE_MAX_CONSECUTIVE_ERRORS`, `EMBEDDING_BASE_URL`, `EMBEDDING_API_KEY`) trong `internal/config` và nối với `llm.Client`, `pipeline`, `cmd/jml`.
     - Đảm bảo post-crawl maintenance luôn chạy bằng context giới hạn riêng trong `jml crawl` và `RecoverStaleProcessing` trong `RunDrain`.
  2. **Gói 2 — Crawler Observability, Adapter Fixes & Free-Tier CI (`@go-specialist`, `@fixer`)**:
     - Thêm structured warning diagnostics trong `crawler.Fetcher` (`WithLogger`) và phân loại lượt crawl `0` job thành `partial` kèm `error_summary` trong `runner`.
     - Sửa `vietnamworks` (khử trùng lặp xuyên trang, dừng sớm khi trang lặp/toàn bộ đã biết) và `topdev` (chuyển sang listing IT tổng quát bỏ `keyword=go`, thêm fallback `__NEXT_DATA__` và anchor `/viec-lam/<slug>-<id>`, khử trùng lặp xuyên trang).
     - Cập nhật `.github/workflows/crawl.yml` (`actions/checkout@v6`, `actions/setup-go@v6`, `max_pages` mặc định `10`, thêm env vars tuning/embedding), `.env.example` và đồng bộ tài liệu dự án (`technical-design.md`, `implementation-plan.md`, `README.md`, `tracking.md`).
- **Verification Gates Phase 13**:
  - `gofmt`, `go vet ./...`, `go test -race -count=1 ./...` và `go build ./...` pass sạch (bao gồm tests cho circuit breaker, `ReleaseClaimedPosting`, decoupled `MarkExtracted`, config validation, crawler diagnostics, `vietnamworks` & `topdev` fallback/dedup, always-run maintenance).
  - `.github/workflows/crawl.yml` vượt qua kiểm tra cú pháp YAML và khớp chính xác tên biến môi trường của `internal/config`.
  - Đảm bảo ràng buộc `AGENTS.md`: không thêm bảng DB hay migration thừa, `internal/store` & `internal/llm` vẫn là leaf packages, duy nhất 1 interface `crawler.Source`, không rò rỉ secret.

---

## 9. Kế hoạch Phase 14: Crawler JSON Search API (100% IT Jobs) & `NormalizeCompany`

- **Mục tiêu**: Khắc phục tình trạng `vietnamworks` crawl nhầm tin ngoài ngành IT và thiếu `posted_at`, đồng thời khôi phục `topdev` trên GitHub Actions runner bằng cách gọi trực tiếp JSON Search API (50 IT jobs/trang), và sửa lỗi `NormalizeCompany` làm mất từ khóa ngành (`"cong nghiep"`, `"phan mem"`).
- **Các hạng mục triển khai**:
  1. **Backend Crawler JSON Helpers & Adapters (`@go-specialist`)**:
     - Bổ sung `FetchJSON`, `PostJSON`, `HTTPStatusError`, `StripHTML` trong `internal/crawler/crawler.go` (giữ nguyên SSRF `DialContext`, redirect guard và giới hạn 10 MiB, không bật browser fallback).
     - Sửa `NormalizeCompany` chuyển sang phrase-level stripping để giữ nguyên `"cong nghiep"`, `"phan mem"`.
     - Nâng cấp `vietnamworks` sang `POST https://ms.vietnamworks.com/job-search/v1.0/search` lọc `jobFunction parentId: 5` (0-based, `hitsPerPage: 50`, `approvedOn`→`posted_at`, bỏ qua tin ẩn danh, `ResolveURL` trên `webBaseURL`).
     - Nâng cấp `topdev` sang `GET https://api.topdev.vn/td/v2/jobs/search/v2` (page-1 403/404 fallback `/td/v2/jobs`, 1-based `page_size=50`, polymorphic PHP JSON decoding, `DD-MM-YYYY` + relative `since`→`posted_at`, `ResolveURL` trên `webBaseURL`).
     - Giữ nguyên `itviec` cho chế độ chạy cục bộ/self-hosted.
  2. **CI Workflow & Tài liệu (`@fixer`)**:
     - Cập nhật mặc định `max_pages` từ `10` → `5` trong `.github/workflows/crawl.yml` (và `README.md`) để khớp tốc độ 50 IT jobs/trang; đồng bộ `technical-design.md` (§8.6), `implementation-plan.md` (§9), `tracking.md`.
- **Verification Gates Phase 14**:
  - `gofmt`, `go vet ./...`, `go test -race -count=1 ./...` và `go build ./...` pass sạch (bao gồm fixture/unit tests cho `FetchJSON`/`PostJSON`, `NormalizeCompany`, `vietnamworks` IT filter/`approvedOn`, `topdev` polymorphic JSON & page-1 fallback).
  - `.github/workflows/crawl.yml` hợp lệ YAML (`ruby -ryaml`).
  - Tuân thủ đầy đủ `AGENTS.md` (6 bảng DB, leaf `store`/`llm`, 1 interface `crawler.Source`, không rò rỉ secret).

---

## 10. Kế hoạch Phase 15: Chất lượng Dữ liệu & Nguồn ATS Chính thức

- **Mục tiêu**: Chuẩn hóa nhất quán `city`, `level`, `exp_years` trong pipeline trích xuất, bổ sung `jml reprocess --dead-only`, dời cron CI sang phút off-peak `23 18 * * *`, và mở rộng thêm 3 nguồn JSON API chính thức ổn định trên GitHub Actions (`greenhouse`, `smartrecruiters`, `ashby`).
- **Các hạng mục triển khai**:
  1. **M15.1 — Chất lượng dữ liệu & CLI (`@go-specialist`)**:
     - Làm tròn `exp_years` float an toàn, bổ sung `NormalizeCity` & `NormalizeLevel` trong `internal/pipeline/normalize.go` và tinh chỉnh `backend/prompts/extract_jd.txt`.
     - Thêm cờ `--dead-only` cho `jml reprocess` trong `backend/cmd/jml/main.go`.
  2. **M15.3 — 3 Nguồn ATS Chính thức, Migration & TUI/Web UI (`@go-specialist`, `@ts-specialist`)**:
     - Tạo `internal/crawler/atsfilter.go` và 3 adapter `greenhouse`, `smartrecruiters`, `ashby` (kèm biến tùy chọn `GREENHOUSE_BOARDS`, `SMARTRECRUITERS_BOARDS`, `ASHBY_BOARDS` trong `internal/config`).
     - Thêm `ListKnownPostingTimestamps` và `TouchPostingsLastSeen` trong `internal/store/postings.go`, kết nối trong `internal/runner/runner.go`.
     - Thêm migration `00005_add_ats_sources.sql` seed 3 nguồn mới vào `source_configs` (vẫn đúng 6 bảng DB).
     - Cập nhật filter & source badges/styles trên Web Frontend (`frontend/src/`) và Bubble Tea TUI (`backend/internal/tui/`).
  3. **CI Workflow, `.env.example` & Tài liệu (`@fixer`)**:
     - Cập nhật `.github/workflows/crawl.yml`: cron `23 18 * * *`, input `retry_dead`, vars `GREENHOUSE_BOARDS`/`SMARTRECRUITERS_BOARDS`/`ASHBY_BOARDS`, nguồn CI mặc định `vietnamworks,greenhouse,smartrecruiters,ashby`.
     - Đồng bộ `.env.example`, `README.md`, `document/technical-design.md` (§8.7), `document/implementation-plan.md` (§10), `document/tracking.md`.
- **Verification Gates Phase 15**:
  - `gofmt`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...` pass sạch; Frontend `npx tsc --noEmit` & `npm run build` pass sạch.
  - `@db-reviewer` xác nhận migration `00005_add_ats_sources.sql` an toàn (`lock_timeout = '3s'`, idempotent, đúng 6 bảng DB).
  - `.github/workflows/crawl.yml` hợp lệ YAML (`ruby -ryaml`) và `bash -n`; tuân thủ đầy đủ `AGENTS.md`.
