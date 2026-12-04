import { useState } from "react";
import { useCVMatch } from "../api/queries";
import { useFacets } from "../api/queries";
import type {
  CVMatchFilterDTO,
  CVMatchItemDTO,
  CVMatchResponse,
  PostedWithinDays,
  WorkMode,
} from "../api/types";
import { FileDropzone } from "../components/FileDropzone";
import { MatchCard } from "../components/MatchCard";

const POSTED_WITHIN_OPTIONS: Array<{ label: string; value: PostedWithinDays }> = [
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

export function CVMatch() {
  const facets = useFacets();
  const cvMatch = useCVMatch();
  const [file, setFile] = useState<File | null>(null);
  const [filters, setFilters] = useState<CVMatchFilterDTO>({
    posted_within: 7,
  });
  const [data, setData] = useState<CVMatchResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  const facetsData = facets.data ?? {
    cities: [],
    roles: [],
    levels: [],
    sources: [],
    work_modes: [],
    skills: [],
  };

  const handleRun = () => {
    if (!file) {
      setError("Vui lòng chọn tệp CV trước khi đối chiếu.");
      return;
    }
    setError(null);
    void cvMatch
      .mutateAsync({ file, filters })
      .then((res) => {
        setData(res);
      })
      .catch(() => {
        setError("Không thể đối chiếu CV. Vui lòng thử lại sau.");
      });
  };

  const handleFile = (f: File) => {
    setFile(f);
    setData(null);
    setError(null);
  };

  const items: CVMatchItemDTO[] = data?.items.slice(0, 10) ?? [];
  const isSubmitting = cvMatch.isPending;

  return (
    <div className="page">
      <div className="page__header">
        <h1 className="page__title">Đối chiếu CV</h1>
        <p className="page__subtitle">
          Tải CV (PDF/DOCX, ≤5MB), chọn bộ lọc, xem Top 10 công việc phù hợp
          nhất với điểm khớp và gợi ý cải thiện.
        </p>
      </div>

      <div className="cv-match__grid">
        <div className="cv-match__upload-panel">
          <div className="card">
            <div className="card__header">
              <span className="card__title">Tải CV</span>
            </div>
            <div className="card__body">
              <FileDropzone onFile={handleFile} />
              {file && (
                <div className="file-selected">
                  ✓ {file.name} ({(file.size / 1024 / 1024).toFixed(2)} MB)
                </div>
              )}
              <div className="filter-group">
                <label className="filter-label">Đăng trong</label>
                <select
                  className="filter-select"
                  value={String(filters.posted_within)}
                  onChange={(e) =>
                    setFilters({
                      ...filters,
                      posted_within: Number(e.target.value) as PostedWithinDays,
                    })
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
                <label className="filter-label">Thành phố</label>
                <select
                  className="filter-select"
                  value={filters.city ?? ""}
                  onChange={(e) =>
                    setFilters({ ...filters, city: e.target.value || undefined })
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
                <label className="filter-label">Hình thức</label>
                <select
                  className="filter-select"
                  value={filters.work_mode ?? ""}
                  onChange={(e) =>
                    setFilters({
                      ...filters,
                      work_mode: (e.target.value as WorkMode) || undefined,
                    })
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.work_modes.map((wm) => (
                    <option key={wm} value={wm}>
                      {WORK_MODE_LABELS[wm]}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label">Cấp bậc</label>
                <select
                  className="filter-select"
                  value={filters.level ?? ""}
                  onChange={(e) =>
                    setFilters({ ...filters, level: e.target.value || undefined })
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
                <label className="filter-label">Vị trí (role)</label>
                <select
                  className="filter-select"
                  value={filters.role ?? ""}
                  onChange={(e) =>
                    setFilters({ ...filters, role: e.target.value || undefined })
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
                <label className="filter-label">Nguồn</label>
                <select
                  className="filter-select"
                  value={filters.source ?? ""}
                  onChange={(e) =>
                    setFilters({ ...filters, source: e.target.value || undefined })
                  }
                >
                  <option value="">Tất cả</option>
                  {facetsData.sources.map((s) => (
                    <option key={s} value={s}>
                      {s}
                    </option>
                  ))}
                </select>
              </div>
              <div className="filter-group">
                <label className="filter-label">Lương tối thiểu (VND/tháng)</label>
                <input
                  className="filter-input"
                  type="number"
                  value={filters.min_salary?.toString() ?? ""}
                  onChange={(e) =>
                    setFilters({
                      ...filters,
                      min_salary: e.target.value ? Number(e.target.value) : undefined,
                    })
                  }
                />
              </div>
              <button
                type="button"
                className="run-button"
                disabled={!file || isSubmitting}
                onClick={handleRun}
              >
                {isSubmitting ? "Đang đối chiếu…" : "Chạy đối chiếu"}
              </button>
              {error && <span className="dropzone__error">{error}</span>}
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
              {data === null && !file ? (
                <div className="chart-placeholder">
                  Chưa có kết quả. Tải CV và nhấn Đối chiếu.
                </div>
              ) : items.length === 0 ? (
                <div className="chart-placeholder">
                  Không tìm thấy công việc phù hợp với bộ lọc.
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
