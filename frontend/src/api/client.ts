import type {
  CrawlRunDTO,
  CrawlTriggerRequest,
  CrawlTriggerResponse,
  CVMatchFilterDTO,
  CVMatchResponse,
  ErrorResponse,
  FacetsResponse,
  HealthResponse,
  JobDetailDTO,
  JobsListResponse,
  JobsQueryParams,
  PipelineStatusResponse,
  RetryDeadResponse,
  SourceConfigDTO,
  SourcePatchRequest,
  TrendPeriod,
  TrendsSeriesResponse,
  TrendsSkillsResponse,
  TrendsSummaryResponse,
} from "./types";

export const ADMIN_TOKEN_STORAGE_KEY = "jml_admin_token";

export class APIError extends Error {
  readonly status: number;
  readonly code?: string;

  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "APIError";
    this.status = status;
    this.code = code;
  }
}

export function getAdminToken(): string | null {
  try {
    const token = sessionStorage.getItem(ADMIN_TOKEN_STORAGE_KEY);
    return token && token.trim().length > 0 ? token.trim() : null;
  } catch {
    return null;
  }
}

export function setAdminToken(token: string): void {
  try {
    const trimmed = token.trim();
    if (trimmed.length > 0) {
      sessionStorage.setItem(ADMIN_TOKEN_STORAGE_KEY, trimmed);
    } else {
      sessionStorage.removeItem(ADMIN_TOKEN_STORAGE_KEY);
    }
  } catch {
    // Ignore storage access errors in restricted environments.
  }
}

export function clearAdminToken(): void {
  try {
    sessionStorage.removeItem(ADMIN_TOKEN_STORAGE_KEY);
  } catch {
    // Ignore storage access errors in restricted environments.
  }
}

function isErrorResponse(value: unknown): value is ErrorResponse {
  return (
    typeof value === "object" &&
    value !== null &&
    "error" in value &&
    typeof (value as { error: unknown }).error === "string"
  );
}

function buildQuery(
  params: Record<string, string | number | boolean | undefined | null>,
): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const qs = search.toString();
  return qs ? `?${qs}` : "";
}

interface RequestOptions extends RequestInit {
  admin?: boolean;
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { admin = false, headers: initHeaders, ...rest } = options;
  const headers = new Headers(initHeaders);
  headers.set("Accept", "application/json");

  if (admin) {
    const token = getAdminToken();
    if (token) {
      headers.set("Authorization", `Bearer ${token}`);
    }
  }

