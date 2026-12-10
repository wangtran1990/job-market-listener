import {
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { SkillTrendItem } from "../../api/types";

interface SkillsChartProps {
  items: SkillTrendItem[];
  isLoading: boolean;
  error?: Error | null;
}

export function SkillsChart({ items, isLoading, error }: SkillsChartProps) {
  return (
    <div className="card">
      <div className="card__header">
        <span className="card__title">Top kỹ năng được tìm kiếm</span>
      </div>
      <div className="skills-chart__wrap">
        {isLoading ? (
          <div className="chart-placeholder">Đang tải kỹ năng…</div>
        ) : error ? (
          <div className="chart-placeholder chart-placeholder--error" role="alert">
            Không thể tải dữ liệu kỹ năng: {error.message}
          </div>
        ) : items.length === 0 ? (
          <div className="chart-placeholder">Chưa có dữ liệu kỹ năng.</div>
        ) : (
          <ResponsiveContainer width="100%" height={300}>
            <BarChart
              data={items}
              layout="vertical"
              margin={{ left: 10, right: 20, top: 8, bottom: 8 }}
            >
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
                type="number"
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
                name="Số tin"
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
