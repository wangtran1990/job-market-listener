# Vietnam IT Job Market Listener (`jml`)

Hệ thống thu thập, chuẩn hóa và phân tích thị trường việc làm IT tại Việt Nam phục vụ nhu cầu cá nhân (không repost nguyên văn JD, không thương mại hóa). Dữ liệu được thu thập tự động từ 3 sàn tuyển dụng: **VietnamWorks**, **TopDev** và **ITViec**, qua pipeline trích xuất AI + khử trùng lặp 3 tầng, hiển thị đồng bộ trên **Web Dashboard** và **Terminal UI (`jml tui`)**.

---

## 1. Tổng quan & Tính năng chính

- **Thu thập dữ liệu 3 nguồn tự động (2 lần/ngày)**:
  - Hỗ trợ `vietnamworks`, `topdev`, `itviec` theo chiến lược **HTTP/API-first**, chỉ khởi tạo lazy headless browser (`go-rod` + `go-rod/stealth`) khi gặp anti-bot/Cloudflare.
  - Rate limit `3–6s` kèm jitter, dừng phân trang sớm khi dữ liệu không đổi `content_hash`, cô lập lỗi từng nguồn và lưu trữ raw data lake (`job_postings.raw_payload`) lâu dài để dễ tái xử lý.
  - Scheduler cron mặc định `0 7,19 * * *` (giờ Việt Nam, kèm jitter) và dùng PostgreSQL advisory lock (`pg_try_advisory_lock`) tránh chạy chồng chéo.
- **Trích xuất Metrics & Embedding bằng AI/LLM**:
  - Tích hợp chuẩn OpenAI-compatible API (OpenRouter hoặc provider tương thích) để trích xuất `role`, `level`, `skills`, `salary_min/max` (quy đổi về VND theo `USD_TO_VND_RATE`), `city`, `district`, `work_mode`, `exp_years`, `language_req`, `domain`, `summary`.
  - Giới hạn chi phí theo ngày qua `LLM_DAILY_TOKEN_BUDGET` và bảng `llm_usage`.
- **Khử trùng lặp 3 tầng (Deduplication)**:
  1. **Tầng 1 (Cùng sàn — Deterministic)**: Khớp `(source, source_job_id)` / `url_norm`; nếu `content_hash` không đổi thì chỉ cập nhật `last_seen_at`, bỏ qua bước gọi LLM.
  2. **Tầng 2 (Xuyên sàn — Candidate Blocking)**: Lọc ứng viên trên `canonical_jobs` theo `company_norm`, `city`, cửa sổ `posted_at ±21 ngày` và độ tương đồng tiêu đề (`pg_trgm >= 0.45`) hoặc vector (`cosine >= 0.82`); auto-merge khi `cosine >= 0.95` và `title_sim >= 0.80`.
  3. **Tầng 3 (AI/LLM Adjudication)**: Đánh giá cặp nghi ngờ còn lại kèm confidence score (`>= 0.70`) và lưu cache vào `dedup_decisions`.
- **Web Dashboard & Bubble Tea Terminal UI (`jml tui`)**:
  - 4 màn hình chức năng đồng nhất: **Dashboard (Trends WoW/MoM/YoY)**, **Job Explorer**, **CV Matching tức thời**, và **Ops Control Center**.
  - `jml tui` hoạt động như **thin REST client** kết nối tới API của `jml serve` (không kết nối DB trực tiếp).
- **Bảo mật & Quyền riêng tư**:
  - Phục vụ mục đích sử dụng cá nhân: **không trả nguyên văn nội dung JD** qua API, chỉ trả metrics chuẩn hóa, tóm tắt ngắn và link tin gốc.
  - **Không lưu file hoặc nội dung CV** vào database hay đĩa lâu dài (upload tối đa 5 MB, xử lý trong bộ nhớ / xóa file tạm ngay trong `defer`).
  - Bảo vệ endpoint quản trị bằng `ADMIN_TOKEN` (fail-closed `503` khi chưa cấu hình), HTTP security headers, CSRF origin check và SSRF DNS-rebinding protection.

---

## 2. Tech Stack & Cấu trúc thư mục

