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

export const SOURCE_LABELS: Record<string, string> = {
  itviec: "ITviec",
  vietnamworks: "VietnamWorks",
  topdev: "TopDev",
  greenhouse: "Greenhouse",
  smartrecruiters: "SmartRecruiters",
  ashby: "Ashby",
};

const KNOWN_SOURCE_BADGES = new Set<string>([
  "itviec",
  "vietnamworks",
  "topdev",
  "greenhouse",
  "smartrecruiters",
  "ashby",
]);

export function getSourceLabel(source: string | null | undefined): string {
  if (!source) return "—";
  const normalized = source.trim().toLowerCase();
  return SOURCE_LABELS[normalized] ?? source;
}

export function getSourceBadgeModifier(source: string | null | undefined): string {
  if (!source) return "source-badge--default";
  const normalized = source.trim().toLowerCase();
  if (KNOWN_SOURCE_BADGES.has(normalized)) {
    return `source-badge--${normalized}`;
  }
  return "source-badge--default";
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

/** Formats duration in seconds as `14s`, `2m 08s`, or `1h 05m`. */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds == null || !Number.isFinite(seconds) || seconds < 0) return "—";
  const total = Math.floor(seconds);
  if (total < 60) return `${total}s`;

  const hours = Math.floor(total / 3600);
  const mins = Math.floor((total % 3600) / 60);
  const secs = total % 60;

  if (hours > 0) {
    return `${hours}h ${String(mins).padStart(2, "0")}m`;
  }
  return `${mins}m ${String(secs).padStart(2, "0")}s`;
}

/** Formats epoch ms as local `HH:mm:ss`. */
export function formatTimeHMS(epochMs: number | null | undefined): string {
  if (epochMs == null || !Number.isFinite(epochMs) || epochMs <= 0) return "—";
  const d = new Date(epochMs);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString("vi-VN", {
    hour12: false,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

/** Formats an ISO timestamp as local `HH:mm dd/MM` and optional relative countdown (`còn Xh Ym`). */
export function formatNextSchedule(
  iso: string | null | undefined,
  nowMs: number,
): { timeLabel: string; countdownLabel: string | null } {
  if (!iso) return { timeLabel: "—", countdownLabel: null };
  const targetMs = Date.parse(iso);
  if (Number.isNaN(targetMs)) return { timeLabel: "—", countdownLabel: null };

  const d = new Date(targetMs);
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  const mo = String(d.getMonth() + 1).padStart(2, "0");
  const timeLabel = `${hh}:${mm} ${dd}/${mo}`;

  const diffSec = Math.floor((targetMs - nowMs) / 1000);
  if (diffSec <= 0) {
    return { timeLabel, countdownLabel: "sắp chạy" };
  }
  const totalMins = Math.ceil(diffSec / 60);
  const days = Math.floor(totalMins / (60 * 24));
  const hours = Math.floor((totalMins % (60 * 24)) / 60);
  const mins = totalMins % 60;

  if (days > 0) {
    return { timeLabel, countdownLabel: `còn ${days}d ${hours}h` };
  }
  if (hours > 0) {
    return { timeLabel, countdownLabel: `còn ${hours}h ${mins}m` };
  }
  return { timeLabel, countdownLabel: `còn ${mins}m` };
}
