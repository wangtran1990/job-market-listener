import type { WorkMode } from "../api/types";

export const viNumberFormatter = new Intl.NumberFormat("vi-VN");

export const WORK_MODE_LABELS: Record<WorkMode, string> = {
  remote: "Remote",
  hybrid: "Hybrid",
  onsite: "On-site",
  unknown: "Khác",
};

export function formatWorkMode(mode: WorkMode | string | null | undefined): string {
  if (!mode) return "—";
  switch (mode) {
    case "remote":
      return WORK_MODE_LABELS.remote;
    case "hybrid":
      return WORK_MODE_LABELS.hybrid;
    case "onsite":
      return WORK_MODE_LABELS.onsite;
    case "unknown":
      return WORK_MODE_LABELS.unknown;
    default:
      return "—";
  }
}

export function formatSalaryVND(
  minVnd: number | null | undefined,
  maxVnd: number | null | undefined,
  negotiable = false,
): string {
  if (!minVnd && !maxVnd) return "Thương lượng";

  const min = minVnd ? viNumberFormatter.format(minVnd) : "";
  const max = maxVnd ? viNumberFormatter.format(maxVnd) : "";
  const range = min && max ? `${min} – ${max}` : min || max;

  if (negotiable) {
    return range ? `Thương lượng (${range} VND)` : "Thương lượng";
  }
  return `${range} VND`;
}

export function formatPercent(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return "0%";
  const rounded = Math.round(value * 10) / 10;
  return `${rounded}%`;
}
