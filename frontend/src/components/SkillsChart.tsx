import { useTrendsSkills } from "../api/queries";
import type { TrendPeriod } from "../api/types";
import {
  BarChart,
  Bar,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
} from "recharts";

interface SkillsChartProps {
  period: TrendPeriod;
}

export function SkillsChart({ period }: SkillsChartProps) {
  const { data, isLoading } = useTrendsSkills(period, 10);

  if (isLoading) {
    return <div className="chart-placeholder">Đang tải kỹ năng…</div>;
  }

  const items = data?.items ?? [];

  return (
    <div className="card">
      <div className="card__header">
        <span className="card__title">Top kỹ năng được tìm kiếm</span>
      </div>
      <div className="skills-chart__wrap">
        {items.length === 0 ? (
          <div className="chart-placeholder">Chưa có dữ liệu kỹ năng.</div>
        ) : (
          <ResponsiveContainer width="100%" height={300}>
            <BarChart data={items} margin={{ left: 10, right: 20 }}>
              <CartesianGrid strokeDasharray="3 3" horizontal={false} />
              <YAxis
                dataKey="skill"
                type="category"
                tick={{ fontSize: 12, fill: "#e8eaf2", fontWeight: 600 }}
                axisLine={false}
                tickMargin={4}
                width={110}
              />
              <XAxis
                tick={{ fontSize: 11, fill: "#94a3b8" }}
                axisLine={false}
                hide
              />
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
              <Bar
                dataKey="current_count"
                fill="#8b5cf6"
                radius={[0, 6, 6, 0]}
              />
            </BarChart>
          </ResponsiveContainer>
        )}
      </div>
    </div>
  );
}
