import { useEffect, useRef, useState } from "react";
import { useJobDetail } from "../api/queries";

interface JobDetailDrawerProps {
  isOpen: boolean;
  jobId: number | null;
  onClose: () => void;
}

export function JobDetailDrawer({
  isOpen,
  jobId,
  onClose,
}: JobDetailDrawerProps) {
  const { data: job, isLoading, error } = useJobDetail(jobId);
  const drawerRef = useRef<HTMLDivElement>(null);
  const previousActiveRef = useRef<Element | null>(null);
  const [returnFocus, setReturnFocus] = useState(false);

  useEffect(() => {
    if (!isOpen) return;
    previousActiveRef.current = document.activeElement;
    document.body.style.overflow = "hidden";
    const firstFocusable = drawerRef.current?.querySelector(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    ) as HTMLElement | null;
    firstFocusable?.focus?.();

    return () => {
      document.body.style.overflow = "";
      setReturnFocus(true);
    };
  }, [isOpen]);

  useEffect(() => {
    if (!returnFocus) return;
    if (previousActiveRef.current) {
      (previousActiveRef.current as HTMLElement).focus?.();
    }
    previousActiveRef.current = null;
    setReturnFocus(false);
  }, [returnFocus]);

  if (!isOpen) return null;

  const workModeLabel = (wm: string | null) => {
    switch (wm) {
      case "remote":
        return "Remote";
      case "hybrid":
        return "Hybrid";
      case "onsite":
        return "On-site";
      default:
        return "—";
    }
  };

  return (
    <>
      <span
        tabIndex={0}
        className="sr-only"
        dangerouslySetInnerHTML={{ __html: "" }}
      />
      <div
        className="drawer-overlay"
        onClick={onClose}
        role="button"
        tabIndex={0}
        onKeyDown={(e) => {
          if (e.key === "Escape") onClose();
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onClose();
          }
        }}
      />
      <div
        ref={drawerRef}
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby="drawer-title"
      >
        <div className="drawer__header">
          <h2 id="drawer-title" className="drawer__title">
            {job?.title ?? "Chi tiết công việc"}
          </h2>
          <button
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
            <div className="drawer__error">Không tải được chi tiết công việc.</div>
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
                    {job.work_mode ? workModeLabel(job.work_mode) : "—"}
                  </span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Lương</span>
                  <span className="meta__value">
                    {job.salary_min_vnd || job.salary_max_vnd
                      ? `${job.salary_min_vnd?.toLocaleString("vi-VN") ?? ""}${
                          job.salary_max_vnd
                            ? ` – ${job.salary_max_vnd.toLocaleString("vi-VN")}`
                            : ""
                        } VND${job.salary_negotiable ? " · thương lương" : ""}`
                      : "Thương lương"}
                  </span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Cấp bậc</span>
                  <span className="meta__value">{job.level ?? "—"}</span>
                </div>
                <div className="meta-item">
                  <span className="meta__label">Kinh nghiệm</span>
                  <span className="meta__value">
                    {job.exp_years_min != null && job.exp_years_max != null
                      ? `${job.exp_years_min}–${job.exp_years_max} năm`
                      : "—"}
                  </span>
                </div>
              </div>

              {job.skills.length > 0 && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Kỹ năng</h3>
                  <div className="skill-tags">
                    {job.skills.map((s) => (
                      <span key={s} className="skill-tag">{s}</span>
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

              {job.source_links.length > 0 && (
                <div className="drawer__section">
                  <h3 className="drawer__section-title">Nguồn gốc</h3>
                  <ul className="source-list">
                    {job.source_links.map((sl, i) => (
                      <li key={i} className="source-item">
                        <a
                          href={sl.url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="source-link"
                        >
                          {sl.source} → Mở trang gốc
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
      <span
        tabIndex={0}
        className="sr-only"
        dangerouslySetInnerHTML={{ __html: "" }}
      />
    </>
  );
}