- **Backend & TUI**: Go `1.27.4` (`net/http` ServeMux, `pgx/v5`, `pgvector-go`, `goose` embed migrations, `go-rod` + `stealth`, `golang.org/x/time/rate`, `log/slog`, `charmbracelet/bubbletea`, `bubbles`, `lipgloss`), đóng gói thành 1 binary duy nhất `jml`.
- **Database**: PostgreSQL `18` + `pgvector 0.8.7` + `pg_trgm` với đúng **6 bảng cốt lõi**: `crawl_runs`, `source_configs`, `canonical_jobs`, `job_postings`, `dedup_decisions`, `llm_usage` và **3 SQL migrations**.
- **Frontend**: React `19` + Vite `8` + TypeScript `7` + TanStack Query `5` + React Router `8` (`react-router`) + Recharts `3` (build static và nhúng trực tiếp vào binary Go qua `embed.FS`).
- **Triển khai**: Docker Compose 2 containers (`db`: `pgvector/pgvector:pg18-trixie`, `app`: multi-stage build kết thúc ở `debian:trixie-slim` kèm `chromium` và `poppler-utils`).

```text
job-market-listener/
├── AGENTS.md                        # Quy tắc vận hành & ràng buộc kiến trúc
├── Dockerfile                       # Multi-stage build (Node -> Go -> Debian slim)
├── docker-compose.yml               # Orchestration 2 containers (db + app)
├── .env.example                     # Mẫu biến môi trường
├── README.md                        # Tài liệu hướng dẫn sử dụng & vận hành
├── document/                        # Tài liệu nghiệp vụ, thiết kế kỹ thuật & tracking
├── backend/
│   ├── cmd/jml/main.go              # Entrypoint CLI (serve, tui, crawl, reprocess, migrate)
│   ├── migrations/                  # 3 SQL migrations (goose embed)
│   │   ├── 00001_init.sql
│   │   ├── 00002_job_postings_claimed_at.sql
│   │   └── 00003_canonical_effective_posted_idx.sql
│   ├── prompts/                     # Prompt templates cho Extract, Dedup, CV Match
│   └── internal/
│       ├── analytics/               # Tổng hợp xu hướng WoW/MoM/YoY, work_mode, facets
│       ├── api/                     # REST handlers, security/CSRF/ADMIN_TOKEN middleware, SPA
│       ├── config/                  # Đọc & validate biến môi trường
│       ├── crawler/                 # Interface Source, HTTP/Rod/SSRF-safe helpers & 3 nguồn
│       ├── cv/                      # Parse PDF/DOCX hardened, hybrid filter & LLM match
│       ├── dedup/                   # Dedup 3 tầng (deterministic, blocking, LLM)
│       ├── llm/                     # Leaf package: OpenAI-compatible HTTP client
│       ├── pipeline/                # Worker pool extract -> embed -> dedup + stale recovery
│       ├── runner/                  # Điều phối chạy crawl & khóa đồng thời
│       ├── scheduler/               # Cron 2 lần/ngày + advisory lock
│       ├── store/                   # Leaf package: PostgreSQL queries, tx, pgvector
│       └── tui/                     # Bubble Tea Terminal UI (thin REST client)
└── frontend/
    └── src/
        ├── api/                     # Typed fetch client, DTO types & TanStack Query hooks
        ├── app/                     # Router, QueryClient provider & App bootstrap
        ├── components/              # layout/ (AppShell) & ui/ (primitives, charts, links)
        ├── features/                # dashboard/, jobs/, cv-match/, ops/
        └── utils/                   # Formatters & URL scheme allowlist helpers
```

---

## 3. Biến môi trường (`.env`)

Tạo `.env` từ `.env.example` và điền các giá trị phù hợp (không commit `.env` lên Git):

```env
# PostgreSQL (Docker)
POSTGRES_USER=jml
POSTGRES_PASSWORD=change_me_strong_password
POSTGRES_DB=jml
DATABASE_URL=postgres://jml:change_me_strong_password@db:5432/jml?sslmode=disable

# AI / LLM (OpenAI-compatible API, e.g. OpenRouter)
LLM_BASE_URL=https://openrouter.ai/api/v1
LLM_API_KEY=sk-or-v1-replace-me
LLM_MODEL_EXTRACT=openai/gpt-4o-mini
LLM_MODEL_MATCH=openai/gpt-4o-mini
EMBEDDING_MODEL=openai/text-embedding-3-small
EMBEDDING_DIMS=1536
LLM_DAILY_TOKEN_BUDGET=1000000

# Business & Scheduler
USD_TO_VND_RATE=25400
CRAWL_SCHEDULE=0 7,19 * * *
CRAWL_JITTER_MINUTES=20

# Server & Security
PORT=8080
BIND_ADDR=127.0.0.1
ADMIN_TOKEN=replace_with_random_admin_token
JML_API_URL=http://127.0.0.1:8080
```

