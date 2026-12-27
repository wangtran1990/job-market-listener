import { useEffect, useRef } from "react";
import { useJobDetail } from "../../api/queries";
import { formatSalaryVND, formatWorkMode, getSourceLabel } from "../../utils/format";
import { getSafeExternalUrl } from "../../utils/url";

interface JobDetailDrawerProps {
  isOpen: boolean;
  jobId: number | null;
  onClose: () => void;
}

function formatExperience(min: number | null, max: number | null): string {
  if (min != null && max != null) return `${min}–${max} năm`;
  if (min != null) return `Từ ${min} năm`;
  if (max != null) return `Tối đa ${max} năm`;
  return "—";
}

export function JobDetailDrawer({
  isOpen,
  jobId,
  onClose,
}: JobDetailDrawerProps) {
  const { data: job, isLoading, error } = useJobDetail(isOpen ? jobId : null);
  const drawerRef = useRef<HTMLDivElement>(null);
  const previousActiveRef = useRef<HTMLElement | null>(null);

  // Manage body scroll lock and focus return using refs (no extra state re-render).
  useEffect(() => {
    if (!isOpen) {
      if (previousActiveRef.current?.isConnected) {
        previousActiveRef.current.focus();
      }
      previousActiveRef.current = null;
      return;
    }

    previousActiveRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    document.body.style.overflow = "hidden";

    const firstFocusable = drawerRef.current?.querySelector<HTMLElement>(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    );
    firstFocusable?.focus();

    return () => {
      document.body.style.overflow = "";
    };
  }, [isOpen]);

  // Close drawer on Escape key from anywhere in the window while open.
  useEffect(() => {
    if (!isOpen) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isOpen, onClose]);

  if (!isOpen) return null;

  const skills = job?.skills ?? [];
  const languageReq = job?.language_req ?? [];
  const sources = job?.sources ?? [];
  const safeLinks = (job?.source_links ?? []).flatMap((sl, index) => {
    const href = getSafeExternalUrl(sl.url);
    return href ? [{ key: `${sl.source}-${index}`, source: sl.source, href }] : [];
  });

  return (
    <>
      <div
        className="drawer-overlay"
        onClick={onClose}
        aria-hidden="true"
      />
      <div
        ref={drawerRef}
        className="drawer drawer--open"
        role="dialog"
        aria-modal="true"
        aria-labelledby="drawer-title"
      >
        <div className="drawer__header">
          <h2 id="drawer-title" className="drawer__title">
            {job?.title ?? "Chi tiết công việc"}
          </h2>
          <button
            type="button"
            className="drawer__close"
            onClick={onClose}
            aria-label="Đóng chi tiết"
          >
            ✕
          </button>
        </div>

        <div className="drawer__content">
          {isLoading ? (
            <div className="drawer__loading">Đang tải chi tiết…</div>
          ) : error ? (
            <div className="drawer__error" role="alert">
              Không tải được chi tiết công việc: {error.message}
            </div>
          ) : job ? (
            <>
              <div className="drawer__meta">
                <div className="meta-item">
                  <span className="meta__label">Công ty</span>
                  <span className="meta__value">{job.company}</span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Thành phố</span>
                  <span className="meta__value">{job.city ?? "—"}</span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Hình thức</span>
                  <span className="meta__value badge meta__badge">
                    {formatWorkMode(job.work_mode)}
                  </span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Lương</span>
                  <span className="meta__value">
                    {formatSalaryVND(
                      job.salary_min_vnd,
                      job.salary_max_vnd,
                      job.salary_negotiable,
                    )}
                  </span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Cấp bậc</span>
                  <span className="meta__value">{job.level ?? "—"}</span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Kinh nghiệm</span>
                  <span className="meta__value">
                    {formatExperience(job.exp_years_min, job.exp_years_max)}
                  </span>
                </div>
                {sources.length > 0 && (
                  <div className="meta-item">
                    <span className="meta__label">Nguồn</span>
                    <span className="meta__value">
                      {sources.map(getSourceLabel).join(", ")}
                    </span>
                  </div>
                )}
              </div>

              {skills.length > 0 && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Kỹ năng</h3>
                  <div className="skill-tags">
                    {skills.map((s) => (
                      <span key={s} className="skill-tag">
                        {s}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {languageReq.length > 0 && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Yêu cầu ngôn ngữ</h3>
                  <div className="skill-tags">
                    {languageReq.map((lang) => (
                      <span key={lang} className="skill-tag">
                        {lang}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {job.summary && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Tóm tắt</h3>
                  <p className="drawer__summary">{job.summary}</p>
                </div>
              )}

              {safeLinks.length > 0 && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Nguồn gốc</h3>
                  <ul className="source-list">
                    {safeLinks.map((sl) => (
                      <li key={sl.key} className="source-item">
                        <a
                          href={sl.href}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="source-link"
                        >
                          {getSourceLabel(sl.source)} → Mở trang gốc
                        </a>
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              <div className="drawer__section">
                <span className="meta__label">Lần cập nhật</span>
                <span className="meta__value">
                  {new Date(job.last_seen_at).toLocaleString("vi-VN")}
                </span>
              </div>
            </>
          ) : null}
        </div>
      </div>
    </>
  );
}
