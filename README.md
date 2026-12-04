# Vietnam IT Job Market Listener

Hệ thống thu thập, chuẩn hóa và phân tích thị trường việc làm IT tại Việt Nam phục vụ nhu cầu cá nhân (không repost nguyên văn JD, không thương mại hóa). Dữ liệu được thu thập từ 4 nguồn: **VietnamWorks**, **TopDev**, **TopCV (mảng IT)** và **ITViec**.

> **Trạng thái dự án**: Đang trong giai đoạn hoàn thiện thiết kế và chuẩn bị lập kế hoạch triển khai. Hướng dẫn cài đặt & vận hành chi tiết sẽ được bổ sung sau khi hoàn thành Phase 4.

## Tính năng chính
- **Thu thập tự động 2 lần/ngày**: Hỗ trợ HTTP/API-first kết hợp `go-rod` + `stealth` fallback khi gặp anti-bot, lưu trữ dữ liệu thô (raw data lake) lâu dài để dễ tái xử lý.
- **Trích xuất Metrics bằng AI/LLM**: Tích hợp chuẩn OpenAI-compatible API (OpenRouter hoặc provider tương thích) để trích xuất role, level, skills, mức lương quy đổi VND, địa điểm, work mode, số năm kinh nghiệm, ngoại ngữ, domain.
- **Khử trùng lặp 3 tầng**:
  1. Tầng 1 (Cùng sàn): Khớp `(source, source_job_id)` / `url_norm`.
  2. Tầng 2 (Xuyên sàn): Candidate blocking theo công ty, địa điểm, cửa sổ thời gian và độ tương đồng tiêu đề/vector.
  3. Tầng 3 (AI/LLM): LLM adjudication kèm confidence score.
- **Dashboard Xu hướng (Trending)**: Theo dõi biến động nhu cầu và mức lương theo Tuần (WoW), Tháng (MoM), Năm (YoY).
- **Job Explorer**: Tra cứu, lọc đa tiêu chí trên tập `canonical_jobs` và truy cập link tin tuyển dụng gốc.
- **CV Matching tức thời (Mức nâng cao)**: Upload CV (PDF/DOCX), lọc theo thời gian đăng (7/14/30 ngày) và các tiêu chí cá nhân để nhận Top job phù hợp kèm `match_score`, lý do khớp, **skill gap** và **gợi ý cải thiện CV**.
- **Ops Panel**: Theo dõi lịch sử crawl, trạng thái hàng đợi xử lý, ngân sách token LLM, bật/tắt nguồn và retry job lỗi.

## Tech Stack & Cấu trúc thư mục
- **Backend**: Go 1.27 (`net/http`, `pgx/v5`, `pgvector-go`, `goose`, `go-rod`), 1 binary `jml`.
- **Database**: PostgreSQL 18 + `pgvector 0.8.7` + `pg_trgm`.
- **Frontend**: React 19 + Vite 8 + TypeScript 7 + TanStack Query 5 + React Router 8 (`react-router`) + Recharts 3 (Node.js 26 LTS).
- **Triển khai**: Docker Compose (2 containers: `db` `pgvector/pgvector:pg18-trixie` và `app` `debian:trixie-slim`).

```text
job-market-listener/
├── AGENTS.md                  # Quy tắc vận hành & ràng buộc kỹ thuật cho Agent
├── README.md                  # Tài liệu tổng quan dự án
├── docker-compose.yml         # (Sẽ bổ sung ở Phase 4)
├── .env.example               # (Sẽ bổ sung ở Phase 4)
├── document/                  # Tài liệu nghiệp vụ, thiết kế kỹ thuật & tracking
├── backend/                   # (Sẽ triển khai ở Phase 4)
└── frontend/                  # (Sẽ triển khai ở Phase 4)
```

## Biến môi trường chính (`.env`) & Định hướng Docker Compose
Hệ thống sẽ chạy bằng `docker compose up -d` với các nhóm biến môi trường chính:
- **Database**: `DATABASE_URL`
- **AI / LLM**: `LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL_EXTRACT`, `LLM_MODEL_MATCH`, `EMBEDDING_MODEL`, `EMBEDDING_DIMS`, `LLM_DAILY_TOKEN_BUDGET`
- **Vận hành & Bảo mật**: `USD_TO_VND_RATE`, `CRAWL_SCHEDULE`, `CRAWL_JITTER_MINUTES`, `PORT`, `ADMIN_TOKEN`

## Tài liệu liên quan
- [`AGENTS.md`](./AGENTS.md) — Sổ tay quy tắc & ràng buộc kiến trúc.
- [`document/business-requirements.md`](./document/business-requirements.md) — Yêu cầu nghiệp vụ.
- [`document/technical-design.md`](./document/technical-design.md) — Thiết kế kỹ thuật chi tiết.
- [`document/tracking.md`](./document/tracking.md) — Nhật ký tiến độ thực hiện.
