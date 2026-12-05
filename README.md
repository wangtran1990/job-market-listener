# Vietnam IT Job Market Listener

> **Trạng thái**: Phase 4 implement xong, Phase 5 verify xong. Sẵn sàng chạy bằng Docker Compose.

Hệ thống thu thập, chuẩn hóa và phân tích thị trường việc làm IT tại Việt Nam phục vụ nhu cầu cá nhân (không repost nguyên văn JD, không thương mại hóa). Dữ liệu được thu thập từ 4 nguồn: **VietnamWorks**, **TopDev**, **TopCV (mảng IT)** và **ITViec**.

## Tính năng chính

- **Crawl tự động 2 lần/ngày**: HTTP/API-first kết hợp `go-rod` + `stealth` fallback khi gặp anti-bot, lưu trữ dữ liệu thô (raw data lake) lâu dài để dễ tái xử lý.
- **Trích xuất Metrics bằng AI/LLM**: Tích hợp chuẩn OpenAI-compatible API (OpenRouter hoặc provider tương thích) để trích xuất role, level, skills, mức lương quy đổi VND, địa điểm, work mode, số năm kinh nghiệm, ngoại ngữ, domain.
- **Khử trùng lặp 3 tầng**:
  1. Tầng 1 (Cùng sàn): Khớp `(source, source_job_id)` / `url_norm`.
  2. Tầng 2 (Xuyên sàn): Candidate blocking theo công ty, địa điểm, cửa sổ thời gian và độ tương đồng tiêu đề/vector.
  3. Tầng 3 (AI/LLM): LLM adjudication kèm confidence score.
- **Dashboard Xu hướng (Trending)**: Theo dõi biến động nhu cầu và mức lương theo Tuần (WoW), Tháng (MoM), Năm (YoY).
- **Job Explorer**: Tra cứu, lọc đa tiêu chí trên tập `canonical_jobs` và truy cập link tin tuyển dụng gốc.
- **CV Matching tức thời (Mức nâng cao)**: Upload CV (PDF/DOCX), lọc theo thời gian đăng (7/14/30 ngày) và các tiêu chí cá nhân để nhận Top job phù hợp kèm `match_score`, lý do khớp, **skill gap** và **gợi ý cải thiện CV**.
- **Ops Panel**: Theo dõi lịch sử crawl, trạng thái hàng đợi xử lý, ngân sách token LLM, bật/tắt nguồn và retry job lỗi.

## Tech Stack

- **Backend**: Go 1.27.4 (`net/http`, `pgx/v5`, `pgvector-go`, `goose`, `go-rod`), 1 binary `jml`.
- **Database**: PostgreSQL 18 + `pgvector 0.8.7` + `pg_trgm`.
- **Frontend**: React 19 + Vite 8 + TypeScript 7 + TanStack Query 5 + React Router 8 (`react-router`) + Recharts 3.
- **Triển khai**: Docker Compose 2 container (`db` `pgvector/pgvector:pg18-trixie`, `app` `debian:trixie-slim`).

## Cấu trúc thư mục

```text
job-market-listener/
├── AGENTS.md                  # Quy tắc vận hành & ràng buộc kỹ thuật cho Agent
├── README.md                  # Tài liệu tổng quan dự án
├── docker-compose.yml         # Orchestration 2 container (db + app)
├── .env.example               # Mẫu biến môi trường
├── document/                  # Tài liệu nghiệp vụ, thiết kế kỹ thuật & tracking
├── backend/                   # Mã nguồn Go (API, crawl, pipeline, store, migrations)
└── frontend/                  # Mã nguồn React/TS (SPA)
```

## Biến môi trường (`.env`)

Theo `document/technical-design.md` §7.1, tạo `.env` từ `.env.example` và điền đầy đủ:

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
ADMIN_TOKEN=replace_with_random_admin_token
```

| Biến | Ý nghĩa |
|------|---------|
| `DATABASE_URL` | Chuỗi kết nối PostgreSQL |
| `POSTGRES_USER/PASSWORD/DB` | Thông tin xác thực DB trong container |
| `LLM_BASE_URL` | Endpoint OpenAI-compatible (mặc định OpenRouter) |
| `LLM_API_KEY` | API key LLM |
| `LLM_MODEL_EXTRACT` | Model trích xuất metrics |
| `LLM_MODEL_MATCH` | Model CV matching |
| `EMBEDDING_MODEL` | Model embedding |
| `EMBEDDING_DIMS` | Kích thước vector (mặc định `1536`) |
| `LLM_DAILY_TOKEN_BUDGET` | Ngân sách token LLM/ngày |
| `USD_TO_VND_RATE` | Tỷ giá quy đổi lương sang VND |
| `CRAWL_SCHEDULE` | Lịch crawl cron (mặc định `0 7,19 * * *`) |
| `CRAWL_JITTER_MINUTES` | Jitter giữa các lần crawl (mặc định `20`) |
| `PORT` | Cổng HTTP app (mặc định `8080`) |
| `ADMIN_TOKEN` | Token bảo vệ endpoint Ops (rỗng = tắt auth ở dev) |

## Quick start

```bash
# 1. Sao chép mẫu env và điền thông tin (không commit .env)
cp .env.example .env
# edit .env: điền LLM_API_KEY, ADMIN_TOKEN, ...

# 2. Khởi động db + app
docker compose up -d --build

# 3. Chạy migration
jml migrate up

# 4. Mở ứng dụng
open http://127.0.0.1:8080
```

## CLI

`jml` là binary duy nhất, hỗ trợ các lệnh:

- `jml serve` — khởi động HTTP API + phục vụ SPA.
- `jml crawl [--source]` — chạy crawl một lần (tùy chọn lọc nguồn).
- `jml reprocess [--since]` — tái xử lý dữ liệu thô từ thời điểm `--since`.
- `jml migrate up|down|status` — quản lý migration cơ sở dữ liệu.

## Phát triển cục bộ (dev local)

Host không cài Go → chạy kiểm thử qua container:

```bash
# Backend integration test (vào container app)
GOTOOLCHAIN=local go test ./...
JML_TEST_DATABASE_URL=postgres://... go test ./...

# Frontend (trong thư mục frontend/)
npm run dev        # chạy dev server
npm run typecheck  # kiểm tra kiểu TypeScript
npm run build      # build SPA_static
```

## Vận hành

- **Backup**: `pg_dump` database PostgreSQL định kỳ (dữ liệu raw data lake lưu trong volume DB).
- **Bảo mật**: Đổi `ADMIN_TOKEN` trước khi đưa vào dùng thực. **Không expose port `8080`/`5432` ra Internet** — chỉ bind `127.0.0.1`.
- **Phạm vi**: Hệ thống chỉ phục vụ mục đích sử dụng cá nhân, không repost JD nguyên văn, không thương mại hóa. Không lưu file/nội dung CV vào DB.

## Tài liệu liên quan

- [`AGENTS.md`](./AGENTS.md) — Sổ tay quy tắc & ràng buộc kiến trúc.
- [`document/business-requirements.md`](./document/business-requirements.md) — Yêu cầu nghiệp vụ.
- [`document/technical-design.md`](./document/technical-design.md) — Thiết kế kỹ thuật chi tiết.
- [`document/tracking.md`](./document/tracking.md) — Nhật ký tiến độ thực hiện.
- [`document/implementation-plan.md`](./document/implementation-plan.md) — Kế hoạch triển khai.
