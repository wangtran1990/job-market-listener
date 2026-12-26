# Business Requirements — Vietnam IT Job Market Listener

## 1. Tổng quan & Mục tiêu
- **Mục đích sử dụng**: Hệ thống thu thập và phân tích thị trường việc làm IT tại Việt Nam phục vụ nhu cầu cá nhân (không repost nguyên văn JD, không thương mại hóa).
- **Định hướng dữ liệu**: Lưu trữ dữ liệu thô (raw data) lâu dài theo mô hình kho dữ liệu để hỗ trợ tái xử lý (re-process) và mở rộng nhiều bài toán phân tích trong tương lai.

## 2. Nguồn dữ liệu & Lịch thu thập
- **Phạm vi**: Chỉ thu thập các tin tuyển dụng thuộc mảng IT tại Việt Nam.
- **3 nguồn mục tiêu đang hoạt động**:
  1. VietnamWorks
  2. TopDev
  3. ITViec
  *(Ghi chú: Đã loại bỏ nguồn TopCV do bị Cloudflare anti-bot chặn triệt để.)*
- **Tần suất thu thập**: 2 lần/ngày.

## 3. Metrics & Phân tích xu hướng (Trending)
- **Trích xuất dữ liệu & metrics**: Trích xuất tối đa thông tin có giá trị từ JD:
  - Vị trí (role), cấp bậc (level)
  - Kỹ năng / tech stack (skills)
  - Mức lương (`min`, `max`, `currency`, `negotiable`)
  - Địa điểm (thành phố/khu vực)
  - Hình thức làm việc (`Remote` / `Hybrid` / `Onsite`)
  - Tên công ty
  - Số năm kinh nghiệm
  - Yêu cầu ngoại ngữ
  - Domain / ngành nghề
  - Thời điểm đăng (`posted_at`), thời điểm ghi nhận đầu/cuối (`first_seen_at`, `last_seen_at`)
- **Phân tích xu hướng**: So sánh biến động theo các cửa sổ thời gian:
  - Tuần (Week-over-Week — WoW)
  - Tháng (Month-over-Month — MoM)
  - Năm (Year-over-Year — YoY)

## 4. Khử trùng lặp (Deduplication) đa tầng
- **Tầng 1 — Cùng sàn (Deterministic)**: Khớp theo `(source, source_job_id)` hoặc URL chuẩn hóa; cập nhật `last_seen_at` khi tin vẫn còn xuất hiện.
- **Tầng 2 — Xuyên sàn (Candidate Blocking)**: Gom nhóm ứng viên trùng lặp dựa trên công ty chuẩn hóa + địa điểm + cửa sổ thời gian đăng + độ tương đồng tiêu đề/kỹ năng.
- **Tầng 3 — Xuyên sàn (AI/LLM Adjudication)**: Sử dụng LLM so sánh các cặp ứng viên vượt ngưỡng để kết luận trùng/khác kèm độ tin cậy (confidence score).

## 5. Ứng dụng AI/LLM
- **Chuẩn tích hợp**: OpenAI-compatible API (hỗ trợ OpenRouter hoặc các provider tương thích khác).
- **Điểm ứng dụng chính**:
  - Chuẩn hóa và trích xuất metrics từ JD đa sàn.
  - Khử trùng lặp xuyên sàn (adjudication).
  - Phân tích CV và đối chiếu CV–JD.

## 6. Tính năng CV Matching (Tức thời — Mức nâng cao)
- **Upload CV tức thời**: Hỗ trợ định dạng PDF và DOCX; chưa lưu lịch sử nhiều phiên bản CV ở giai đoạn đầu.
- **Bộ lọc linh hoạt trên UI**: Khoảng thời gian đăng bài (ví dụ: trong vòng 7 / 14 / 30 ngày — thay cho trạng thái active vốn khó xác định chính xác), địa điểm, hình thức làm việc, mức lương mong muốn, level, role, nguồn, v.v.
- **Kết quả trả về (mức nâng cao)**:
  - Danh sách top job phù hợp nhất kèm match score.
  - Lý do khớp giữa CV và JD.
  - Link tới tin tuyển dụng gốc.
  - **Skill gap**: Các kỹ năng còn thiếu so với yêu cầu của JD.
  - **Gợi ý cải thiện CV**: Điểm cần bổ sung/chỉnh sửa trong CV cho từng job cụ thể.

## 7. Giao diện & Vận hành
- **Giao diện**:
  - **Web Dashboard**: Giao diện trình duyệt tích hợp toàn bộ 4 màn hình chức năng (báo cáo xu hướng, khám phá dữ liệu/metrics, tải CV tìm job tức thời, trung tâm vận hành Ops).
  - **Terminal UI (TUI)**: Giao diện dòng lệnh tương tác viết bằng Go Bubble Tea (`jml tui`) chạy song song bên cạnh Web Dashboard, cung cấp đầy đủ 4 màn hình chức năng tương đương (Dashboard/Trends, Job Explorer + Detail, CV Matching tức thời, Ops Control Center) kết nối qua REST API cục bộ.
  - Chưa triển khai thông báo chủ động (Telegram/Email) ở giai đoạn này.
- **Môi trường triển khai**: Docker trên máy cá nhân / Ubuntu server.

## 8. Phụ lục: Điều chỉnh phạm vi cho triển khai Free-Tier (Low-Storage)
Để vận hành ổn định trong giới hạn dung lượng và tài nguyên của các dịch vụ miễn phí (Neon/Supabase Postgres + Render/Koyeb + GitHub Actions), bổ sung chế độ cấu hình nhẹ bên cạnh chế độ self-host đầy đủ:
- **Nén và lưu giữ dữ liệu tối giản (Compaction & Retention)**:
  - Chỉ giữ lại dữ liệu phục vụ phân tích/báo cáo (các trường chuẩn hóa trên `canonical_jobs`, metadata định danh và liên kết nguồn trên `job_postings`).
  - Tự động dọn `raw_payload` và `extracted_metrics` sau khi bản ghi đã hoàn tất trích xuất và khử trùng lặp.
  - Khi tắt tính năng CV Matching (`ENABLE_CV_MATCH=false`), tự động dọn `canonical_jobs.embedding` quá `30` ngày để giải phóng dung lượng vector/index.
  - Tự động dọn nhật ký vận hành cũ (`dedup_decisions` quá `30` ngày, `crawl_runs` quá `90` ngày).
- **Cờ tính năng CV Matching (`ENABLE_CV_MATCH`)**:
  - Tính năng upload và đối chiếu CV được điều khiển bởi biến môi trường `ENABLE_CV_MATCH` (mặc định `true` cho local/self-host; đặt `false` trên free-tier).
  - Mã nguồn CV Matching vẫn được giữ nguyên; khi tắt, backend từ chối endpoint `/api/cv/match` và giao diện ẩn mục CV Match.
- **Tách kiến trúc triển khai Free-Tier (Web-only + Scheduled Crawl)**:
  - Web UI và API chạy ở chế độ chỉ đọc/phân tích (`WEB_ONLY=true`), không chạy scheduler nội tại và không hiển thị nút kích hoạt crawl trên web.
  - Tác vụ crawl + trích xuất + khử trùng lặp + dọn dữ liệu chạy định kỳ 1 lần/ngày lúc `01:00` giờ Việt Nam (`18:00` UTC) qua GitHub Actions, hỗ trợ kích hoạt thủ công bằng `workflow_dispatch`.