| Biến | Mặc định / Mẫu | Ý nghĩa |
| :--- | :--- | :--- |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | `jml` / bắt buộc / `jml` | Thông tin khởi tạo database trong container `db` |
| `DATABASE_URL` | `postgres://jml:...@db:5432/jml?sslmode=disable` | Chuỗi kết nối PostgreSQL (`db` trong Docker Compose, hoặc `127.0.0.1` nếu chạy `jml` trên host) |
| `LLM_BASE_URL` | `https://openrouter.ai/api/v1` | Base URL chuẩn OpenAI-compatible |
| `LLM_API_KEY` | *(bắt buộc)* | API key cho provider LLM/Embedding |
| `LLM_MODEL_EXTRACT` | `openai/gpt-4o-mini` | Model trích xuất JD/CV và adjudicate dedup |
| `LLM_MODEL_MATCH` | `openai/gpt-4o-mini` | Model chấm điểm & gợi ý cải thiện CV |
| `EMBEDDING_MODEL` | `openai/text-embedding-3-small` | Model tạo vector embedding |
| `EMBEDDING_DIMS` | `1536` | Số chiều vector (hệ thống yêu cầu `1536`) |
| `LLM_DAILY_TOKEN_BUDGET` | `1000000` (code default `500000`) | Hạn mức token LLM mỗi ngày |
| `USD_TO_VND_RATE` | `25400` (code default `25500`) | Tỷ giá quy đổi lương USD sang VND |
| `CRAWL_SCHEDULE` | `0 7,19 * * *` | Lịch cron crawl tự động |
| `CRAWL_JITTER_MINUTES` | `20` | Độ lệch ngẫu nhiên (phút) quanh lịch cron |
| `PORT` | `8080` | Cổng HTTP của `jml serve` |
| `BIND_ADDR` | `127.0.0.1` | Địa chỉ lắng nghe của HTTP server *(xem giải thích bên dưới)* |
| `ADMIN_TOKEN` | *(khuyến nghị chuỗi ngẫu nhiên dài)* | Bearer token bảo vệ `/api/crawl/*`, `/api/pipeline/*`, `/api/sources`. Nếu để trống, các endpoint quản trị sẽ fail-closed trả `503` |
| `JML_API_URL` | `http://127.0.0.1:8080` | URL REST API mà `jml tui` kết nối tới |
| `PIPELINE_WORKERS` | `4` *(tùy chọn, `1–32`)* | Số worker trích xuất/dedup chạy song song |
| `LLM_TIMEOUT_SECONDS` | `60` *(tùy chọn, `5–600`)* | Timeout HTTP (giây) cho mỗi request LLM/Embedding |
| `LLM_RPM_LIMIT` | `0` *(tùy chọn, `0` = không giới hạn)* | Giới hạn requests/phút phía client cho LLM/Embedding |
| `PIPELINE_MAX_CONSECUTIVE_ERRORS` | `5` *(tùy chọn, `0` = tắt)* | Số lỗi retryable liên tiếp trước khi circuit breaker ngắt sớm lượt chạy (trả tin về `pending`, không đốt `dead`) |
| `EMBEDDING_BASE_URL` | *(tùy chọn, mặc định `LLM_BASE_URL`)* | Base URL OpenAI-compatible riêng cho Embedding nếu tách provider |
| `EMBEDDING_API_KEY` | *(tùy chọn, mặc định `LLM_API_KEY`)* | API key riêng cho Embedding khi cấu hình `EMBEDDING_BASE_URL` khác |
| `GREENHOUSE_BOARDS`, `SMARTRECRUITERS_BOARDS`, `ASHBY_BOARDS` | *(tùy chọn, mặc định danh sách VN tech tích hợp)* | Danh sách board token/slug phân tách bằng dấu phẩy để tùy chỉnh nguồn ATS chính thức |

*(Các biến tùy chọn cho chế độ Free-Tier web-only & retention như `ENABLE_CV_MATCH`, `WEB_ONLY`, `COMPACT_AFTER_DEDUP`, `EMBEDDING_RETENTION_DAYS`, `DEDUP_DECISION_RETENTION_DAYS`, `CRAWL_RUN_RETENTION_DAYS` được ghi chú đầy đủ trong [`.env.example`](./.env.example).)*

