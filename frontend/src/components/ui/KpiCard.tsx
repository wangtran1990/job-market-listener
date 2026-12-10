interface KpiCardProps {
  title: string;
  value: string | number;
  change?: { value: number; label: string };
  sublabel?: string;
}

export function KpiCard({ title, value, change, sublabel }: KpiCardProps) {
  const up = change != null && change.value >= 0;
  const formattedChange =
    change != null ? Math.round(Math.abs(change.value) * 10) / 10 : null;

  return (
    <div className="kpi-card">
      <div className="kpi-card__head">
        <span className="kpi-card__title">{title}</span>
        {sublabel && <span className="kpi-card__sublabel">{sublabel}</span>}
      </div>
      <div className="kpi-card__value">{value}</div>
      {change && formattedChange !== null && (
        <div
          className={`kpi-card__change ${up ? "kpi-card__change--up" : "kpi-card__change--down"}`}
          aria-label={change.label}
        >
          {up ? "▲" : "▼"} {formattedChange}% {change.label}
        </div>
      )}
    </div>
  );
}
