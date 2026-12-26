# Tracking Log — Vietnam IT Job Market Listener

## Quy tắc vận hành (Workflow Rules)
- Orchestrator điều phối toàn bộ quy trình và **ủy quyền (delegate)** mọi tác vụ thực thi, kiểm tra cho các specialist agent phù hợp.
- Mỗi bước chỉ được đánh dấu hoàn thành (`[x]`) sau khi Orchestrator đã kiểm tra (verify) sản phẩm đầu ra đạt yêu cầu.
- Sau mỗi Phase, khi Orchestrator đã kiểm tra (verify) và đánh dấu hoàn thành, ủy quyền agent thực hiện 1 git commit tại repo `job-market-listener/`.

## Tổng quan các Phase
- [x] Phase 1: Làm rõ & chốt Business Requirements
- [x] Phase 2: Thảo luận & chốt Kiến trúc / Kỹ thuật (Technical Design)
- [x] Phase 3: Lập kế hoạch triển khai chi tiết (Implementation Plan)
- [x] Phase 4: Implement & Verify từng module
- [x] Phase 5: Kiểm thử tích hợp, Review & Nghiệm thu
- [x] Phase 6: Hardening, Test Coverage & E2E Crawl (P1–P4e & G1–G4 Sweep)
- [x] Phase 7: Refactor Cấu trúc, Hiệu năng, Chống Race Condition & Tối ưu DB
- [x] Phase 8: Audit & Vá Lỗi An Ninh Bảo Mật Toàn Diện
- [x] Phase 9: Xây dựng Bubble Tea TUI, Kiểm định, Khởi chạy Service & Hướng dẫn
- [x] Phase 10: Sửa lỗi thực tế (Embedding 1536 dims, API null slices/Web crashes, gỡ bỏ TopCV & sửa triệt để Bubble Tea TUI)
- [x] Phase 11: Tối ưu giao diện Ops với tiến độ chi tiết thời gian thực (Web + TUI + Backend Telemetry)
- [x] Phase 12: Triển khai Free-Tier Low-Storage & Cờ tính năng CV Matching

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
| 16 | Phase 5 | P5.1 Integration Test on Docker (build db/app, migrate up/down/up, healthz, crawl 4 sources, extraction_status counts, restart persistence) | `@fixer` | Verified: db+app multi-stage build, migrate up/down/up idempotent, healthz 200, ports bound 127.0.0.1 only, crawl_runs 4 rows valid statuses, extraction_status counts, restart persistence | `[x]` Done |
| 17 | Phase 5 | P5.2 Reviewer (C1/C2): Critical findings fixed by @go-specialist/@ts-specialist, re-verified `typecheck`+`build`+`go test` all pass | `@fixer` | Review findings resolved, backend+frontend verification green | `[x]` Done |
| 18 | Phase 5 | P5.3 db-reviewer: 2 FAIL fixes applied (@fixer fix-5), re-verified gofmt/vet/build clean | `@fixer` | DB findings resolved, gofmt/vet/build clean | `[x]` Done |
| 19 | Phase 5 | P5.4 README: `README.md` rewritten with full quick start/env/CLI/ops | `@fixer` | `README.md` hoàn chỉnh | `[x]` Done |
| 20 | Phase 5 | P5.5 Acceptance: đối chiếu `business-requirements.md` §2–§7 với bằng chứng P5.1 | `@fixer` | Nghiệm thu hoàn tất | `[x]` Done |
| 21 | Phase 6 (Hardening P1) | Security remediation: admin fail-closed 503, DOCX 10MB/200k caps, 2× LimitReader (crawler 10MB, llm 8MB), frontend form field `file`→`cv` | `@oracle` audit + `@fixer` | `middleware.go:21`, `cv/parser.go`, `crawler.go:303`, `llm/client.go:109`, `client.ts:184`; verify: gofmt clean, vet clean, build ok, tests pass (api/cv/crawler/llm) | `[x]` Done |
| 22 | Phase 6 (Hardening P2) | SSRF host-check tập trung + redirect ≤3 hop cùng host; per-source crawl-run counts; xóa dead code đã kiểm chứng (ClaimPendingDedup, `var _ = time.Second`, WithBrowser); sửa `.gitignore` bare `jml` → `/jml` (đang nuốt cả `backend/cmd/jml/`) | `@fixer` | `crawler.go` ResolveURL+CheckRedirect, 4 adapters, `main.go:342-358`, verify: gofmt/vet/build sạch, full `go test ./...` pass | `[x]` Done |
| 23 | Phase 6 (Tests P3+P3b) | Nâng cover 41.5%→74.7% (store 82.9% codec thật, pipeline 86.6%, crawler 86.9%, api 86.6%); sửa 3 bug prod (vector scan `*pgvector.Vector`, `ARRAY[$2::TEXT]`, runSource named return + NULL-aware); gate G3 conditional pass | `@fixer` + `@oracle` G3 | 5 file test mới + `canonical.go`, `crawler.go`; verify: gofmt/vet sạch, full tests pass (orchestrator độc lập) | `[x]` Done |
| 24 | Phase 6 (E2E P4+P4c) | E2E data thật: flag `--max-pages`, browser fallback wiring, topdev selector khớp markup live → 12 jobs thật vào DB ephemeral (0 LLM call, đã dọn); itviec bị Cloudflare Turnstile chặn (ghi nhận, chưa xử lý được) | `@fixer` | `main.go`, `crawler.go`, topdev (go/test/fixture); verify: gofmt/vet sạch, crawler tests pass, evidence psql | `[x]` Done |
| 25 | Phase 6 (E2E P4d itviec) | Chặn Cloudflare chỉ tạm thời (curl lại 200/536KB); cập nhật itviec selector khớp markup live + parsePostedAt (relative→absolute) → 58 jobs thật, 10 posted trong 6h, 0 LLM, 14s, đã dọn | `@fixer` | `itviec.go`, test, fixture; verify: gofmt/vet sạch, itviec 4/4 pass, evidence psql | `[x]` Done |
| 26 | Phase 6 (E2E P4e vnworks/topcv) | vietnamworks parse từ `__NEXT_DATA__` JSON → 72 jobs thật (0 LLM, 23s, đã dọn); topcv bị Cloudflare 403 (dừng, không sửa); gate G4 theo `verification-gates.md` (file gate mới) | `@fixer` | `vietnamworks.go`, test, 2 fixture; verify: gofmt/vet/build sạch, crawler tests pass | `[x]` Done |
| 27 | Gate re-check sweep | Chạy lại toàn bộ G1–G4 sau P4e: gofmt/vet/build sạch, full tests pass (store 82.9% qua DB ephemeral), tổng cover 74.4%, 0 migration/0 dep mới, không secret, tree sạch, không container thừa | Orchestrator | coverage.gate sweep, static scan | `[x]` Done |
| 28 | Phase 7 | Cập nhật đồng bộ tài liệu dự án (`business-requirements.md`, `technical-design.md`, `implementation-plan.md`, `AGENTS.md`, `tracking.md`) | `@fixer` | `document/*.md`, `AGENTS.md` | `[x]` Done |
| 29 | Phase 7 | Refactor Backend (`internal/runner/`, dọn interface thừa), thêm migrations `00002` (`claimed_at`) & `00003` (`COALESCE(posted_at, first_seen_at)` CONCURRENTLY), tối ưu CTE `MatchCandidates`, async `POST /api/crawl/trigger` (`202`/`409`), `min_salary` & `work_mode` ratios | `@go-specialist` | `backend/internal/runner/`, `backend/migrations/0000{2,3}_*.sql`, `backend/internal/{store,pipeline,analytics,api}/`; verify: gofmt/vet/build/test -race 15/15 PASS, 1 interface `crawler.Source`, leaf `store`/`llm` | `[x]` Done |
| 30 | Phase 7 | Refactor Frontend sang cấu trúc feature-based (`app/`, `api/`, `components/{layout,ui}/`, `features/{dashboard,jobs,cv-match,ops}/`) & đồng bộ API contract mới | `@ts-specialist` | `frontend/src/{app,api,components,features,utils}/`; verify: `tsc --noEmit` & `vite build` PASS | `[x]` Done |
| 31 | Phase 8 | Hardening bảo mật toàn diện: HTTP security headers, CSRF (`Origin`/`Sec-Fetch-Site`), SSRF DNS-rebinding `DialContext`, CV parser hardening, Frontend `http:`/`https:` URL allowlist, Docker hardening (`BIND_ADDR`, non-root, `cap_drop`) | `@go-specialist`, `@ts-specialist`, `@fixer` | `backend/internal/{api,crawler,cv,config}/`, `frontend/src/`, `Dockerfile`, `docker-compose.yml`, `.env.example`; verify: `go test -race` 14/14 + security tests pass, `tsc`/`vite build` pass | `[x]` Done |
| 32 | Phase 8 | Security audit & verification sweep (`-race`, SSRF/CSRF/headers/CV/XSS tests, static secret scan, `docker compose config`) | `@reviewer`, `@db-reviewer` | Báo cáo audit bảo mật & DB: **PASS** (0 Critical/High/Medium), `store`/`llm` leaf, 1 interface `crawler.Source`, 6 bảng DB | `[x]` Done |
| 33 | Phase 9 | Xây dựng Terminal UI bằng Go Bubble Tea (`backend/internal/tui/`) & subcommand `jml tui` đầy đủ 4 màn hình (Dashboard/Trends, Job Explorer + Detail, CV Matching, Ops Control Center) | `@go-specialist` | `backend/internal/tui/`, `backend/cmd/jml/main.go`, `backend/go.mod` (`bubbletea`, `bubbles`, `lipgloss`) | `[x]` Done |
| 34 | Phase 9 | Viết & chạy kiểm thử TUI + hồi quy toàn bộ Backend (`go test -race ./...`) & Frontend (`tsc --noEmit`, `npm run build`) | `@go-specialist`, `@reviewer` | `backend/internal/tui/tui_test.go`; verify độc lập: gofmt/vet/build sạch, `go test -race` 17/17 PASS, `tsc`+`vite build` PASS, `AGENTS.md` PASS | `[x]` Done |
| 35 | Phase 9 | Build Docker image, khởi chạy service thực tế (`docker compose up -d --build`), verify health/API/Web Dashboard & kết nối `jml tui` thực tế | `@fixer` | Stack `db`+`app` healthy (`127.0.0.1:5432`/`8080`), migrations 00001–00003 Applied, `./bin/jml` built, E2E HTTP 200/403/401 verified | `[x]` Done |
| 36 | Phase 9 | Cập nhật `README.md` (hướng dẫn vận hành, `.env`, Web Dashboard, CLI & phím tắt `jml tui`) và nghiệm thu hoàn tất | `@fixer` | `README.md` hoàn chỉnh | `[x]` Done |
| 37 | Phase 10 | Cập nhật tài liệu & tracking log (3 nguồn active, embedding 1536 dims, TUI layout overhaul) | `@fixer` | `document/*.md`, `README.md` | `[x]` Done |
| 38 | Phase 10 | Backend fixes: embedding 1536 dims + MRL L2-norm, pipeline markExtracted/RetryDead, non-null JSON slices, trends series window, gỡ bỏ hoàn toàn TopCV + migration 00004 | `@go-specialist` | `backend/internal/{llm,pipeline,store,api,runner}/`, `backend/migrations/00004_*.sql`; verify: gofmt/vet/build/test -race PASS, 0 `topcv` | `[x]` Done |
| 39 | Phase 10 | Frontend fixes: null-safety guards (`?? []`), bộ lọc source ở `JobFilters`, label % ở `DistributionChart`, empty-state Dashboard | `@ts-specialist` | `frontend/src/features/`; verify: `tsc --noEmit` & `vite build` PASS | `[x]` Done |
| 40 | Phase 10 | Overhaul toàn diện Bubble Tea TUI (box-model, ANSI-safe Truncate/Width, bỏ Background conflict, fix Tab 1–4 focus/table padding/keybindings & geometry tests) | `@go-specialist` | `backend/internal/tui/`; verify: `TestFrameGeometryAllTabsAndStates` + `-race` PASS | `[x]` Done |
| 41 | Phase 10 | Audit độc lập, rebuild container + `./bin/jml`, migrate 00004, reprocess 574 tin thật, kiểm chứng Web Dashboard/Jobs/CVMatch/Ops qua browser & TUI live | `@reviewer`, `@fixer`, `@browser` | Stack `db`+`app` healthy, 0 console/network error, `canonical_jobs` populated (`86+` jobs), live TUI `120x35` PASS | `[x]` Done |
| 42 | Phase 11 | Cập nhật đặc tả `technical-design.md` & `tracking.md` cho Ops real-time progress telemetry | `@fixer` | `document/technical-design.md`, `document/tracking.md` | `[x]` Done |
| 43 | Phase 11 | Backend telemetry (`pipeline`, `runner`, `scheduler`, `store`, `api`) & Bubble Tea TUI Tab 4 (progress, elapsed/ETA, 3-view `[u]`) | `@go-specialist` | `backend/internal/{store,pipeline,runner,scheduler,api,tui}/`, `backend/cmd/jml/`; verify: gofmt/vet/build/test -race PASS | `[x]` Done |
| 44 | Phase 11 | Web Ops UI upgrade (`OpsPage.tsx`, live stepper 4 bước, progress %, elapsed/ETA, active workers, auto-refresh 3s, cột Thời lượng) | `@ts-specialist` | `frontend/src/{api,features/ops,utils/format.ts,styles.css}`; verify: `tsc --noEmit` & `vite build` PASS | `[x]` Done |
| 45 | Phase 11 | Audit độc lập concurrency/security/AGENTS.md (`go test -race`, `tsc`, `vite build`) | `@reviewer` | Báo cáo audit Phase 11 + fix `runMu` single-flight & nil/ANSI guards: PASS | `[x]` Done |
| 46 | Phase 11 | Rebuild container + `./bin/jml`, kiểm chứng live `/api/pipeline/status`, Web `/ops` trên browser, live TUI Tab 4, cập nhật `README.md` & commit Phase 11 | `@fixer`, `@browser` | Stack `db`+`app` healthy, live API `200`, Web 4 trang 0 error, live TUI Tab 4 `120x35` PASS, `README.md` updated | `[x]` Done |
| 47 | Phase 12 | Cập nhật `.env.example` và đồng bộ tài liệu (`business-requirements.md`, `technical-design.md`, `implementation-plan.md`, `tracking.md`) cho Free-Tier Low-Storage & CV Feature Flag | `@planner` | `.env.example`, `document/*.md` | `[x]` Done |
| 48 | Phase 12 | Backend: cấu hình mode-aware (`ENABLE_CV_MATCH`, `WEB_ONLY`, retention env vars, `LoadDBOnly`), `GET /api/healthz` `features`, feature guards & post-crawl compaction/retention queries | `@go-specialist` | `backend/internal/{config,store,crawler,api,tui}/`, `backend/cmd/jml/` | `[x]` Done |
| 49 | Phase 12 | Frontend: đọc `features` từ `/api/healthz`, ẩn CV Match khi `cv_match=false` và ẩn nút trigger crawl khi `web_only=true` | `@ts-specialist` | `frontend/src/{api,app,components,features}/` | `[x]` Done |
| 50 | Phase 12 | Docker & CI/CD: thêm `runtime-web` target trong `Dockerfile` (không Chromium/Poppler) và GitHub Actions workflow daily crawl `0 18 * * *` UTC (`workflow_dispatch`) | `@fixer` | `Dockerfile`, `.github/workflows/crawl.yml` | `[x]` Done |
| 51 | Phase 12 | Verification & Audit (`go test -count=1`, `go vet`, `tsc --noEmit`, `vite build`, `AGENTS.md` compliance) & commit Phase 12 | `@reviewer`, `@fixer` | Review PASS (15/15 Go packages, `tsc`+`vite build` clean) & Phase 12 commit | `[x]` Done |