### Lưu ý về `BIND_ADDR` và `JML_API_URL`
- **Chạy trực tiếp trên host (`./bin/jml serve`)**: `BIND_ADDR` mặc định là `127.0.0.1`, chỉ cho phép kết nối từ loopback trên máy cục bộ, tránh lộ dịch vụ ra mạng LAN/Internet.
- **Chạy trong Docker Compose (`docker-compose.yml`)**: Container `app` thiết lập `BIND_ADDR=0.0.0.0` ở tầng environment của container để nhận kết nối đi qua bridge network của Docker, kết hợp với port mapping `127.0.0.1:8080:8080` trên host. Nhờ vậy trình duyệt và `jml tui` trên host truy cập được `http://127.0.0.1:8080` trong khi cổng `8080` vẫn không bị mở ra bên ngoài host.
- **`JML_API_URL`**: `jml tui` sử dụng biến này (hoặc cờ `--api`) để kết nối tới `jml serve` qua HTTP REST; mặc định `http://127.0.0.1:<PORT>`.

### Tinh chỉnh Pipeline & Free-Tier CI (`.github/workflows/crawl.yml`)
- Workflow crawl định kỳ hàng ngày trên GitHub Actions chạy lúc `23 18 * * *` UTC (`01:23` giờ Việt Nam — phút off-peak tránh nghẽn hàng đợi `:00`), mặc định nguồn CI-safe JSON API `vietnamworks,greenhouse,smartrecruiters,ashby` (`topdev` và `itviec` vẫn giữ nguyên cho chế độ chạy cục bộ/self-hosted), `max_pages=5`, `PIPELINE_WORKERS=2`, `LLM_TIMEOUT_SECONDS=90`, `PIPELINE_MAX_CONSECUTIVE_ERRORS=5`.
- Hỗ trợ `workflow_dispatch` inputs (`sources`, `max_pages`, `retry_dead` chạy `jml reprocess --dead-only` trước khi crawl), 2 secret tùy chọn `EMBEDDING_BASE_URL` / `EMBEDDING_API_KEY` và 3 repository vars tùy chọn `GREENHOUSE_BOARDS` / `SMARTRECRUITERS_BOARDS` / `ASHBY_BOARDS`.
- **Kiểm tra DB chỉ đọc (`.github/workflows/db-inspect.yml`)**: Chạy thủ công qua `workflow_dispatch` (`mode`: `full|summary|errors|samples`, `sample_limit`: `1–50`) dùng `secrets.DATABASE_URL` bên trong giao dịch `BEGIN READ ONLY` + `SET LOCAL statement_timeout = '15s'` (tương thích cả Neon direct & pooled endpoint) để xem tổng quan pipeline, dung lượng bảng, lỗi trích xuất/crawl và mẫu metrics chuẩn hóa qua `gh run view --log` mà không xuất nguyên văn JD (`raw_payload`) hay secret.
- Lưu ý: Trên repository công khai, log GitHub Actions có thể đọc công khai — workflow chỉ xuất số liệu tổng hợp và metrics chuẩn hóa đã lược bỏ nguyên văn JD.

---

## 4. Hướng dẫn Khởi chạy nhanh (Docker Compose / Podman)

### Chạy bằng Docker Compose (khuyến nghị)
*(Có thể thay `docker compose` bằng `podman compose` nếu dùng Podman).*

```bash
# 1. Tạo file .env từ mẫu và điền POSTGRES_PASSWORD, LLM_API_KEY, ADMIN_TOKEN
cp .env.example .env

# 2. Build image và khởi động 2 containers (db + app)
docker compose up -d --build

# 3. Chạy database migrations
docker compose exec app jml migrate up

# 4. Kiểm tra trạng thái sức khỏe API & PostgreSQL
curl -fsS http://127.0.0.1:8080/api/healthz
# Kết quả mong đợi: {"status":"ok","db":"ok"}
```

Sau khi healthcheck thành công, mở trình duyệt tại **`http://127.0.0.1:8080`**.

### Build và chạy binary `./bin/jml` trực tiếp trên host

Binary `jml` nhúng static frontend từ `backend/internal/api/dist` qua `embed.FS`. Do đó khi build trực tiếp trên host (cần Node.js 26+ và Go 1.27+):

