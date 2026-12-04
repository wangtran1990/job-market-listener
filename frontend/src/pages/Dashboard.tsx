import { useState } from "react";
import { useTrendsSummary } from "../api/queries";
import { useTrendsSeries } from "../api/queries";
import { useTrendsSkills } from "../api/queries";
import type { TrendPeriod } from "../api/types";
import { KpiCard } from "../components/KpiCard";
import { TrendChart } from "../components/TrendChart";
import { SkillsChart } from "../components/SkillsChart";
import { DistributionChart } from "../components/DistributionChart";

const PERIODS: Array<{ value: TrendPeriod; label: string }> = [
  { value: "week", label: "Theo tuần" },
  { value: "month", label: "Theo tháng" },
  { value: "year", label: "Theo năm" },
];

export function Dashboard() {
  const [period, setPeriod] = useState<TrendPeriod>("month");
  const summary = useTrendsSummary(period);
  const series = useTrendsSeries(period);
  const skills = useTrendsSkills(period, 10);

  return (
    <div className="page">
      <div className="page__header">
        <h1 className="page__title">Tổng quan thị trường</h1>
        <div className="period-picker">
          <span className="period-picker__label">Khoảng thời gian</span>
          {PERIODS.map((p) => (
            <button
              key={p.value}
              type="button"
              className={`period-btn ${period === p.value ? "period-btn--active" : ""}`}
              onClick={() => setPeriod(p.value)}
            >
              {p.label}
            </button>
          ))}
        </div>
      </div>

      <div className="kpi-grid">
        <KpiCard
          title="Tổng tin tuyển dụng"
          value={summary.data?.current_jobs ?? 0}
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
              ? `${summary.data.avg_salary_vnd.toLocaleString("vi-VN")} VND`
              : "—"
          }
          sublabel="VND / tháng"
        />
        <KpiCard
          title="Tỷ lệ Remote"
          value={`${summary.data?.remote_ratio ?? 0}%`}
        />
        <KpiCard
          title="Tỷ lệ Hybrid + On-site"
          value={`${((summary.data?.hybrid_ratio ?? 0) + (summary.data?.onsite_ratio ?? 0))}%`}
        />
      </div>

      <div className="charts-grid">
        <div className="chart-panel chart-panel--wide">
          <TrendChart period={period} />
        </div>
        <div className="chart-panel">
          <SkillsChart period={period} />
        </div>
        <div className="chart-panel">
          <DistributionChart period={period} />
        </div>
      </div>

      {(summary.isLoading || series.isLoading || skills.isLoading) && (
        <div className="page__loading">Đang tải dữ liệu…</div>
      )}
    </div>
  );
}
