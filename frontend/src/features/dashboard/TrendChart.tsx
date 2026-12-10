import {
  CartesianGrid,
  Legend,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { TrendSeriesPoint } from "../../api/types";

interface TrendChartProps {
  points: TrendSeriesPoint[];
  isLoading: boolean;
  error?: Error | null;
}

export function TrendChart({ points, isLoading, error }: TrendChartProps) {
  return (
    <div className="card">
      <div className="card__header">
        <span className="card__title">Chuỗi thời gian nhu cầu tuyển dụng</span>
      </div>
      <div className="trend-chart__wrap">
        {isLoading ? (
          <div className="chart-placeholder">Đang tải biểu đồ…</div>
        ) : error ? (
          <div className="chart-placeholder chart-placeholder--error" role="alert">
            Không thể tải dữ liệu chuỗi thời gian: {error.message}
          </div>
        ) : points.length === 0 ? (
          <div className="chart-placeholder">Chưa có dữ liệu chuỗi thời gian.</div>
        ) : (
          <ResponsiveContainer width="100%" height={260}>
            <LineChart data={points}>
              <CartesianGrid strokeDasharray="3 3" vertical={false} />
              <XAxis
                dataKey="period"
                tick={{ fontSize: 11, fill: "#94a3b8" }}
                axisLine={false}
                tickMargin={8}
              />
              <YAxis
                tick={{ fontSize: 11, fill: "#94a3b8" }}
                axisLine={false}
                tickFormatter={(v) => `${Math.round(Number(v))}`}
              />
              <Tooltip
                cursor={{ strokeDasharray: "3 3" }}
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
              <Legend verticalAlign="top" align="right" height={36} />
              <Line
                type="monotone"
                dataKey="job_count"
                stroke="#8b5cf6"
                strokeWidth={2.5}
                dot={false}
                name="Số tin tuyển dụng"
              />
            </LineChart>
          </ResponsiveContainer>
        )}
      </div>
    </div>
  );
}