```bash
# 1. Build frontend và copy sang thư mục embed của backend
cd frontend
npm ci
npm run build
rm -rf ../backend/internal/api/dist
cp -r dist ../backend/internal/api/dist

# 2. Build binary Go tại ./bin/jml
cd ../backend
go build -trimpath -ldflags="-s -w" -o ../bin/jml ./cmd/jml
cd ..
```

**Lưu ý khi chạy `./bin/jml` trên host**:
- Nếu chạy `jml tui` trên host kết nối tới container `app` đang chạy: chỉ cần export `JML_API_URL=http://127.0.0.1:8080` (hoặc chạy `./bin/jml tui`), không cần cài PostgreSQL/Chromium trên host.
- Nếu chạy `jml serve` hoặc `jml crawl` trực tiếp trên host:
  - Đổi host trong `DATABASE_URL` từ `@db:5432` thành `@127.0.0.1:5432` và giữ `BIND_ADDR=127.0.0.1`.
  - Cài sẵn `poppler-utils` (`pdftotext`) nếu dùng CV PDF matching và `chromium` nếu crawl gặp anti-bot cần browser fallback.

---

## 5. Hướng dẫn sử dụng Web Dashboard (`http://127.0.0.1:8080`)

Giao diện web gồm 4 màn hình chính trên thanh điều hướng:

1. **Dashboard (`/`)**:
   - Xem tổng quan KPI số lượng việc làm và mức lương trung bình kèm % biến động theo Tuần (**WoW**), Tháng (**MoM**), Năm (**YoY**).
   - Theo dõi tỷ lệ phân bố hình thức làm việc thực tế (`remote_ratio`, `hybrid_ratio`, `onsite_ratio`), biểu đồ chuỗi thời gian và xếp hạng top skills.
2. **Job Explorer (`/jobs`)**:
   - Tìm kiếm từ khóa (`q`) và lọc đa tiêu chí: `city`, `role`, `level`, `work_mode`, `source`, `skill`, `min_salary`, `posted_within`. Toàn bộ bộ lọc được đồng bộ lên URL query params để dễ chia sẻ/bookmark.
   - Nhấn vào một dòng để mở **Detail Drawer** xem đầy đủ metrics đã chuẩn hóa (không hiển thị nguyên văn JD) cùng danh sách liên kết gốc trên các sàn (chỉ cho phép scheme `http:` / `https:`).
3. **CV Match (`/cv-match`)**:
   - Kéo thả hoặc chọn file CV (`.pdf` dạng text hoặc `.docx`, tối đa **5 MB**).
   - Thiết lập bộ lọc mong muốn (`posted_within` 7/14/30 ngày, thành phố, work mode, level, role, lương tối thiểu, nguồn).
   - Hệ thống trích xuất text CV, chạy hybrid vector search (`pgvector`) + chấm điểm LLM để trả về **Top 10** công việc phù hợp nhất kèm `match_score`, lý do khớp (`match_reasons`), lỗ hổng kỹ năng (`skill_gaps`), gợi ý chỉnh sửa CV (`cv_suggestions`) và link gốc.
4. **Ops (`/ops`)**:
   - **Xác thực bằng `ADMIN_TOKEN`**: Nhập giá trị `ADMIN_TOKEN` vào ô token trên đầu trang Ops và bấm lưu. Token chỉ được lưu trong `sessionStorage` của tab trình duyệt hiện tại (có nút xóa khỏi phiên) và được đính kèm dưới dạng `Authorization: Bearer <token>` khi gọi API quản trị. Nếu server chưa đặt `ADMIN_TOKEN`, trang Ops sẽ nhận mã `503` (chế độ fail-closed).
   - **Tiến độ xử lý trực tiếp (Live Pipeline Progress)**:
     - **Stepper 4 bước**: `1. Thu thập (Crawl)` → `2. Trích xuất & Nhúng AI` → `3. Khử trùng lặp (Dedup)` → `4. Hoàn tất`.
     - **Thanh tiến trình & chỉ số thời gian thực**: Hiển thị phần trăm hoàn thành (`progress_pct`), tổng / hoàn thành / còn lại (`total_postings`, `completed_postings`, `remaining_postings`), thời gian đã chạy (`elapsed_seconds`), tốc độ xử lý (`tin/phút`), thời gian ước tính còn lại (**ETA**), lịch crawl tự động kế tiếp (`next_scheduled_crawl`) và công tắc **Auto-refresh 3s** (tự động bật khi crawl/pipeline đang hoạt động).
     - **Danh sách Active Workers**: Hiển thị các worker đang chạy theo từng bước (`Trích xuất LLM`, `Nhúng vector`, `Khử trùng lặp`, …) kèm ID tin, sàn nguồn, tiêu đề và thời gian xử lý hiện tại.
   - **Điều phối & Giám sát**: Theo dõi lịch sử `crawl_runs` (kèm cột **Thời lượng** `duration_seconds`), số lượng hàng đợi pipeline (`pending`, `processing`, `done`, `failed`, `dead`), mức tiêu thụ `llm_usage` theo ngày, bật/tắt từng nguồn crawl, kích hoạt crawl bất đồng bộ (`202 Accepted` hoặc `409 Conflict` nếu đang có tiến trình chạy) và retry hàng loạt tin `dead`.

