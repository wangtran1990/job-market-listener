import { useState } from "react";
import { Link } from "react-router";
import { useTrendsSeries, useTrendsSkills, useTrendsSummary } from "../../api/queries";
import type { TrendPeriod } from "../../api/types";
import { KpiCard } from "../../components/ui/KpiCard";
import { formatPercent, viNumberFormatter } from "../../utils/format";
import { DistributionChart } from "./DistributionChart";
import { SkillsChart } from "./SkillsChart";
import { TrendChart } from "./TrendChart";

const PERIODS: Array<{ value: TrendPeriod; label: string }> = [
  { value: "week", label: "Theo tuần" },
  { value: "month", label: "Theo tháng" },
  { value: "year", label: "Theo năm" },
];

export function DashboardPage() {
  const [period, setPeriod] = useState<TrendPeriod>("month");
  const summary = useTrendsSummary(period);
  const series = useTrendsSeries(period);
  const skills = useTrendsSkills(period, 10);

  const hasError = summary.isError || series.isError || skills.isError;
  const firstError = summary.error ?? series.error ?? skills.error;

  const handleRetryAll = () => {
    if (summary.isError) void summary.refetch();
    if (series.isError) void series.refetch();
    if (skills.isError) void skills.refetch();
  };

  const hybridOnsiteRatio =
    (summary.data?.hybrid_ratio ?? 0) + (summary.data?.onsite_ratio ?? 0);

  return (
    <div className="page">
      <div className="page__header">
        <h1 className="page__title">Tổng quan thị trường</h1>
        <div className="period-picker" role="group" aria-label="Chọn khoảng thời gian">
          <span className="period-picker__label">Khoảng thời gian</span>
          {PERIODS.map((p) => (
            <button
              key={p.value}
              type="button"
              className={`period-btn ${period === p.value ? "period-btn--active" : ""}`}
              aria-pressed={period === p.value}
              onClick={() => setPeriod(p.value)}
            >
              {p.label}
            </button>
          ))}
        </div>
      </div>

      {hasError && (
        <div className="error-banner" role="alert">
          <span>
            Không thể tải đầy đủ dữ liệu tổng quan
            {firstError?.message ? `: ${firstError.message}` : "."}
          </span>
          <button type="button" className="error-banner__retry" onClick={handleRetryAll}>
            Thử lại
          </button>
        </div>
      )}

      {!hasError && summary.data && summary.data.current_jobs === 0 && (
        <div className="info-banner" role="status">
          <span>
            Chưa có dữ liệu công việc trong kỳ này. Hãy kích hoạt hoặc kiểm tra tiến trình
            crawl &amp; xử lý pipeline trong mục Vận hành (Ops).
          </span>
          <Link to="/ops" className="info-banner__link">
            Mở Vận hành (Ops) →
          </Link>
        </div>
      )}

      <div className="kpi-grid">
        <KpiCard
          title="Tổng tin tuyển dụng"
          value={
            summary.data
              ? viNumberFormatter.format(summary.data.current_jobs)
              : summary.isLoading
                ? "…"
                : "0"
          }
          change={
            summary.data?.pct_change != null
              ? { value: summary.data.pct_change, label: "so với kỳ trước" }
              : undefined
          }
        />
        <KpiCard
          title="Lương trung bình"
          value={
            summary.data?.avg_salary_vnd != null
              ? `${viNumberFormatter.format(summary.data.avg_salary_vnd)} VND`
              : "—"
          }
          sublabel="VND / tháng"
        />
        <KpiCard
          title="Tỷ lệ Remote"
          value={formatPercent(summary.data?.remote_ratio)}
        />
        <KpiCard
          title="Tỷ lệ Hybrid + On-site"
          value={formatPercent(hybridOnsiteRatio)}
        />
      </div>

      <div className="charts-grid">
        <div className="chart-panel chart-panel--wide">
          <TrendChart
            points={series.data?.points ?? []}
            isLoading={series.isLoading}
            error={series.error}
          />
        </div>
        <div className="chart-panel">
          <SkillsChart
            items={skills.data?.items ?? []}
            isLoading={skills.isLoading}
            error={skills.error}
          />
        </div>
        <div className="chart-panel">
          <DistributionChart
            summary={summary.data}
            isLoading={summary.isLoading}
            error={summary.error}
          />
        </div>
      </div>

      {(summary.isLoading || series.isLoading || skills.isLoading) && (
        <div className="page__loading" aria-live="polite">
          Đang tải dữ liệu…
        </div>
      )}
    </div>
  );
}
