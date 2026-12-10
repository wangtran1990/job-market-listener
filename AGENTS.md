# AGENTS.md — Sổ tay vận hành Agent (Vietnam IT Job Market Listener)

## 1. Quy tắc Orchestration & Workflow
- **Ủy quyền thực thi**: Orchestrator không tự thực hiện thao tác code, tạo/sửa file hay chạy git; mọi tác vụ phân tích, thiết kế, lập kế hoạch, lập trình, review và kiểm thử đều phải ủy quyền cho specialist agent phù hợp (`@architect`, `@db-reviewer`, `@planner`, `@go-specialist`, `@ts-specialist`, `@designer`, `@fixer`, `@reviewer`, `@debugger`).
- **Kiểm tra & Đánh dấu**: Orchestrator chỉ trực tiếp đánh dấu hoàn thành (`[x]`) trong `document/tracking.md` sau khi đã kiểm tra (verify) sản phẩm đầu ra của từng bước.
- **Lưu vết quyết định**: Mọi yêu cầu và quyết định kỹ thuật đã chốt phải được ghi nhận đầy đủ vào thư mục `document/` (`business-requirements.md`, `technical-design.md`, `implementation-plan.md`, `tracking.md`).
- **Quy tắc Git Commit**: Sau mỗi Phase, khi Orchestrator đã verify và đánh dấu hoàn thành toàn bộ các bước của Phase đó, ủy quyền agent thực hiện đúng 1 git commit tại repo `job-market-listener/`.

## 2. Ràng buộc Kỹ thuật & Kiến trúc (trích từ `document/technical-design.md`)
- **Stack công nghệ**:
  - Backend & TUI: Go 1.27 (`net/http` ServeMux, `pgx/v5`, `pgvector-go`, `goose` embed migrations, `go-rod` + `go-rod/stealth` lazy fallback, `golang.org/x/time/rate`, `log/slog`, custom OpenAI-compatible HTTP client, và Bubble Tea `charmbracelet/bubbletea`, `bubbles`, `lipgloss` cho Terminal UI `jml tui`).
  - Frontend: React 19 + Vite 8 + TypeScript 7 + TanStack Query 5 + React Router 8 (`react-router`) + Recharts 3 (build static và phục vụ từ Go).
  - Database: PostgreSQL 18 (`pgvector 0.8.7`, `pg_trgm`).
- **Mô hình triển khai**:
  - 1 binary Go duy nhất `jml` (`serve | tui | crawl | reprocess | migrate`).
  - 2 Docker containers: `db` (`pgvector/pgvector:pg18-trixie`) và `app` (builder `node:26-trixie-slim` + `golang:1.27-trixie`, runtime `debian:trixie-slim` kèm `chromium`, `poppler-utils`).
- **Dependency Rules**:
  - `internal/store` và `internal/llm` là **leaf packages** (không import ngược các package nghiệp vụ khác).
  - Chỉ định nghĩa duy nhất interface `crawler.Source` cho các adapter nguồn dữ liệu; không tạo interface dư thừa.
- **Database & Migration Safety**:
  - Giữ đúng 6 bảng cốt lõi: `crawl_runs`, `source_configs`, `canonical_jobs`, `job_postings`, `dedup_decisions`, `llm_usage`.
  - Mọi migration phải đặt `SET lock_timeout = '3s';`, dùng `CREATE INDEX CONCURRENTLY` cho index bổ sung sau khởi tạo, và tuân thủ nguyên tắc **expand/contract**.
- **Bảo mật & Quyền riêng tư**:
  - Hệ thống chỉ phục vụ mục đích cá nhân; **không trả nguyên văn JD** qua API.
  - **Không lưu file hoặc nội dung CV** vào DB (upload giới hạn ≤ 5MB qua `http.MaxBytesReader`, kiểm tra magic bytes `%PDF`/`PK`, xóa file tạm ngay trong `defer`).
  - Không để lộ credentials, token, API key trong source code, log hoặc tài liệu.
  - Cấu hình `BIND_ADDR` mặc định `127.0.0.1` cục bộ (đặt `0.0.0.0` trong container Docker kết hợp ánh xạ cổng host `127.0.0.1:8080:8080`), bảo vệ các endpoint quản trị (`/api/crawl/*`, `/api/pipeline/*`, `/api/sources`) bằng `ADMIN_TOKEN` (fail-closed `503` khi chưa cấu hình).
- **Nguyên tắc YAGNI**:
  - Không thêm message broker/queue riêng, OCR cho CV ảnh, lưu lịch sử nhiều phiên bản CV, multi-user auth/RBAC, OpenAPI codegen, materialized view hay transitive canonical merge khi chưa thực sự cần thiết.

## 3. Tài liệu tham chiếu
- `document/business-requirements.md` — Yêu cầu nghiệp vụ đã chốt.
- `document/technical-design.md` — Thiết kế kiến trúc, database schema, pipeline và API contract.
- `document/tracking.md` — Nhật ký theo dõi tiến độ từng Phase và từng Step.
