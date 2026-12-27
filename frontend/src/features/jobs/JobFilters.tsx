import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import type { FacetsResponse, WorkMode } from "../../api/types";
import { getSourceLabel, WORK_MODE_LABELS } from "../../utils/format";

interface JobFiltersProps {
  facets: FacetsResponse;
  onChange: () => void;
}

const SEARCH_DEBOUNCE_MS = 300;

const POSTED_WITHIN_OPTIONS: Array<{ label: string; value: string }> = [
  { label: "Tất cả", value: "" },
  { label: "7 ngày", value: "7" },
  { label: "14 ngày", value: "14" },
  { label: "30 ngày", value: "30" },
];

export function JobFilters({ facets, onChange }: JobFiltersProps) {
  const [searchParams, setSearchParams] = useSearchParams();
  const urlQuery = searchParams.get("q") ?? "";
  const [searchInput, setSearchInput] = useState(urlQuery);

  // Sync local search input when URL changes externally (back/forward or clearAll).
  useEffect(() => {
    setSearchInput(urlQuery);
  }, [urlQuery]);

  // Debounce `q` updates (300ms) to avoid hammering API and browser history per keystroke.
  useEffect(() => {
    if (searchInput === urlQuery) return;
    const timer = setTimeout(() => {
      const trimmed = searchInput.trim();
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (trimmed) {
            next.set("q", trimmed);
          } else {
            next.delete("q");
          }
          next.delete("page");
          return next;
        },
        { replace: true },
      );
      onChange();
    }, SEARCH_DEBOUNCE_MS);

    return () => clearTimeout(timer);
  }, [searchInput, urlQuery, setSearchParams, onChange]);

  const setParam = useCallback(
    (key: string, value: string | number | undefined | null) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        if (value === undefined || value === null || value === "" || value === "0") {
          next.delete(key);
        } else {
          next.set(key, String(value));
        }
        next.delete("page");
        return next;
      });
      onChange();
    },
    [setSearchParams, onChange],
  );

  const clearAll = useCallback(() => {
    setSearchInput("");
    setSearchParams({}, { replace: true });
    onChange();
  }, [setSearchParams, onChange]);

  const hasActiveFilters =
    searchParams.toString().length > 0 || searchInput.trim().length > 0;

  const cities = facets?.cities ?? [];
  const roles = facets?.roles ?? [];
  const levels = facets?.levels ?? [];
  const workModes = facets?.work_modes ?? [];
  const sources = facets?.sources ?? [];

  return (
    <div className="job-filters">
      <div className="job-filters__row">
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-q">
            Tìm kiếm
          </label>
          <input
            id="filter-q"
            className="filter-input"
            type="search"
            placeholder="Tên công ty, vị trí, kỹ năng…"
            value={searchInput ?? ""}
            onChange={(e) => setSearchInput(e.target.value)}
          />
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-city">
            Thành phố
          </label>
          <select
            id="filter-city"
            className="filter-select"
            value={searchParams.get("city") ?? ""}
            onChange={(e) => setParam("city", e.target.value)}
          >
            <option value="">Tất cả</option>
            {cities.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-role">
            Vị trí (role)
          </label>
          <select
            id="filter-role"
            className="filter-select"
            value={searchParams.get("role") ?? ""}
            onChange={(e) => setParam("role", e.target.value)}
          >
            <option value="">Tất cả</option>
            {roles.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-level">
            Cấp bậc
          </label>
          <select
            id="filter-level"
            className="filter-select"
            value={searchParams.get("level") ?? ""}
            onChange={(e) => setParam("level", e.target.value)}
          >
            <option value="">Tất cả</option>
            {levels.map((l) => (
              <option key={l} value={l}>
                {l}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-work-mode">
            Hình thức
          </label>
          <select
            id="filter-work-mode"
            className="filter-select"
            value={searchParams.get("work_mode") ?? ""}
            onChange={(e) => setParam("work_mode", e.target.value as WorkMode)}
          >
            <option value="">Tất cả</option>
            {workModes.map((wm) => (
              <option key={wm} value={wm}>
                {WORK_MODE_LABELS[wm] ?? wm}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-source">
            Nguồn
          </label>
          <select
            id="filter-source"
            className="filter-select"
            value={searchParams.get("source") ?? ""}
            onChange={(e) => setParam("source", e.target.value)}
          >
            <option value="">Tất cả</option>
            {sources.map((s) => (
              <option key={s} value={s}>
                {getSourceLabel(s)}
              </option>
            ))}
          </select>
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-min-salary">
            Lương tối thiểu (VND/tháng)
          </label>
          <input
            id="filter-min-salary"
            className="filter-input"
            type="number"
            min={0}
            step={1000000}
            placeholder="0"
            value={searchParams.get("min_salary") ?? ""}
            onChange={(e) => setParam("min_salary", e.target.value)}
          />
        </div>
        <div className="filter-group">
          <label className="filter-label" htmlFor="filter-posted-within">
            Đăng trong
          </label>
          <select
            id="filter-posted-within"
            className="filter-select"
            value={searchParams.get("posted_within") ?? ""}
            onChange={(e) => setParam("posted_within", e.target.value)}
          >
            {POSTED_WITHIN_OPTIONS.map((o) => (
              <option key={o.value || "all"} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
      </div>

      {hasActiveFilters && (
        <div className="job-filters__chips">
          <span className="chip-count">Bộ lọc đang áp dụng</span>
          <button type="button" className="chip-clear" onClick={clearAll}>
            Xóa tất cả
          </button>
        </div>
      )}
    </div>
  );
}
