import type { CVMatchItemDTO } from "../../api/types";
import { formatSalaryVND, formatWorkMode } from "../../utils/format";
import { getSafeExternalUrl } from "../../utils/url";

interface MatchCardProps {
  item: CVMatchItemDTO;
  index: number;
}

export function MatchCard({ item, index }: MatchCardProps) {
  const { job, match_score, match_reasons, skill_gaps, cv_suggestions, source_links } = item;
  const scorePct = Math.round(Math.max(0, Math.min(100, match_score)));

  const safeLinks = source_links.flatMap((sl, i) => {
    const href = getSafeExternalUrl(sl.url);
    return href ? [{ key: `${sl.source}-${i}`, source: sl.source, href }] : [];
  });

  return (
    <article className="match-card" aria-label={`Kết quả ${index + 1}: ${job.title}`}>
      <div className="match-card__header">
        <div className="match-card__rank">#{index + 1}</div>
        <div className="match-card__score">
          <span className="score-value">{scorePct}%</span>
          <span className="score-label">độ khớp</span>
        </div>
      </div>
      <div className="match-card__body">
        <h3 className="match-card__title">{job.title}</h3>
        <div className="match-card__meta">
          <span className="meta-chip">{job.company}</span>
          {job.city && <span className="meta-chip">{job.city}</span>}
          {job.work_mode && (
            <span className="meta-chip badge match-card__badge">
              {formatWorkMode(job.work_mode)}
            </span>
          )}
        </div>
        <div className="match-card__salary">
          {formatSalaryVND(job.salary_min_vnd, job.salary_max_vnd, job.salary_negotiable)}
        </div>

        {match_reasons.length > 0 && (
          <div className="match-card__section">
            <h4 className="match-card__section-title">Lý do khớp</h4>
            <ul className="reason-list">
              {match_reasons.map((r, i) => (
                <li key={i} className="reason-item">
                  <span className="reason-dot" /> {r}
                </li>
              ))}
            </ul>
          </div>
        )}

        {skill_gaps.length > 0 && (
          <div className="match-card__section">
            <h4 className="match-card__section-title">Kỹ năng cần bổ sung</h4>
            <div className="gap-tags">
              {skill_gaps.map((g) => (
                <span key={g} className="gap-tag">
                  {g}
                </span>
              ))}
            </div>
          </div>
        )}

        {cv_suggestions.length > 0 && (
          <div className="match-card__section">
            <h4 className="match-card__section-title">Gợi ý cho CV</h4>
            <ul className="suggestion-list">
              {cv_suggestions.map((s, i) => (
                <li key={i} className="suggestion-item">
                  {s}
                </li>
              ))}
            </ul>
          </div>
        )}

        {safeLinks.length > 0 && (
          <div className="match-card__section match-card__sources">
            <h4 className="match-card__section-title">Nguồn</h4>
            <ul className="source-list">
              {safeLinks.map((sl) => (
                <li key={sl.key} className="source-item">
                  <a
                    href={sl.href}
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
      </div>
    </article>
  );
}