---

## 6. Hướng dẫn sử dụng Terminal UI — Bubble Tea (`jml tui`)

`jml tui` là giao diện dòng lệnh tương tác đầy đủ 4 màn hình tương đương Web Dashboard, giao tiếp qua HTTP REST với `jml serve`.

### Khởi chạy TUI

```bash
# Trên host (khuyến nghị khi dùng CV Match để duyệt file CV cục bộ)
./bin/jml tui
# Hoặc chỉ định API URL khác:
./bin/jml tui --api http://127.0.0.1:8080

# Chạy trực tiếp bên trong container app:
docker compose exec -it app jml tui --api http://127.0.0.1:8080
```

> **Bảo mật `ADMIN_TOKEN` trong TUI**: Binary tự đọc `--api` (mặc định lấy `JML_API_URL` hoặc `http://127.0.0.1:<PORT>`) và `--token` (mặc định lấy `ADMIN_TOKEN`). Tuy nhiên, **khuyến nghị không truyền `--token ...` trực tiếp trên command line** để tránh lộ secret qua `ps` hoặc shell history; hãy chuyển sang tab `[4] Vận hành` và nhấn phím `t` để nhập token (hiển thị dạng `•`, chỉ lưu trong RAM và không ghi đĩa).

### Bảng phím tắt chuẩn

#### Phím tắt Toàn cục & Điều hướng chung

| Phím | Chức năng |
| :--- | :--- |
| `1` / `2` / `3` / `4` | Chuyển nhanh tới Tab Tổng quan / Khám phá Job / Đối chiếu CV / Vận hành |
| `]` / `[` | Chuyển Tab sau / Tab trước |
| `r` | Làm mới dữ liệu của Tab đang mở |
| `?` | Mở / đóng **Help Overlay Modal** xem toàn bộ phím tắt |
| `↑`/`k`, `↓`/`j`, `←`/`h`, `→`/`l` | Di chuyển con trỏ, cuộn danh sách hoặc đổi chip bộ lọc |
| `Enter` | Chọn mục / mở modal chi tiết |
| `Esc` | Đóng modal hiện tại hoặc thoát chế độ nhập liệu (`ModeInput`) |
| `q` | Thoát ứng dụng (ở chế độ thường) hoặc đóng modal |
| `Ctrl+C` | Luôn thoát ứng dụng an toàn ở mọi chế độ |

#### Quy tắc `ModeInput` (Chế độ nhập liệu)
Khi kích hoạt các ô nhập văn bản như tìm kiếm (`/`), lọc text (`Skill`/`MinSal`), đường dẫn CV (`e`), nhập `ADMIN_TOKEN` (`t`) hoặc duyệt file (`Ctrl+O`), TUI chuyển sang `ModeInput`: toàn bộ phím chữ/số đi thẳng vào ô nhập (không kích hoạt phím tắt điều hướng). Nhấn `Enter` để xác nhận hoặc `Esc` để hủy và quay về chế độ điều hướng bình thường.

#### Phím tắt theo từng Tab

- **Tab `[1]` Tổng quan (Trends)**:
  - `w` / `m` / `y`: Chuyển cửa sổ phân tích **Tuần (WoW)** / **Tháng (MoM)** / **Năm (YoY)**.
  - `v`: Đổi chuỗi biểu đồ giữa **Số lượng Job** và **Lương trung bình**.
  - `s`: Xoay vòng xếp hạng kỹ năng (**Phổ biến** / **Nóng nhất** / **Giảm nhiệt**).
  - `↑`/`↓` chọn kỹ năng + `Enter`: Nhảy thẳng sang Tab `[2]` và lọc danh sách job theo kỹ năng đó.

