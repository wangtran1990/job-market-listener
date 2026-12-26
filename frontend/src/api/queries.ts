import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  type APIError,
  type CrawlTriggerResult,
  getCrawlRuns,
  getFacets,
  getHealth,
  getJobDetail,
  getJobs,
  getPipelineStatus,
  getSources,
  getTrendsSeries,
  getTrendsSkills,
  getTrendsSummary,
  matchCV,
  patchSource,
  retryDeadJobs,
  triggerCrawl,
} from "./client";
import type {
  CrawlRunDTO,
  CrawlTriggerRequest,
  CVMatchFilterDTO,
  CVMatchResponse,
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

export const queryKeys = {
  health: ["health"] as const,
  trendsSummary: (period: TrendPeriod) => ["trends", "summary", period] as const,
  trendsSkills: (period: TrendPeriod, limit: number, role?: string, level?: string) =>
    ["trends", "skills", period, limit, role ?? "", level ?? ""] as const,
  trendsSeries: (period: TrendPeriod) => ["trends", "series", period] as const,
  jobs: (params: JobsQueryParams) => ["jobs", params] as const,
  jobDetail: (id: number | null) => ["jobs", "detail", id] as const,
  facets: ["facets"] as const,
  crawlRuns: (limit: number) => ["crawl", "runs", limit] as const,
  pipelineStatus: ["pipeline", "status"] as const,
  sources: ["sources"] as const,
};

export function useHealth() {
  return useQuery<HealthResponse, APIError>({
    queryKey: queryKeys.health,
    queryFn: ({ signal }) => getHealth(signal),
    staleTime: 5 * 60 * 1000,
    retry: 1,
  });
}

export interface FeatureFlags {
  cvMatch: boolean;
  inProcessCrawl: boolean;
  isLoading: boolean;
}

export function useFeatures(): FeatureFlags {
  const { data, isLoading } = useHealth();
  return {
    cvMatch: isLoading ? false : (data?.features?.cv_match ?? true),
    inProcessCrawl: isLoading ? false : (data?.features?.in_process_crawl ?? true),
    isLoading,
  };
}

export function useTrendsSummary(period: TrendPeriod) {
  return useQuery<TrendsSummaryResponse, APIError>({
    queryKey: queryKeys.trendsSummary(period),
    queryFn: ({ signal }) => getTrendsSummary(period, signal),
  });
}

export function useTrendsSkills(
  period: TrendPeriod,
  limit = 15,
  role?: string,
  level?: string,
) {
  return useQuery<TrendsSkillsResponse, APIError>({
    queryKey: queryKeys.trendsSkills(period, limit, role, level),
    queryFn: ({ signal }) => getTrendsSkills(period, limit, role, level, signal),
  });
}

export function useTrendsSeries(period: TrendPeriod) {
  return useQuery<TrendsSeriesResponse, APIError>({
    queryKey: queryKeys.trendsSeries(period),
    queryFn: ({ signal }) => getTrendsSeries(period, signal),
  });
}

export function useJobs(params: JobsQueryParams = {}) {
  return useQuery<JobsListResponse, APIError>({
    queryKey: queryKeys.jobs(params),
    queryFn: ({ signal }) => getJobs(params, signal),
  });
}

export function useJobDetail(id: number | null) {
  return useQuery<JobDetailDTO, APIError>({
    queryKey: queryKeys.jobDetail(id),
    queryFn: ({ signal }) => getJobDetail(id as number, signal),
    enabled: id !== null && id > 0,
  });
}

export function useFacets() {
  return useQuery<FacetsResponse, APIError>({
    queryKey: queryKeys.facets,
    queryFn: ({ signal }) => getFacets(signal),
    staleTime: 5 * 60_000,
  });
}

export interface CVMatchVariables {
  file: File;
  filters: CVMatchFilterDTO;
  signal?: AbortSignal;
}

export function useCVMatch() {
  return useMutation<CVMatchResponse, APIError, CVMatchVariables>({
    mutationFn: ({ file, filters, signal }) => matchCV(file, filters, signal),
  });
}

export interface AdminQueryOptions {
  enabled?: boolean;
  refetchInterval?: number | false;
}

export function useCrawlRuns(limit = 20, options?: AdminQueryOptions) {
  return useQuery<CrawlRunDTO[], APIError>({
    queryKey: queryKeys.crawlRuns(limit),
    queryFn: ({ signal }) => getCrawlRuns(limit, signal),
    enabled: options?.enabled ?? true,
    refetchInterval: options?.refetchInterval ?? false,
  });
}

export function useTriggerCrawl() {
  const qc = useQueryClient();
  return useMutation<CrawlTriggerResult, APIError, CrawlTriggerRequest | undefined>({
    mutationFn: (body) => triggerCrawl(body),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["crawl", "runs"] });
      void qc.invalidateQueries({ queryKey: queryKeys.pipelineStatus });
    },
  });
}

export function usePipelineStatus(options?: AdminQueryOptions) {
  return useQuery<PipelineStatusResponse, APIError>({
    queryKey: queryKeys.pipelineStatus,
    queryFn: ({ signal }) => getPipelineStatus(signal),
    enabled: options?.enabled ?? true,
    refetchInterval: options?.refetchInterval ?? false,
  });
}

export function useRetryDead() {
  const qc = useQueryClient();
  return useMutation<RetryDeadResponse, APIError, void>({
    mutationFn: () => retryDeadJobs(),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: queryKeys.pipelineStatus });
    },
  });
}

export function useSources(options?: AdminQueryOptions) {
  return useQuery<SourceConfigDTO[], APIError>({
    queryKey: queryKeys.sources,
    queryFn: ({ signal }) => getSources(signal),
    enabled: options?.enabled ?? true,
  });
}

export function usePatchSource() {
  const qc = useQueryClient();
  return useMutation<SourceConfigDTO, APIError, SourcePatchRequest>({
    mutationFn: (body) => patchSource(body),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: queryKeys.sources });
    },
  });
}
