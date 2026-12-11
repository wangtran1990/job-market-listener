import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import {
  APIError,
  clearAdminToken,
  getAdminToken,
  setAdminToken,
} from "../../api/client";
import {
  queryKeys,
  useCrawlRuns,
  usePipelineStatus,
  useRetryDead,
  useSources,
  useTriggerCrawl,
} from "../../api/queries";
import { useToast } from "../../components/ui/Toast";
import { viNumberFormatter } from "../../utils/format";
import { SourceToggle } from "./SourceToggle";

export function OpsPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const [adminToken, setAdminTokenState] = useState("");
  const [tokenSaved, setTokenSaved] = useState<boolean>(() => Boolean(getAdminToken()));

  const runsQuery = useCrawlRuns(20, { enabled: tokenSaved });
  const pipelineQuery = usePipelineStatus({ enabled: tokenSaved });
  const sourcesQuery = useSources({ enabled: tokenSaved });
  const triggerCrawl = useTriggerCrawl();
  const retryDead = useRetryDead();

  const runs = runsQuery.data ?? [];
  const pipeline = pipelineQuery.data;
  const sources = sourcesQuery.data ?? [];
  const llmUsage = pipelineQuery.data?.llm_usage ?? [];

  const adminError = runsQuery.error ?? pipelineQuery.error ?? sourcesQuery.error;
  const isUnauthorized = adminError instanceof APIError && adminError.status === 401;

  const handleSaveToken = () => {
    const trimmed = adminToken.trim();
    if (!trimmed) return;
    setAdminToken(trimmed);
    setAdminTokenState("");
    setTokenSaved(true);
    void queryClient.invalidateQueries({ queryKey: ["crawl", "runs"] });
    void queryClient.invalidateQueries({ queryKey: queryKeys.pipelineStatus });
    void queryClient.invalidateQueries({ queryKey: queryKeys.sources });
    toast({
      type: "success",
      title: "Đã lưu ADMIN_TOKEN",
      message: "Token được lưu trong sessionStorage của phiên hiện tại.",
    });
  };

  const handleClearToken = () => {
    clearAdminToken();
    setAdminTokenState("");
    setTokenSaved(false);
    queryClient.removeQueries({ queryKey: ["crawl", "runs"] });
    queryClient.removeQueries({ queryKey: queryKeys.pipelineStatus });
    queryClient.removeQueries({ queryKey: queryKeys.sources });
    toast({
      type: "info",
      title: "Đã xóa ADMIN_TOKEN khỏi phiên làm việc",
    });
  };

  const handleTriggerCrawl = async () => {
    if (!tokenSaved || triggerCrawl.isPending) return;
    try {
      const res = await triggerCrawl.mutateAsync({});
      const isAccepted = res.httpStatus === 202;
      toast({
        type: "success",
        title: isAccepted
          ? "Đã kích hoạt crawl chạy nền (202 Accepted)"
          : "Đã kích hoạt crawl",
        message: res.message || "Tiến trình crawl đang được thực thi.",
      });
    } catch (err) {
      if (err instanceof APIError && err.status === 409) {
        toast({
          type: "warning",
          title: "Crawl đang chạy (409 Conflict)",
          message:
            err.message ||
            "Hiện đã có tiến trình crawl đang hoạt động. Vui lòng chờ hoàn tất.",
        });
        return;
      }
      toast({
        type: "error",
        title: "Không thể kích hoạt crawl",
        message: err instanceof Error ? err.message : "Đã xảy ra lỗi không xác định.",
      });
    }
  };

  const handleRetryDead = async () => {
    if (!tokenSaved || retryDead.isPending) return;
    try {
      const res = await retryDead.mutateAsync();
      toast({
        type: "success",
        title: "Đã thử lại job dead",
        message: `Đã đưa ${res.retried} job vào hàng đợi xử lý lại.`,
      });
    } catch (err) {
      toast({
        type: "error",
        title: "Không thể thử lại job dead",
        message: err instanceof Error ? err.message : "Đã xảy ra lỗi không xác định.",
      });
    }
  };

  return (
    <div className="page">
      <div className="page__header">
        <div>
          <h1 className="page__title">Hệ thống vận hành</h1>
          <p className="page__subtitle">
            Giám sát crawl, pipeline, mức tiêu thụ token LLM và quản lý nguồn dữ
            liệu.
          </p>
        </div>
      </div>

      {/* Admin token */}
      <div className="card ops__token-card">
        <div className="card__header">
          <span className="card__title">Xác thực quản trị</span>
        </div>
        <div className="card__body">
          {!tokenSaved ? (
            <>
              <span className="token-hint">
                Nhập ADMIN_TOKEN để truy cập các endpoint quản trị (chỉ lưu trong
                sessionStorage của tab hiện tại).
              </span>
              <form
                className="token-input-wrap"
                onSubmit={(e) => {
                  e.preventDefault();
                  handleSaveToken();
                }}
              >
                <input
                  type="password"
                  className="token-input"
                  value={adminToken}
                  onChange={(e) => setAdminTokenState(e.target.value)}
                  placeholder="ADMIN_TOKEN"
                  aria-label="ADMIN_TOKEN"
                  autoComplete="off"
                />
                <button
                  type="submit"
                  className="save-token-btn"
                  disabled={!adminToken.trim()}
                >
                  Lưu
                </button>
              </form>
            </>
          ) : (
            <div className="ops__token-saved-row">
              <span className="token-saved">
                ✓ Đã lưu ADMIN_TOKEN trong phiên làm việc.
              </span>
              <button
                type="button"
                className="save-token-btn"
                onClick={handleClearToken}
              >
                Xóa token
              </button>
            </div>
          )}
        </div>
      </div>

      {tokenSaved && adminError && (
        <div className="error-banner" role="alert">
          <span>
            {isUnauthorized
              ? "ADMIN_TOKEN không hợp lệ hoặc đã hết hạn (401 Unauthorized). Vui lòng xóa và nhập lại token."
              : `Không thể tải dữ liệu vận hành: ${adminError.message}`}
          </span>
          {isUnauthorized && (
            <button
              type="button"
              className="error-banner__retry"
              onClick={handleClearToken}
            >
              Nhập lại token
            </button>
          )}
        </div>
      )}

      {/* Pipeline status */}
      <div className="ops-grid ops-grid--status">
        <KpiStat label="Đang chờ" value={pipeline?.pending ?? 0} />
        <KpiStat label="Đang xử lý" value={pipeline?.processing ?? 0} />
        <KpiStat label="Hoàn thành" value={pipeline?.done ?? 0} />
        <KpiStat label="Thất bại" value={pipeline?.failed ?? 0} />
        <KpiStat label="Dead jobs" value={pipeline?.dead ?? 0} />
        <KpiStat
          label="Token LLM hôm nay"
          value={viNumberFormatter.format(pipeline?.daily_tokens_used ?? 0)}
          sub={`/ ${viNumberFormatter.format(pipeline?.daily_token_budget ?? 0)}`}
        />
      </div>

      {/* Actions */}
      <div className="card ops__actions">
        <div className="card__header">
          <span className="card__title">Hành động quản trị</span>
        </div>
        <div className="card__body ops__actions-body">
          <div className="ops__actions-row">
            <button
              type="button"
              className="action-btn action-btn--trigger"
              disabled={!tokenSaved || triggerCrawl.isPending}
              onClick={() => void handleTriggerCrawl()}
            >
              {triggerCrawl.isPending ? "Đang kích hoạt…" : "Kích hoạt crawl"}
            </button>
            <button
              type="button"
              className="action-btn action-btn--retry"
              disabled={!tokenSaved || retryDead.isPending}
              onClick={() => void handleRetryDead()}
            >
              {retryDead.isPending ? "Đang xử lý…" : "Thử lại job dead"}
            </button>
          </div>
          {!tokenSaved && (
            <span className="action-hint admin-hint">
              Cần lưu ADMIN_TOKEN trước khi thực hiện hành động quản trị.
            </span>
          )}
        </div>
      </div>

      {/* Sources */}
      <div className="card ops__sources">
        <div className="card__header">
          <span className="card__title">Nguồn dữ liệu</span>
        </div>
        <div className="card__body ops__sources-body">
          {!tokenSaved ? (
            <div className="ops-runs__empty">
              Nhập ADMIN_TOKEN để xem và cấu hình nguồn dữ liệu.
            </div>
          ) : sourcesQuery.isLoading ? (
            <div className="ops-runs__empty">Đang tải danh sách nguồn…</div>
          ) : sources.length === 0 ? (
            <div className="ops-runs__empty">Chưa có cấu hình nguồn dữ liệu.</div>
          ) : (
            sources.map((s) => <SourceToggle key={s.source} source={s} />)
          )}
        </div>
      </div>

      {/* Crawl runs history */}
      <div className="card ops__runs">
        <div className="card__header">
          <span className="card__title">Lịch sử crawl runs</span>
        </div>
        <div className="card__body ops__runs-body">
          <table className="ops-runs-table">
            <thead>
              <tr>
                <th scope="col">#</th>
                <th scope="col">Nguồn</th>
                <th scope="col">Trạng thái</th>
                <th scope="col">Bắt đầu</th>
                <th scope="col">Đã lấy</th>
                <th scope="col">Lấy mới</th>
                <th scope="col">Cập nhật</th>
                <th scope="col">Bỏ qua</th>
                <th scope="col">Thất bại</th>
                <th scope="col">Lỗi</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => (
                <tr key={r.id} className="ops-runs__row">
                  <td data-label="#" className="ops-runs__id">
                    #{r.id}
                  </td>
                  <td data-label="Nguồn" className="ops-runs__cell">
                    {r.source}
                  </td>
                  <td data-label="Trạng thái" className="ops-runs__cell">
                    <span className={`run-status run-status--${r.status}`}>
                      {r.status}
                    </span>
                  </td>
                  <td data-label="Bắt đầu" className="ops-runs__cell">
                    {r.started_at?.slice(0, 16) ?? "—"}
                  </td>
                  <td data-label="Đã lấy" className="ops-runs__cell">
                    {r.fetched_count}
                  </td>
                  <td data-label="Lấy mới" className="ops-runs__cell">
                    {r.new_count}
                  </td>
                  <td data-label="Cập nhật" className="ops-runs__cell">
                    {r.updated_count}
                  </td>
                  <td data-label="Bỏ qua" className="ops-runs__cell">
                    {r.skipped_count}
                  </td>
                  <td data-label="Thất bại" className="ops-runs__cell">
                    {r.failed_count}
                  </td>
                  <td
                    data-label="Lỗi"
                    className="ops-runs__cell ops-runs__error"
                    title={r.error_summary ?? undefined}
                  >
                    {r.error_summary ?? "—"}
                  </td>
                </tr>
              ))}
              {!tokenSaved ? (
                <tr>
                  <td colSpan={10} className="ops-runs__empty">
                    Nhập ADMIN_TOKEN để xem lịch sử crawl.
                  </td>
                </tr>
              ) : runsQuery.isLoading ? (
                <tr>
                  <td colSpan={10} className="ops-runs__empty">
                    Đang tải lịch sử crawl…
                  </td>
                </tr>
              ) : runs.length === 0 ? (
                <tr>
                  <td colSpan={10} className="ops-runs__empty">
                    Chưa có lịch sử crawl.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </div>

      {/* LLM usage by day */}
      <div className="card ops__llm">
        <div className="card__header">
          <span className="card__title">Mức tiêu thụ token LLM theo ngày</span>
        </div>
        <div className="card__body ops__llm-body">
          <table className="ops-llm-table">
            <thead>
              <tr>
                <th scope="col">Ngày</th>
                <th scope="col">Mục đích</th>
                <th scope="col">Mô hình</th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Prompt tokens
                </th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Completion tokens
                </th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Yêu cầu
                </th>
              </tr>
            </thead>
            <tbody>
              {llmUsage.map((u) => (
                <tr
                  key={`${u.day}-${u.purpose}-${u.model}`}
                  className="ops-llm__row"
                >
                  <td data-label="Ngày" className="ops-llm__cell">
                    {u.day}
                  </td>
                  <td data-label="Mục đích" className="ops-llm__cell">
                    {u.purpose}
                  </td>
                  <td data-label="Mô hình" className="ops-llm__cell">
                    {u.model}
                  </td>
                  <td
                    data-label="Prompt tokens"
                    className="ops-llm__cell ops-llm__num"
                  >
                    {viNumberFormatter.format(u.prompt_tokens)}
                  </td>
                  <td
                    data-label="Completion tokens"
                    className="ops-llm__cell ops-llm__num"
                  >
                    {viNumberFormatter.format(u.completion_tokens)}
                  </td>
                  <td data-label="Yêu cầu" className="ops-llm__cell ops-llm__num">
                    {viNumberFormatter.format(u.requests)}
                  </td>
                </tr>
              ))}
              {!tokenSaved ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Nhập ADMIN_TOKEN để xem mức tiêu thụ LLM.
                  </td>
                </tr>
              ) : pipelineQuery.isLoading ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Đang tải dữ liệu sử dụng LLM…
                  </td>
                </tr>
              ) : llmUsage.length === 0 ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Chưa có dữ liệu sử dụng LLM.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

function KpiStat({
  label,
  value,
  sub,
}: {
  label: string;
  value: number | string;
  sub?: string;
}) {
  return (
    <div className="kpi-stat">
      <span className="kpi-stat__label">{label}</span>
      <div className="kpi-stat__value">{value}</div>
      {sub && <span className="kpi-stat__sub">{sub}</span>}
    </div>
  );
}
