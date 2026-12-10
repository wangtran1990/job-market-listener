import type { JobSummaryDTO } from "../../api/types";
import { formatSalaryVND, formatWorkMode } from "../../utils/format";

interface JobTableProps {
  items: JobSummaryDTO[];
  total: number;
  page: number;
  pageSize: number;
  isLoading?: boolean;
  onPageChange: (page: number) => void;
  onJobClick: (id: number) => void;
}

export function JobTable({
  items,
  total,
  page,
  pageSize,
  isLoading = false,
  onPageChange,
  onJobClick,
}: JobTableProps) {
  const totalPages = Math.max(1, Math.ceil(total / pageSize));

  return (
    <div className="job-table-wrap">
      <table className="job-table">
        <thead>
          <tr>
            <th scope="col">Tiêu đề</th>
            <th scope="col">Công ty</th>
            <th scope="col">Thành phố</th>
            <th scope="col">Hình thức</th>
            <th scope="col">Lương</th>
            <th scope="col" style={{ textAlign: "right" }}>
              &nbsp;
            </th>
          </tr>
        </thead>
        <tbody>
          {isLoading && items.length === 0 ? (
            <tr>
              <td colSpan={6} className="job-table__empty">
                Đang tải danh sách công việc…
              </td>
            </tr>
          ) : items.length === 0 ? (
            <tr>
              <td colSpan={6} className="job-table__empty">
                Không tìm thấy tin tuyển dụng phù hợp.
              </td>
            </tr>
          ) : (
            items.map((job) => (
              <tr
                key={job.id}
                className="job-table__row"
                onClick={() => onJobClick(job.id)}
                role="button"
                tabIndex={0}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    onJobClick(job.id);
                  }
                }}
              >
                <td className="job-table__title-cell">
                  <div className="job-table__title">{job.title}</div>
                  <div className="job-table__meta">
                    {job.role ?? ""}
                    {job.level && job.role ? ` · ${job.level}` : (job.level ?? "")}
                  </div>
                </td>
                <td className="job-table__cell">{job.company}</td>
                <td className="job-table__cell">{job.city ?? "—"}</td>
                <td className="job-table__cell">
                  <span
                    className={`badge badge--${(job.work_mode ?? "unknown").toLowerCase()}`}
                  >
                    {formatWorkMode(job.work_mode)}
                  </span>
                </td>
                <td className="job-table__cell">
                  {formatSalaryVND(
                    job.salary_min_vnd,
                    job.salary_max_vnd,
                    job.salary_negotiable,
                  )}
                </td>
                <td className="job-table__cell job-table__action-cell">
                  <button
                    type="button"
                    className="detail-button"
                    onClick={(e) => {
                      e.stopPropagation();
                      onJobClick(job.id);
                    }}
                    aria-label={`Xem chi tiết ${job.title}`}
                  >
                    Xem chi tiết
                  </button>
                </td>
              </tr>
            ))
          )}
        </tbody>
      </table>

      {total > 0 && (
        <div className="job-table__pagination">
          <span className="pagination__info">
            Trang {page} / {totalPages} · {total} kết quả
          </span>
          <div className="pagination__controls">
            <button
              type="button"
              className="pagination__btn"
              onClick={() => onPageChange(Math.max(1, page - 1))}
              disabled={page <= 1}
              aria-label="Trang trước"
            >
              Trước
            </button>
            <button
              type="button"
              className="pagination__btn"
              onClick={() => onPageChange(Math.min(totalPages, page + 1))}
              disabled={page >= totalPages}
              aria-label="Trang sau"
            >
              Sau
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