  const res = await fetch(path, { ...rest, headers });

  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`;
    let code: string | undefined;
    try {
      const data: unknown = await res.json();
      if (isErrorResponse(data)) {
        message = data.error;
        code = data.code;
      }
    } catch {
      // Non-JSON error body; keep HTTP status text.
    }
    throw new APIError(res.status, message, code);
  }

  if (res.status === 204) {
    return undefined as T;
  }

  return (await res.json()) as T;
}

export function getHealth(signal?: AbortSignal): Promise<HealthResponse> {
  return request<HealthResponse>("/api/healthz", { signal });
}

export function getTrendsSummary(
  period: TrendPeriod,
  signal?: AbortSignal,
): Promise<TrendsSummaryResponse> {
  return request<TrendsSummaryResponse>(
    `/api/trends/summary${buildQuery({ period })}`,
    { signal },
  );
}

export function getTrendsSkills(
  period: TrendPeriod,
  limit?: number,
  role?: string,
  level?: string,
  signal?: AbortSignal,
): Promise<TrendsSkillsResponse> {
  return request<TrendsSkillsResponse>(
    `/api/trends/skills${buildQuery({ period, limit, role, level })}`,
    { signal },
  );
}

export function getTrendsSeries(
  period: TrendPeriod,
  signal?: AbortSignal,
): Promise<TrendsSeriesResponse> {
  return request<TrendsSeriesResponse>(
    `/api/trends/series${buildQuery({ period })}`,
    { signal },
  );
}

export function getJobs(
  params: JobsQueryParams = {},
  signal?: AbortSignal,
): Promise<JobsListResponse> {
  return request<JobsListResponse>(
    `/api/jobs${buildQuery({ ...params })}`,
    { signal },
  );
}

export function getJobDetail(
  id: number,
  signal?: AbortSignal,
): Promise<JobDetailDTO> {
  return request<JobDetailDTO>(`/api/jobs/${encodeURIComponent(id)}`, { signal });
}

export function getFacets(signal?: AbortSignal): Promise<FacetsResponse> {
  return request<FacetsResponse>("/api/facets", { signal });
}

export function matchCV(
  file: File,
  filters: CVMatchFilterDTO,
  signal?: AbortSignal,
): Promise<CVMatchResponse> {
  const form = new FormData();
  form.append("cv", file);
  form.append("filters", JSON.stringify(filters));

  return request<CVMatchResponse>("/api/cv/match", {
    method: "POST",
    body: form,
    signal,
  });
}

export function getCrawlRuns(
  limit?: number,
  signal?: AbortSignal,
): Promise<CrawlRunDTO[]> {
  return request<CrawlRunDTO[]>(
    `/api/crawl/runs${buildQuery({ limit })}`,
    { admin: true, signal },
  );
}

export interface CrawlTriggerResult extends CrawlTriggerResponse {
  httpStatus: number;
}

async function requestWithStatus<T>(
  path: string,
  options: RequestOptions = {},
): Promise<{ status: number; data: T | null }> {
  const { admin = false, headers: initHeaders, ...rest } = options;
  const headers = new Headers(initHeaders);
  headers.set("Accept", "application/json");

  if (admin) {
    const token = getAdminToken();
    if (token) {
      headers.set("Authorization", `Bearer ${token}`);
    }
  }

  const res = await fetch(path, { ...rest, headers });

  if (!res.ok) {
    let message = res.statusText || `HTTP ${res.status}`;
    let code: string | undefined;
    try {
      const data: unknown = await res.json();
      if (isErrorResponse(data)) {
        message = data.error;
        code = data.code;
      }
    } catch {
      // Non-JSON error body; keep HTTP status text.
    }
    throw new APIError(res.status, message, code);
  }

  if (res.status === 204) {
    return { status: res.status, data: null };
  }

  try {
    const data = (await res.json()) as T;
    return { status: res.status, data };
  } catch {
    return { status: res.status, data: null };
  }
}

export async function triggerCrawl(
  body: CrawlTriggerRequest = {},
  signal?: AbortSignal,
): Promise<CrawlTriggerResult> {
  const { status, data } = await requestWithStatus<CrawlTriggerResponse>(
    "/api/crawl/trigger",
    {
      method: "POST",
      admin: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      signal,
    },
  );
  return {
    started: data?.started ?? true,
    sources: data?.sources ?? body.sources ?? [],
    message: data?.message ?? (status === 202 ? "Crawl đã được kích hoạt chạy nền." : "Crawl đã được kích hoạt."),
    httpStatus: status,
  };
}

export function getPipelineStatus(
  signal?: AbortSignal,
): Promise<PipelineStatusResponse> {
  return request<PipelineStatusResponse>("/api/pipeline/status", {
    admin: true,
    signal,
  });
}

export function retryDeadJobs(): Promise<RetryDeadResponse> {
  return request<RetryDeadResponse>("/api/pipeline/retry-dead", {
    method: "POST",
    admin: true,
  });
}

export function getSources(signal?: AbortSignal): Promise<SourceConfigDTO[]> {
  return request<SourceConfigDTO[]>("/api/sources", { admin: true, signal });
}

export function patchSource(body: SourcePatchRequest): Promise<SourceConfigDTO> {
  return request<SourceConfigDTO>("/api/sources", {
    method: "PATCH",
    admin: true,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}
