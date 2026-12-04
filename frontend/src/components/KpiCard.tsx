interface KpiCardProps {
  title: string;
  value: string | number;
  change?: { value: number; label: string };
  sublabel?: string;
}

export function KpiCard({
  title,
  value,
  change,
  sublabel,
}: KpiCardProps) {
  const up = change && change.value >= 0;
  return (
    <div className="kpi-card">
      <div className="kpi-card__head">
        <span className="kpi-card__title">{title}</span>
        {sublabel && <span className="kpi-card__sublabel">{sublabel}</span>}
      </div>
      <div className="kpi-card__value">{value}</div>
      {change && (
        <div
          className={`kpi-card__change ${up ? "kpi-card__change--up" : "kpi-card__change--down"}`}
          aria-label={change.label}
        >
          {up ? "▲" : "▼"} {Math.abs(change.value)}% {change.label}
        </div>
      )}
    </div>
  );
}
