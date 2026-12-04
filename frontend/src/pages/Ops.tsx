import { useState } from "react";
import {
  useCrawlRuns,
  usePipelineStatus,
  useSources,
  useTriggerCrawl,
  useRetryDead,
} from "../api/queries";
import { getAdminToken, setAdminToken } from "../api/client";
import { SourceToggle } from "../components/SourceToggle";

export function Ops() {
  const [adminToken, setAdminTokenState] = useState("");
  const [tokenSaved, setTokenSaved] = useState<boolean>(!!getAdminToken());

  const { data: runs } = useCrawlRuns(20);
  const { data: pipeline } = usePipelineStatus();
  const { data: sources } = useSources();
  const triggerCrawl = useTriggerCrawl();
  const retryDead = useRetryDead();

  const handleSaveToken = () => {
    const t = adminToken.trim();
    if (!t) return;
    setAdminToken(t);
    setTokenSaved(true);
  };

  const handleTriggerCrawl = () => {
    if (!tokenSaved) return;
    void triggerCrawl.mutateAsync({});
  };

  const handleRetryDead = async () => {
    if (!tokenSaved) return;
    await retryDead.mutateAsync();
  };

  return (
    <div className="page">
      <div className="page__header">
        <h1 className="page__title">Hệ thống vận hành</h1>
        <p className="page__subtitle">
          Giám sát crawl, pipeline, mức tiêu thụ token LLM và quản lý nguồn
          dữ liệu.
        </p>
      </div>

      {/* Admin token */}
      <div className="card ops__token-card">
        <div className="card__header"><span className="card__title">Xác thực quản trị</span></div>
        <div className="card__body">
          {!tokenSaved ? (
            <>
              <span className="token-hint">
                Nhập ADMIN_TOKEN để truy cập các endpoint quản trị (lưu trong
                sessionStorage).
              </span>
              <div className="token-input-wrap">
                <input
                  type="password"
                  className="token-input"
                  value={adminToken}
                  onChange={(e) => setAdminTokenState(e.target.value)}
                  placeholder="ADMIN_TOKEN"
                  aria-label="ADMIN_TOKEN"
                />
                <button
                  type="button"
                  className="save-token-btn"
                  onClick={handleSaveToken}
                  disabled={!adminToken.trim()}
                >
                  Lưu
                </button>
              </div>
            </>
          ) : (
            <span className="token-saved">
              ✓ Đã lưu ADMIN_TOKEN trong phiên làm việc.
            </span>
          )}
        </div>
      </div>

      {/* Pipeline status */}
      <div className="ops-grid ops-grid--status">
        <KpiStat label="Đang chờ" value={pipeline?.pending ?? 0} />
        <KpiStat label="Đang xử lý" value={pipeline?.processing ?? 0} />
        <KpiStat label="Hoàn thành" value={pipeline?.done ?? 0} />
        <KpiStat label="Thất bại" value={pipeline?.failed ?? 0} />
        <KpiStat label="Dead jobs" value={pipeline?.dead ?? 0} />
        <KpiStat
          label="Token LLM hôm nay"
          value={pipeline?.daily_tokens_used ?? 0}
          sub={`/ ${pipeline?.daily_token_budget ?? 0}`}
        />
      </div>

      {/* Actions */}
      <div className="card ops__actions">
        <div className="card__header"><span className="card__title">Hành động quản trị</span></div>
        <div className="card__body ops__actions-body">
          <button
            type="button"
            className="action-btn action-btn--trigger"
            disabled={!tokenSaved}
            onClick={handleTriggerCrawl}
          >
            Kích hoạt crawl
          </button>
          <button
            type="button"
            className="action-btn action-btn--retry"
            disabled={!tokenSaved}
            onClick={handleRetryDead}
          >
            Thử lại job dead
          </button>
          <span className="action-hint admin-hint">
            {tokenSaved
              ? ""
              : "Cần lưu ADMIN_TOKEN trước khi thực hiện hành động quản trị."}
          </span>
        </div>
      </div>

      {/* Sources */}
      <div className="card ops__sources">
        <div className="card__header"><span className="card__title">Nguồn dữ liệu</span></div>
        <div className="card__body ops__sources-body">
          {(sources ?? []).map((s) => (
            <SourceToggle key={s.source} source={s} />
          ))}
        </div>
      </div>

      {/* Crawl runs history */}
      <div className="card ops__runs">
        <div className="card__header"><span className="card__title">Lịch sử crawl runs</span></div>
        <div className="card__body ops__runs-body">
          <table className="ops-runs-table">
            <thead>
              <tr>
                <th scope="col">#</th>
                <th scope="col">Nguồn</th>
                <th scope="col">Trạng thái</th>
                <th scope="col">Bắt đầu</th>
                <th scope="col">Lấy mới</th>
                <th scope="col">Cập nhật</th>
                <th scope="col">Bỏ qua</th>
                <th scope="col">Thất bại</th>
                <th scope="col">Lỗi</th>
              </tr>
            </thead>
            <tbody>
              {(runs ?? []).map((r) => (
                <tr key={r.id} className="ops-runs__row">
                  <td data-label="#" className="ops-runs__id">#{r.id}</td>
                  <td data-label="Nguồn" className="ops-runs__cell">{r.source}</td>
                  <td data-label="Trạng thái" className="ops-runs__cell">
                    <span className={`run-status run-status--${r.status}`}>{r.status}</span>
                  </td>
                  <td data-label="Bắt đầu" className="ops-runs__cell">{r.started_at.slice(0, 16)}</td>
                  <td data-label="Lấy mới" className="ops-runs__cell">{r.fetched_count}</td>
                  <td data-label="Cập nhật" className="ops-runs__cell">{r.updated_count}</td>
                  <td data-label="Bỏ qua" className="ops-runs__cell">{r.skipped_count}</td>
                  <td data-label="Thất bại" className="ops-runs__cell">{r.failed_count}</td>
                  <td data-label="Lỗi" className="ops-runs__cell ops-runs__error">{r.error_summary ?? "—"}</td>
                </tr>
              ))}
              {runs?.length === 0 && (
                <tr>
                  <td colSpan={9} className="ops-runs__empty">
                    Chưa có lịch sử crawl.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* LLM usage by day */}
      <div className="card ops__llm">
        <div className="card__header"><span className="card__title">Mức tiêu thụ token LLM theo ngày</span></div>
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
                <th scope="col" style={{ textAlign: "right" }}>Yêu cầu</th>
              </tr>
            </thead>
            <tbody>
              {(pipeline?.llm_usage ?? []).map((u) => (
                <tr key={`${u.day}-${u.purpose}`} className="ops-llm__row">
                  <td data-label="Ngày" className="ops-llm__cell">{u.day}</td>
                  <td data-label="Mục đích" className="ops-llm__cell">{u.purpose}</td>
                  <td data-label="Mô hình" className="ops-llm__cell">{u.model}</td>
                  <td data-label="Prompt tokens" className="ops-llm__cell ops-llm__num">
                    {u.prompt_tokens.toLocaleString()}
                  </td>
                  <td data-label="Completion tokens" className="ops-llm__cell ops-llm__num">
                    {u.completion_tokens.toLocaleString()}
                  </td>
                  <td data-label="Yêu cầu" className="ops-llm__cell ops-llm__num">
                    {u.requests}
                  </td>
                </tr>
              ))}
              {(pipeline?.llm_usage?.length ?? 0) === 0 && (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Chưa có dữ liệu sử dụng LLM.
                  </td>
                </tr>
              )}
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
