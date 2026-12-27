import { useCallback, useEffect, useRef, useState } from "react";
import { APIError } from "../../api/client";
import { useCVMatch, useFacets } from "../../api/queries";
import type {
  CVMatchFilterDTO,
  CVMatchItemDTO,
  CVMatchResponse,
  FacetsResponse,
  PostedWithinDays,
  WorkMode,
} from "../../api/types";
import { getSourceLabel, WORK_MODE_LABELS } from "../../utils/format";
import { FileDropzone } from "./FileDropzone";
import { MatchCard } from "./MatchCard";

const POSTED_WITHIN_OPTIONS: Array<{ label: string; value: PostedWithinDays }> = [
  { label: "7 ngày", value: 7 },
  { label: "14 ngày", value: 14 },
  { label: "30 ngày", value: 30 },
];

export function CVMatchPage() {
  const facets = useFacets();
  const cvMatch = useCVMatch();
  const [file, setFile] = useState<File | null>(null);
  const [filters, setFilters] = useState<CVMatchFilterDTO>({
    posted_within: 7,
  });
  const [data, setData] = useState<CVMatchResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
    };
  }, []);

  const facetsData: FacetsResponse = {
    cities: facets.data?.cities ?? [],
    roles: facets.data?.roles ?? [],
    levels: facets.data?.levels ?? [],
    sources: facets.data?.sources ?? [],
    work_modes: facets.data?.work_modes ?? [],
    skills: facets.data?.skills ?? [],
  };

  const handleRun = async () => {
    if (!file) {
      setError("Vui lòng chọn tệp CV trước khi đối chiếu.");
      return;
    }

    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    setError(null);

    try {
      const res = await cvMatch.mutateAsync({
        file,
        filters,
        signal: controller.signal,
      });
      if (!controller.signal.aborted) {
        setData(res);
      }
    } catch (err) {
      if (
        controller.signal.aborted ||
        (err instanceof DOMException && err.name === "AbortError")
      ) {
        return;
      }
      const message =
        err instanceof APIError && err.message
          ? err.message
          : "Không thể đối chiếu CV. Vui lòng thử lại sau.";
      setError(message);
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null;
      }
    }
  };

  const handleFile = useCallback(
    (f: File) => {
      abortRef.current?.abort();
      abortRef.current = null;
      cvMatch.reset();
      setFile(f);
      setData(null);
      setError(null);
    },
    [cvMatch],
  );

  const rawItems = data?.items ?? [];
  const items: CVMatchItemDTO[] = rawItems.slice(0, 10);
  const isSubmitting = cvMatch.isPending;
  const isEmptyResult = cvMatch.isSuccess && data !== null && rawItems.length === 0;

  return (
    <div className="page">
      <div className="page__header">
        <div>
          <h1 className="page__title">Đối chiếu CV</h1>
          <p className="page__subtitle">
            Tải CV (PDF/DOCX, ≤5MB), chọn bộ lọc, xem Top 10 công việc phù hợp
            nhất với điểm khớp và gợi ý cải thiện.
          </p>
        </div>
      </div>

      <div className="cv-match__grid">
        <div className="cv-match__upload-panel">
          <div className="card">
            <div className="card__header">
              <span className="card__title">Tải CV</span>
            </div>
            <div className="card__body cv-match__form-body">
              <FileDropzone onFile={handleFile} />
              {file && (
                <div className="file-selected">
                  ✓ {file.name} ({(file.size / 1024 / 1024).toFixed(2)} MB)
                </div>
              )}
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-posted-within">
                  Đăng trong
                </label>
                <select
                  id="cv-posted-within"
                  className="filter-select"
                  value={String(filters.posted_within ?? 7)}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      posted_within: Number(e.target.value) as PostedWithinDays,
                    }))
                  }
                >
                  {POSTED_WITHIN_OPTIONS.map((o) => (
                    <option key={o.value} value={o.value}>
                      {o.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-city">
                  Thành phố
                </label>
                <select
                  id="cv-city"
                  className="filter-select"
                  value={filters.city ?? ""}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      city: e.target.value || undefined,
                    }))
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.cities.map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-work-mode">
                  Hình thức
                </label>
                <select
                  id="cv-work-mode"
                  className="filter-select"
                  value={filters.work_mode ?? ""}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      work_mode: (e.target.value as WorkMode) || undefined,
                    }))
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.work_modes.map((wm) => (
                    <option key={wm} value={wm}>
                      {WORK_MODE_LABELS[wm] ?? wm}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-level">
                  Cấp bậc
                </label>
                <select
                  id="cv-level"
                  className="filter-select"
                  value={filters.level ?? ""}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      level: e.target.value || undefined,
                    }))
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.levels.map((l) => (
                    <option key={l} value={l}>
                      {l}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-role">
                  Vị trí (role)
                </label>
                <select
                  id="cv-role"
                  className="filter-select"
                  value={filters.role ?? ""}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      role: e.target.value || undefined,
                    }))
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.roles.map((r) => (
                    <option key={r} value={r}>
                      {r}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-source">
                  Nguồn
                </label>
                <select
                  id="cv-source"
                  className="filter-select"
                  value={filters.source ?? ""}
                  onChange={(e) =>
                    setFilters((prev) => ({
                      ...prev,
                      source: e.target.value || undefined,
                    }))
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.sources.map((s) => (
                    <option key={s} value={s}>
                      {getSourceLabel(s)}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label" htmlFor="cv-min-salary">
                  Lương tối thiểu (VND/tháng)
                </label>
                <input
                  id="cv-min-salary"
                  className="filter-input"
                  type="number"
                  min={0}
                  step={1000000}
                  value={filters.min_salary?.toString() ?? ""}
                  onChange={(e) => {
                    const val = e.target.value ? Number(e.target.value) : undefined;
                    setFilters((prev) => ({
                      ...prev,
                      min_salary:
                        val !== undefined && Number.isFinite(val) && val > 0
                          ? val
                          : undefined,
                    }));
                  }}
                />
              </div>
              <button
                type="button"
                className="run-button"
                disabled={!file || isSubmitting}
                onClick={() => void handleRun()}
              >
                {isSubmitting ? "Đang đối chiếu…" : "Chạy đối chiếu"}
              </button>
              {error && (
                <span className="dropzone__error" role="alert">
                  {error}
                </span>
              )}
            </div>
          </div>
        </div>

        <div className="cv-match__results-panel">
          <div className="card">
            <div className="card__header">
              <span className="card__title">
                Kết quả đối chiếu {items.length} của {data?.candidate_count ?? 0}
              </span>
            </div>
            <div className="card__body cv-match__results-body">
              {isSubmitting ? (
                <div className="chart-placeholder" aria-live="polite">
                  Đang phân tích CV và đối chiếu công việc…
                </div>
              ) : isEmptyResult ? (
                <div className="chart-placeholder">
                  Không tìm thấy công việc phù hợp với bộ lọc.
                </div>
              ) : data === null ? (
                <div className="chart-placeholder">
                  {file
                    ? 'Đã chọn CV. Nhấn "Chạy đối chiếu" để bắt đầu.'
                    : 'Chưa có kết quả. Tải CV và nhấn "Chạy đối chiếu".'}
                </div>
              ) : (
                items.map((item: CVMatchItemDTO, i: number) => (
                  <MatchCard key={item.job.id} item={item} index={i} />
                ))
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
