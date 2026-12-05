# Verification Gates — Phase 6 (Hardening) — job-market-listener

Mọi phase kết thúc code phải đi qua gate tương ứng TRƯỚC khi commit.
Orchestrator verify độc lập bằng podman (golang:1.27-trixie); specialist tự-verify không thay thế.
Ghi kết quả vào `document/tracking.md` (cột verify) + `.slim/deepwork/<session>.md`.

## G0 — Recon (không gate, chỉ thu thập)
- Input: explorer map + baseline `go build ./...`, `go vet ./...`, `go test -coverprofile ./...`.
- Ghi nhận: tổng cover %, package 0%/thấp, top rủi ro.

## G1 — Security remediation (sau fix bảo mật)
1. `gofmt -l internal/ cmd/` rỗng.
2. `go vet ./...` sạch.
3. `go build ./...` pass.
4. `go test -count=1` các package đã sửa: pass.
5. Không secret mới trong diff (`git diff` không chứa key/token/passwd).
6. Không interface/migration/dep mới ngoài phê duyệt.
- Ghi chú: nếu remediation bám đúng prescription của oracle audit (<30 dòng), orchestrator được WAIVE re-review oracle, ghi rõ lý do.

## G2 — Restructure/optimize/cleanup (sau sửa cấu trúc)
1. Đủ 6 check của G1 (mở rộng vet/build/test cho toàn `./...`).
2. `git status` chỉ chứa file trong scope phase.
3. Không di chuyển module-boundary ngoài phê duyệt (store/llm leaf, 1 crawler.Source, 6 bảng).
4. Dead-code removal có bằng chứng grep 0 caller.
- Nếu không đụng module-boundary, được WAIVE oracle re-review, ghi rõ lý do.

## G3 — Test coverage (sau viết test, target ≥60%)
1. Tổng cover `go test -coverprofile ./...` ≥60% (store qua DB ephemeral + `JML_TEST_DATABASE_URL`).
2. Audit test mới: assertion thật (không tautology), skip chỉ khi thiếu env/binary, không TODO/placeholder, không mock né logic.
3. Gate oracle BẮT BUỘC (test quality + prod fix nếu có). Chỉ commit khi PASS hoặc conditional-pass đã khắc phục đủ mục.
4. Shim/workaround test-only phải xóa trước commit.

## G4 — E2E real data (sau crawl thật)
1. DB ephemeral RIÊNG (không đụng volume dev), migrate up từ image build mới.
2. Crawl bounded (`--max-pages`, rate-limit), 0 LLM call ngoài ý muốn (budget block + kiểm `llm_usage`).
3. Evidence psql: `crawl_runs` đủ source+status, `job_postings` counts + extraction_status, đếm `posted_at` trong cửa sổ yêu cầu, 3–5 mẫu (không dump raw JD).
4. Dọn container/volume ephemeral; không secret trong log; giữ SSRF host-check.
5. Oracle gate khi side-effect vượt bounded (nhiều pages, traffic lớn, schema đổi); nếu bounded + evidence trực tiếp thì ghi SATISFIED-BY-EVIDENCE + lý do.
6. Commit riêng code E2E (adapter/flag/wiring), KHÔNG commit data.

## Quy tắc chung
- Thứ tự: specialist tự-verify → orchestrator verify độc lập → [x] tracking → 1 commit/phase.
- Waive oracle phải ghi rationale vào deepwork file; budget oracle: 1 initial + tối đa 2 re-review/gate.