- **Tab `[2]` Khám phá Job (Job Explorer + Detail Modal)**:
  - `/`: Nhập từ khóa tìm kiếm (`q`).
  - `f`: Bật/tắt thanh bộ lọc (`City`, `Role`, `Level`, `WorkMode`, `Source`, `Skill`, `Posted`, `MinSal`); dùng `←`/`→` chọn mục lọc và `Space` để xoay giá trị hoặc mở ô nhập.
  - `o`: Xoay vòng sắp xếp (`last_seen_at` / `posted_at_desc` / `salary_desc`).
  - `c`: Xóa toàn bộ bộ lọc.
  - `n`/`PgDn` và `p`/`PgUp`: Sang trang sau / trang trước.
  - `Enter`: Mở **Job Detail Modal** (`↑`/`↓` cuộn nội dung; `x` hoặc `1`–`9` mở link tin gốc; `y` sao chép/hiển thị URL; `Esc`/`q` đóng modal).

- **Tab `[3]` Đối chiếu CV (CV Matching)**:
  - `e` hoặc `/`: Nhập đường dẫn file CV thủ công (`.pdf` / `.docx`, tối đa 5 MB).
  - `Ctrl+O`: Mở **File Picker** duyệt thư mục và chọn file `.pdf`/`.docx` trực tiếp trong terminal (`Esc` để hủy).
  - `g`: Xoay vòng danh sách file CV gợi ý gần đây tìm thấy trong `.`, `~/Downloads`, `~/Documents`.
  - `f`: Bật/tắt thanh bộ lọc (`Posted`, `City`, `WorkMode`, `Level`, `Role`, `Source`, `MinSal`), dùng `←`/`→` & `Space` chỉnh giá trị.
  - `Ctrl+R`: Chạy AI đối chiếu CV (`POST /api/cv/match`).
  - `↑`/`↓`: Chọn job trong Top 10 kết quả; `PgUp`/`PgDn`: Cuộn pane chi tiết lý do khớp, `skill_gaps`, `cv_suggestions`.
  - `x` / `1`–`9` và `y`: Mở hoặc sao chép link gốc của job đang chọn.

- **Tab `[4]` Vận hành (Ops Control Center)**:
  - **Card tiến độ trực tiếp**: Hiển thị badge trạng thái (`Stage`), thanh tiến trình (`%`), số lượng hoàn thành / tổng / còn lại, `Elapsed`, tốc độ (`tin/phút`), `ETA`, `Active Workers`, nguồn đang crawl / lịch crawl kế tiếp và hạn mức `LLM Budget`.
  - `t`: Mở ô nhập `ADMIN_TOKEN` vào RAM (hiển thị dạng ẩn `•`, không ghi đĩa; nhập rỗng + `Enter` để xóa token).
  - `Tab` / `←` / `→`: Chuyển focus giữa danh sách **Nguồn crawl** và bảng **Crawl Runs / Workers / LLM Usage**.
  - `Space`: Bật/tắt nguồn crawl đang chọn (`PATCH /api/sources`).
  - `c`: Kích hoạt crawl riêng nguồn đang chọn (`POST /api/crawl/trigger`).
  - `C`: Kích hoạt crawl **tất cả** nguồn đang bật (mở modal xác nhận `y`/`Enter` hoặc `n`/`Esc`).
  - `R`: Đưa toàn bộ tin `dead` về `pending` để pipeline xử lý lại (`POST /api/pipeline/retry-dead`).
  - `u`: Xoay vòng 3 chế độ bảng bên phải: **Crawl Runs** (kèm cột `Dur`) → **Workers đang chạy** → **LLM Usage**.
  - `a`: Bật/tắt chế độ tự động cập nhật **Auto-poll 3s**.
  - `Enter` (khi đang xem bảng Crawl Runs): Mở modal xem đầy đủ chi tiết & `error_summary` của lần chạy crawl đang chọn.

---

## 7. Hướng dẫn CLI (`jml`)

Binary `jml` hỗ trợ 5 subcommands:

```bash
jml <serve|tui|crawl|reprocess|migrate> [args]
```

