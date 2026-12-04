import { useSearchParams } from "react-router";
import { useCallback } from "react";
import type { FacetsResponse, WorkMode } from "../api/types";

interface JobFiltersProps {
  facets: FacetsResponse;
  onChange: () => void;
}

const POSTED_WITHIN_OPTIONS: Array<{ label: string; value: number }> = [
  { label: "Tất cả", value: 0 },
  { label: "7 ngày", value: 7 },
  { label: "14 ngày", value: 14 },
  { label: "30 ngày", value: 30 },
];

const WORK_MODE_LABELS: Record<WorkMode, string> = {
  remote: "Remote",
  hybrid: "Hybrid",
  onsite: "On-site",
  unknown: "Khác",
};

export function JobFilters({ facets, onChange }: JobFiltersProps) {
  const [searchParams, setSearchParams] = useSearchParams();

  const setParam = useCallback(
    (key: string, value: string | number | undefined | null) => {
      const next = new URLSearchParams(searchParams.toString());
      if (value === undefined || value === null || value === "") {
        next.delete(key);
      } else {
        next.set(key, String(value));
      }
      next.delete("page");
      setSearchParams(next);
      onChange();
    },
    [searchParams, setSearchParams, onChange],
  );

  const clearAll = useCallback(() => {
    setSearchParams({}, { replace: true });
    onChange();
  }, [setSearchParams, onChange]);

  return (
    <div className="job-filters">
      <div className="job-filters__row">
        <div className="filter-group">
          <label className="filter-label">Tìm kiếm</label>
          <input
            className="filter-input"
            placeholder="Tên công ty, vị trí, kỹ năng…"
            value={searchParams.get("q") ?? ""}
            onChange={(e) => setParam("q", e.target.value)}
          />
        </div>
        <div className="filter-group">
          <label className="filter-label">Thành phố</label>
          <select
            className="filter-select"
            value={searchParams.get("city") ?? ""}
            onChange={(e) => setParam("city", e.target.value)}
          >
            <option value="">Tất cả</option>
            {facets.cities.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label">Vị trí (role)</label>
          <select
            className="filter-select"
            value={searchParams.get("role") ?? ""}
            onChange={(e) => setParam("role", e.target.value)}
          >
            <option value="">Tất cả</option>
            {facets.roles.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label">Cấp bậc</label>
          <select
            className="filter-select"
            value={searchParams.get("level") ?? ""}
            onChange={(e) => setParam("level", e.target.value)}
          >
            <option value="">Tất cả</option>
            {facets.levels.map((l) => (
              <option key={l} value={l}>
                {l}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label">Hình thức</label>
          <select
            className="filter-select"
            value={searchParams.get("work_mode") ?? ""}
            onChange={(e) => setParam("work_mode", e.target.value as WorkMode)}
          >
            <option value="">Tất cả</option>
            {facets.work_modes.map((wm) => (
              <option key={wm} value={wm}>
                {WORK_MODE_LABELS[wm]}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label">Lương tối thiểu (VND/tháng)</label>
          <input
            className="filter-input"
            type="number"
            placeholder="0"
            value={searchParams.get("min_salary") ?? ""}
            onChange={(e) => setParam("min_salary", e.target.value)}
          />
        </div>
        <div className="filter-group">
          <label className="filter-label">Đăng trong</label>
          <select
            className="filter-select"
            value={String(searchParams.get("posted_within") ?? "")}
            onChange={(e) => setParam("posted_within", e.target.value)}
          >
            {POSTED_WITHIN_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
      </div>

      {searchParams.toString().length > 0 && (
        <div className="job-filters__chips">
          <span className="chip-count">Bộ lọc đang áp dụng</span>
          <button className="chip-clear" onClick={clearAll}>
            Xóa tất cả
          </button>
        </div>
      )}
    </div>
  );
}
