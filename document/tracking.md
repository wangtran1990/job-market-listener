# Tracking Log — Vietnam IT Job Market Listener

## Quy tắc vận hành (Workflow Rules)
- Orchestrator điều phối toàn bộ quy trình và **ủy quyền (delegate)** mọi tác vụ thực thi, kiểm tra cho các specialist agent phù hợp.
- Mỗi bước chỉ được đánh dấu hoàn thành (`[x]`) sau khi Orchestrator đã kiểm tra (verify) sản phẩm đầu ra đạt yêu cầu.
- Sau mỗi Phase, khi Orchestrator đã kiểm tra (verify) và đánh dấu hoàn thành, ủy quyền agent thực hiện 1 git commit tại repo `job-market-listener/`.

## Tổng quan các Phase
- [x] Phase 1: Làm rõ & chốt Business Requirements
- [x] Phase 2: Thảo luận & chốt Kiến trúc / Kỹ thuật (Technical Design)
- [x] Phase 3: Lập kế hoạch triển khai chi tiết (Implementation Plan)
- [ ] Phase 4: Implement & Verify từng module
- [ ] Phase 5: Kiểm thử tích hợp, Review & Nghiệm thu

## Nhật ký hành động (Step-by-step Action Log)

| Step | Phase | Hành động | Agent thực hiện | Sản phẩm (Artifacts) | Trạng thái |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 1 | Phase 1 | Chốt quy tắc làm việc & trao đổi làm rõ Business Requirements với user | Orchestrator + User | Hội thoại chốt yêu cầu | `[x]` Done |
| 2 | Phase 1 | Tạo tài liệu Business Requirements và khởi tạo Tracking Log | `@fixer` | `document/business-requirements.md`, `document/tracking.md` | `[x]` Done |
| 3 | Phase 1 | Di chuyển project vào `job-market-listener/`, khởi tạo Git local và cập nhật quy tắc commit | `@fixer` | `job-market-listener/`, `.git/`, `document/tracking.md` | `[x]` Done |
| 4 | Phase 2 | Thảo luận kỹ thuật với user; thiết kế kiến trúc hệ thống và schema PostgreSQL + pgvector | `@architect`, `@db-reviewer` | Kiến trúc Go/React/Docker & SQL DDL | `[x]` Done |
| 5 | Phase 2 | Tổng hợp tài liệu Technical Design và cập nhật Tracking Log | `@fixer` | `document/technical-design.md`, `document/tracking.md` | `[x]` Done |
| 6 | Phase 2 | Tạo `AGENTS.md` và `README.md` ghi lại thông tin & quy tắc dự án | `@fixer` | `AGENTS.md`, `README.md`, `document/tracking.md` | `[x]` Done |
| 7 | Phase 2 | Tra cứu phiên bản stable mới nhất và cập nhật đồng bộ tài liệu kỹ thuật | `@librarian`, `@fixer` | `document/technical-design.md`, `AGENTS.md`, `README.md`, `document/tracking.md` | `[x]` Done |
| 8 | Phase 3 | Lập kế hoạch triển khai chi tiết (M1–M6 & Phase 5) kèm verification gates | `@planner` | Kế hoạch triển khai chi tiết | `[x]` Done |
| 9 | Phase 3 | Ghi `document/implementation-plan.md` và cập nhật Tracking Log | `@fixer` | `document/implementation-plan.md`, `document/tracking.md` | `[x]` Done |
| 10 | Phase 4 | M1: Khởi tạo khung Backend Go, Frontend React/TS, API Contract, Migration 00001 và Docker skeleton | `@go-specialist`, `@ts-specialist`, `@fixer` | `backend/`, `frontend/`, `Dockerfile`, `docker-compose.yml`, `.env.example` | `[x]` Done |
| 11 | Phase 4 | M2: Verify integration tests store/llm/config/crawler thật trên PostgreSQL 18 container | `@fixer` | `backend/internal/store/store_integration_test.go`, `backend/internal/llm/...` | `[x]` Done |
| 12 | Phase 4 | M3: Implement 4 crawler adapters + scheduler (Lane B) | `@go-specialist` | `backend/internal/crawler/{vietnamworks,topdev,topcv,itviec}`, `backend/internal/scheduler` | `[x]` Done |
| 13 | Phase 4 | M4: Core Pipeline, Dedup 3 tầng, Analytics & CV Matching | `@go-specialist` | `backend/internal/dedup/`, `backend/internal/pipeline/`, `backend/internal/analytics/`, `backend/internal/cv/` | `[x]` Done |
| 14 | Phase 4 | M5: HTTP API handlers, CLI binary wiring, SPA embed, api_test | `@go-specialist` | `backend/internal/api/`, `backend/cmd/jml/main.go` | `[x]` Done |
| 15 | Phase 4 | M6: Frontend Dashboard 4 màn hình (Dashboard, JobExplorer, CVMatch, Ops) | `@ts-specialist`, `@designer` | `frontend/src/pages/`, `frontend/src/components/`, `frontend/src/router.tsx` | `[x]` Done |