| Lệnh | Mô tả & Tham số |
| :--- | :--- |
| `jml serve` | Khởi động HTTP API, phục vụ Web Dashboard SPA, chạy nền worker pool (`pipeline`) và bộ lập lịch `scheduler` |
| `jml tui [--api URL] [--token TOKEN]` | Khởi động Terminal UI (Bubble Tea) kết nối tới `JML_API_URL` (mặc định `http://127.0.0.1:<PORT>`) |
| `jml crawl [--source s1,s2] [--max-pages N]` | Chạy crawl một lần (mặc định tất cả nguồn đang bật; `--max-pages` mặc định `50`) |
| `jml reprocess [--since RFC3339] [--dead-only]` | Reset trạng thái các `job_postings` (có `last_seen_at >= --since` nếu truyền; hoặc chỉ tin `dead`/`failed` khi truyền `--dead-only`) về `pending` để trích xuất/dedup lại |
| `jml migrate <up\|down\|status>` | Thực thi hoặc kiểm tra trạng thái database migrations (`goose`) |

Ví dụ qua Docker Compose:

```bash
docker compose exec app jml migrate status
docker compose exec app jml crawl --source vietnamworks,topdev --max-pages 5
docker compose exec app jml reprocess --since 2026-01-01T00:00:00Z
```

---

## 8. Bảo mật & Vận hành

- **Backup & Khôi phục dữ liệu (`pg_dump`)**:
  Toàn bộ dữ liệu thô (`raw_payload`) và dữ liệu chuẩn hóa lưu trong PostgreSQL volume `pgdata`. Hãy backup định kỳ:
  ```bash
  docker compose exec -T db sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom' > "backup-jml-$(date +%F).dump"
  ```
- **Fail-closed `ADMIN_TOKEN`**:
  Mọi route quản trị (`/api/crawl/*`, `/api/pipeline/*`, `/api/sources`) được bảo vệ bởi `ADMINTokenMiddleware` (so sánh bằng `subtle.ConstantTimeCompare`). Nếu `ADMIN_TOKEN` chưa được cấu hình (rỗng), server chủ động từ chối toàn bộ request quản trị với mã `503 Service Unavailable`.
- **HTTP Security Headers & CSRF Protection**:
  - Toàn bộ HTTP response đều gắn `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Permissions-Policy: camera=(), microphone=(), geolocation=()`, `Content-Security-Policy` chặt chẽ và `Cache-Control: no-store` cho mọi endpoint `/api/*`.
  - Middleware CSRF kiểm tra `Sec-Fetch-Site` và `Origin` đối với các request thay đổi trạng thái (`POST`, `PATCH`, `PUT`, `DELETE`) từ trình duyệt, đồng thời vẫn cho phép non-browser CLI/TUI không gửi header trình duyệt.
- **SSRF & DNS-Rebinding Protection**:
  HTTP client của crawler sử dụng custom `DialContext` để phân giải DNS trước khi mở socket TCP và chặn kết nối tới toàn bộ dải IP loopback (`127.0.0.0/8`, `::1`), private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), link-local/metadata (`169.254.0.0/16`, `fe80::/10`), CGNAT (`100.64.0.0/10`) và reserved ranges; kết hợp allowlist domain theo từng sàn, giới hạn `≤ 3` redirect cùng host và giới hạn kích thước response body.
- **Giới hạn CV & Quyền riêng tư dữ liệu**:
  - Upload CV giới hạn tối đa **5 MB** (`http.MaxBytesReader`), rate limit và giới hạn đồng thời ở API, xác thực magic bytes (`%PDF` / `PK`), giới hạn giải nén XML của DOCX, chạy `pdftotext` với timeout `20s`, xóa file tạm ngay trong `defer` và **tuyệt đối không lưu file hay nội dung CV vào DB**.
  - API **không trả nguyên văn nội dung JD gốc**; các liên kết ngoài trên Web/TUI chỉ chấp nhận scheme `http:` và `https:`.
- **Container Hardening**:
  Container `app` chạy với non-root user (`jml`), `cap_drop: [ALL]`, `no-new-privileges:true`, `pids_limit: 256`, `tmpfs` `/tmp` (`noexec,nosuid`), và không copy `.env` vào Docker image.

---

## Tài liệu tham chiếu

- [`AGENTS.md`](./AGENTS.md) — Sổ tay quy tắc & ràng buộc kiến trúc.
- [`document/business-requirements.md`](./document/business-requirements.md) — Yêu cầu nghiệp vụ đã chốt.
- [`document/technical-design.md`](./document/technical-design.md) — Thiết kế kỹ thuật, schema DB, pipeline & API contract.
- [`document/implementation-plan.md`](./document/implementation-plan.md) — Kế hoạch triển khai theo từng Phase.
- [`document/tracking.md`](./document/tracking.md) — Nhật ký theo dõi tiến độ.
