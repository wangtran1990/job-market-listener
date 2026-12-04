import { useTrendsSummary } from "../api/queries";
import type { TrendPeriod } from "../api/types";
import {
  PieChart,
  Pie,
  Tooltip,
  ResponsiveContainer,
  Cell,
} from "recharts";

interface DistributionChartProps {
  period: TrendPeriod;
}

const COLORS = ["#8b5cf6", "#22d3ee", "#34d399"];

export function DistributionChart({ period }: DistributionChartProps) {
  const { data, isLoading } = useTrendsSummary(period);

  if (isLoading) {
    return <div className="chart-placeholder">Đang tải phân bố…</div>;
  }

  const summary = data;
  const pieData = [
    { name: "Remote", value: summary?.remote_ratio ?? 0 },
    { name: "Hybrid", value: summary?.hybrid_ratio ?? 0 },
    { name: "On-site", value: summary?.onsite_ratio ?? 0 },
  ];

  return (
    <div className="card">
      <div className="card__header">
        <span className="card__title">Phân bố hình thức làm việc</span>
      </div>
      <div className="distribution-chart__wrap">
        {pieData.every((d) => d.value === 0) ? (
          <div className="chart-placeholder">Chưa có dữ liệu phân bố.</div>
        ) : (
          <ResponsiveContainer width="100%" height={280}>
            <PieChart>
              <Tooltip
                contentStyle={{
                  backgroundColor: "#1c2740",
                  border: "1px solid #27324a",
                  borderRadius: 8,
                  color: "#e8eaf2",
                  fontSize: 12,
                }}
                labelStyle={{ color: "#94a3b8", fontSize: 11 }}
                itemStyle={{ color: "#e8eaf2", fontSize: 12, fontWeight: 600 }}
              />
              <Pie
                data={pieData}
                dataKey="value"
                nameKey="name"
                cx="50%"
                cy="50%"
                innerRadius={70}
                outerRadius={90}
                fill="#888"
                labelLine={false}
                label={{ fill: "#e8eaf2", fontSize: 12, fontWeight: 600 }}
              >
                {pieData.map((_, i) => (
                  <Cell key={`cell-${i}`} fill={COLORS[i]} />
                ))}
              </Pie>
            </PieChart>
          </ResponsiveContainer>
        )}
      </div>
      <div className="distribution__legend">
        {pieData.map((d, i) => (
          <span
            key={d.name}
            className="legend-item"
            style={{ color: COLORS[i] }}
          >
            <span className="legend-dot" style={{ backgroundColor: COLORS[i] }} />
            {d.name} {d.value}%
          </span>
        ))}
      </div>
    </div>
  );
}
