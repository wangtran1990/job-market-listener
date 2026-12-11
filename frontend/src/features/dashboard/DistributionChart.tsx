import { Cell, Pie, PieChart, ResponsiveContainer, Tooltip } from "recharts";
import type { TrendsSummaryResponse } from "../../api/types";
import { formatPercent } from "../../utils/format";

interface DistributionChartProps {
  summary: TrendsSummaryResponse | undefined;
  isLoading: boolean;
  error?: Error | null;
}

const COLORS = ["#8b5cf6", "#22d3ee", "#34d399"] as const;

export function DistributionChart({ summary, isLoading, error }: DistributionChartProps) {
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
        {isLoading ? (
          <div className="chart-placeholder">Đang tải phân bố…</div>
        ) : error ? (
          <div className="chart-placeholder chart-placeholder--error" role="alert">
            Không thể tải dữ liệu phân bố: {error.message}
          </div>
        ) : pieData.every((d) => d.value === 0) ? (
          <div className="chart-placeholder">Chưa có dữ liệu phân bố.</div>
        ) : (
          <ResponsiveContainer width="100%" height={280}>
            <PieChart>
              <Tooltip
                formatter={(value) => `${Number(value ?? 0).toFixed(1)}%`}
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
                label={({ value }) =>
                  Number(value ?? 0) > 0 ? `${Number(value ?? 0).toFixed(1)}%` : ""
                }
              >
                {pieData.map((entry, i) => (
                  <Cell key={entry.name} fill={COLORS[i % COLORS.length] ?? "#8b5cf6"} />
                ))}
              </Pie>
            </PieChart>
          </ResponsiveContainer>
        )}
      </div>
      <div className="distribution__legend">
        {pieData.map((d, i) => {
          const color = COLORS[i % COLORS.length] ?? "#8b5cf6";
          return (
            <span key={d.name} className="legend-item" style={{ color }}>
              <span className="legend-dot" style={{ backgroundColor: color }} />
              {d.name} {formatPercent(d.value)}
            </span>
          );
        })}
      </div>
    </div>
  );
}
