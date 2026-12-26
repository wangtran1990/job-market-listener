export type TrendPeriod = "week" | "month" | "year";
export type WorkMode = "remote" | "hybrid" | "onsite" | "unknown";
export type SalaryCurrency = "VND" | "USD";
export type CrawlRunStatus = "running" | "success" | "partial" | "failed";
export type PostedWithinDays = 7 | 14 | 30;

export interface HealthFeatures {
  cv_match: boolean;
  in_process_crawl: boolean;
}

export interface HealthResponse {
  status: string;
  db: string;
  features?: HealthFeatures;
}

export interface TrendsSummaryResponse {
  period: TrendPeriod;
  current_jobs: number;
  prev_jobs: number;
  pct_change: number | null;
  avg_salary_vnd: number | null;
  prev_avg_salary_vnd: number | null;
  remote_ratio: number;
  hybrid_ratio: number;
  onsite_ratio: number;
}

export interface SkillTrendItem {
  skill: string;
  current_count: number;
  prev_count: number;
  pct_change: number | null;
}

export interface TrendsSkillsResponse {
  period: TrendPeriod;
  items: SkillTrendItem[];
}

export interface TrendSeriesPoint {
  period: string;
  job_count: number;
  avg_salary_vnd: number | null;
}

export interface TrendsSeriesResponse {
  period: TrendPeriod;
  points: TrendSeriesPoint[];
}

export interface SourceLinkDTO {
  source: string;
  url: string;
}

/** Normalized job metrics only (never raw JD text). */
export interface JobSummaryDTO {
  id: number;
  title: string;
  company: string;
  role: string | null;
  level: string | null;
  skills: string[];
  salary_min_vnd: number | null;
  salary_max_vnd: number | null;
  salary_negotiable: boolean;
  city: string | null;
  work_mode: WorkMode | null;
  sources: string[];
  posted_at: string | null;
  last_seen_at: string;
}

/** Normalized job metrics and original source links (never raw JD text). */
export interface JobDetailDTO extends JobSummaryDTO {
  salary_min: number | null;
  salary_max: number | null;
  salary_currency: SalaryCurrency | null;
  district: string | null;
  exp_years_min: number | null;
  exp_years_max: number | null;
  language_req: string[];
  domain: string | null;
  summary: string | null;
  first_seen_at: string;
  source_links: SourceLinkDTO[];
}

export interface JobsListResponse {
  items: JobSummaryDTO[];
  total: number;
  page: number;
  page_size: number;
}

export interface JobsQueryParams {
  q?: string;
  city?: string;
  role?: string;
  level?: string;
  work_mode?: WorkMode;
  source?: string;
  skill?: string;
  min_salary?: number;
  posted_within?: number;
  sort?: string;
  page?: number;
  page_size?: number;
}

export interface FacetsResponse {
  cities: string[];
  roles: string[];
  levels: string[];
  sources: string[];
  work_modes: WorkMode[];
  skills: string[];
}

export interface CVMatchFilterDTO {
  posted_within: PostedWithinDays;
  city?: string;
  work_mode?: WorkMode;
  level?: string;
  role?: string;
  source?: string;
  min_salary?: number;
}

export interface CVMatchItemDTO {
  job: JobSummaryDTO;
  match_score: number;
  match_reasons: string[];
  skill_gaps: string[];
  cv_suggestions: string[];
  source_links: SourceLinkDTO[];
}

export interface CVMatchResponse {
  filters: CVMatchFilterDTO;
  candidate_count: number;
  items: CVMatchItemDTO[];
}

export interface CrawlRunDTO {
  id: number;
  source: string;
  status: CrawlRunStatus;
  started_at: string;
  finished_at: string | null;
  duration_seconds: number;
  fetched_count: number;
  new_count: number;
  updated_count: number;
  skipped_count: number;
  failed_count: number;
  error_summary: string | null;
}

export interface CrawlTriggerRequest {
  sources?: string[];
}

export interface CrawlTriggerResponse {
  started: boolean;
  sources: string[];
  message: string;
}

export interface LLMUsageDTO {
  day: string;
  purpose: string;
  model: string;
  prompt_tokens: number;
  completion_tokens: number;
  requests: number;
}

export interface ActiveWorkerDTO {
  posting_id: number;
  source: string;
  title: string;
  step: string;
  started_at: string;
  elapsed_seconds: number;
}

export interface CrawlProgressDTO {
  active: boolean;
  stage: string;
  started_at: string | null;
  elapsed_seconds: number;
  total_sources: number;
  completed_sources: number;
  active_sources: string[];
  last_finished_at: string | null;
}

export interface PipelineProgressDTO {
  active: boolean;
  stage: string;
  total_postings: number;
  completed_postings: number;
  remaining_postings: number;
  dedup_pending: number;
  dedup_linked: number;
  dedup_failed: number;
  canonical_jobs_count: number;
  progress_pct: number;
  started_at: string | null;
  elapsed_seconds: number;
  last_finished_at: string | null;
  session_processed: number;
  session_failed: number;
  items_per_minute: number;
  eta_seconds: number | null;
  active_workers: number;
  worker_capacity: number;
  current_items: ActiveWorkerDTO[];
  last_error: string | null;
  last_error_at: string | null;
  next_scheduled_crawl: string | null;
  server_time: string;
}

export interface PipelineStatusResponse {
  pending: number;
  processing: number;
  done: number;
  failed: number;
  dead: number;
  daily_tokens_used: number;
  daily_token_budget: number;
  llm_usage: LLMUsageDTO[];
  progress?: PipelineProgressDTO;
  crawl?: CrawlProgressDTO;
}

export interface RetryDeadResponse {
  retried: number;
}

export interface SourceConfigDTO {
  source: string;
  enabled: boolean;
  updated_at: string;
}

export interface SourcePatchRequest {
  source: string;
  enabled: boolean;
}

export interface ErrorResponse {
  error: string;
  code?: string;
}
