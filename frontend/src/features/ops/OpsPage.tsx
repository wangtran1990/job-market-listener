import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import {
  APIError,
  clearAdminToken,
  getAdminToken,
  setAdminToken,
} from "../../api/client";
import {
  queryKeys,
  useCrawlRuns,
  useFeatures,
  usePipelineStatus,
  useRetryDead,
  useSources,
  useTriggerCrawl,
} from "../../api/queries";
import type {
  ActiveWorkerDTO,
  CrawlProgressDTO,
  CrawlRunDTO,
  PipelineProgressDTO,
  PipelineStatusResponse,
} from "../../api/types";
import { useToast } from "../../components/ui/Toast";
import {
  formatDuration,
  formatNextSchedule,
  formatTimeHMS,
  viNumberFormatter,
} from "../../utils/format";
import { SourceToggle } from "./SourceToggle";

const AUTO_REFRESH_MS = 3000;

const WORKER_STEP_LABELS: Record<string, string> = {
  extracting_llm: "Trích xuất LLM",
  extract: "Trích xuất LLM",
  extracting: "Trích xuất LLM",
  embedding: "Tạo vector",
  embed: "Tạo vector",
  deduplicating: "Khử trùng lặp",
  dedup: "Khử trùng lặp",
  tier3_llm: "Thẩm định AI Tier 3",
  tier3: "Thẩm định AI Tier 3",
  saving: "Lưu DB",
  save: "Lưu DB",
};

const SOURCE_LABELS: Record<string, string> = {
  itviec: "ITviec",
  vietnamworks: "VietnamWorks",
  topdev: "TopDev",
};

type StepStatus = "is-active" | "is-done" | "is-paused" | "is-idle";

function getWorkerStepLabel(step: string | null | undefined): string {
  if (!step) return "Đang xử lý";
  const normalized = step.trim().toLowerCase();
  return WORKER_STEP_LABELS[normalized] ?? step;
}

function getSourceLabel(source: string): string {
  const normalized = source.trim().toLowerCase();
  return SOURCE_LABELS[normalized] ?? source;
}

function getSourceBadgeModifier(source: string): string {
  const normalized = source.trim().toLowerCase();
  if (normalized === "itviec" || normalized === "vietnamworks" || normalized === "topdev") {
    return `source-badge--${normalized}`;
  }
  return "source-badge--default";
}

function computeElapsedSeconds(
  crawl: CrawlProgressDTO | undefined,
  progress: PipelineProgressDTO | undefined,
  dataUpdatedAt: number,
  nowMs: number,
  isLive: boolean,
): number | null {
  const lag =
    isLive && dataUpdatedAt > 0
      ? Math.max(0, Math.floor((nowMs - dataUpdatedAt) / 1000))
      : 0;

  if (crawl?.active) {
    const raw = crawl.elapsed_seconds;
    if (typeof raw === "number" && Number.isFinite(raw)) {
      return Math.max(0, Math.floor(raw) + lag);
    }
    if (crawl.started_at) {
      const started = Date.parse(crawl.started_at);
      if (!Number.isNaN(started)) {
        return Math.max(0, Math.floor((nowMs - started) / 1000));
      }
    }
    return lag;
  }

  if (progress?.active) {
    const raw = progress.elapsed_seconds;
    if (typeof raw === "number" && Number.isFinite(raw)) {
      return Math.max(0, Math.floor(raw) + lag);
    }
    if (progress.started_at) {
      const started = Date.parse(progress.started_at);
      if (!Number.isNaN(started)) {
        return Math.max(0, Math.floor((nowMs - started) / 1000));
      }
    }
    return lag;
  }

  const idleRaw = progress?.elapsed_seconds ?? crawl?.elapsed_seconds;
  if (typeof idleRaw === "number" && Number.isFinite(idleRaw) && idleRaw > 0) {
    return Math.floor(idleRaw);
  }
  return null;
}

function getWorkerElapsedSeconds(
  worker: ActiveWorkerDTO,
  isPipelineActive: boolean,
  dataUpdatedAt: number,
  nowMs: number,
): number {
  const lag =
    isPipelineActive && dataUpdatedAt > 0
      ? Math.max(0, Math.floor((nowMs - dataUpdatedAt) / 1000))
      : 0;
  if (typeof worker.elapsed_seconds === "number" && Number.isFinite(worker.elapsed_seconds)) {
    return Math.max(0, Math.floor(worker.elapsed_seconds) + lag);
  }
  if (worker.started_at) {
    const started = Date.parse(worker.started_at);
    if (!Number.isNaN(started)) {
      return Math.max(0, Math.floor((nowMs - started) / 1000));
    }
  }
  return lag;
}

function getRunDurationSeconds(
  run: CrawlRunDTO,
  runsUpdatedAt: number,
  nowMs: number,
): number | null {
  const hasDuration =
    typeof run.duration_seconds === "number" && Number.isFinite(run.duration_seconds);
  const base = hasDuration ? Math.max(0, Math.floor(run.duration_seconds)) : null;

  if (run.status === "running") {
    const lag =
      runsUpdatedAt > 0 ? Math.max(0, Math.floor((nowMs - runsUpdatedAt) / 1000)) : 0;
    if (base !== null && base > 0) {
      return base + lag;
    }
    if (run.started_at) {
      const started = Date.parse(run.started_at);
      if (!Number.isNaN(started)) {
        return Math.max(0, Math.floor((nowMs - started) / 1000));
      }
    }
    return base ?? lag;
  }

  if (base !== null) return base;
  if (run.started_at && run.finished_at) {
    const startMs = Date.parse(run.started_at);
    const endMs = Date.parse(run.finished_at);
    if (!Number.isNaN(startMs) && !Number.isNaN(endMs) && endMs >= startMs) {
      return Math.floor((endMs - startMs) / 1000);
    }
  }
  return null;
}

interface StepDefinition {
  key: string;
  index: number;
  title: string;
  detail: string;
  status: StepStatus;
}

function buildPipelineSteps(
  pipeline: PipelineStatusResponse | undefined,
  runsCount: number,
  enabledSourcesCount: number,
  totalSourcesCount: number,
): StepDefinition[] {
  const progress = pipeline?.progress;
  const crawl = pipeline?.crawl;
  const pipStage = (progress?.stage ?? "").trim().toLowerCase();
  const crawlStage = (crawl?.stage ?? "").trim().toLowerCase();
  const isBudgetPaused = pipStage === "budget_paused";
  const crawlActive = Boolean(crawl?.active) && crawlStage !== "draining_pipeline";
  const activeSources = crawl?.active_sources ?? [];

  const pending = pipeline?.pending ?? 0;
  const processing = pipeline?.processing ?? 0;
  const done = pipeline?.done ?? 0;
  const dedupPending = progress?.dedup_pending ?? 0;
  const dedupLinked = progress?.dedup_linked ?? 0;
  const canonicalCount = progress?.canonical_jobs_count ?? 0;
  const totalPostings =
    progress?.total_postings ??
    pending + processing + done + (pipeline?.failed ?? 0) + (pipeline?.dead ?? 0);

  // Step 1: Thu thập (Crawl)
  let crawlStatus: StepStatus = "is-idle";
  if (crawlActive || crawlStage === "crawling") {
    crawlStatus = "is-active";
  } else if (
    crawlStage === "draining_pipeline" ||
    (crawl?.total_sources != null &&
      crawl.total_sources > 0 &&
      crawl.completed_sources >= crawl.total_sources) ||
    totalPostings > 0 ||
    runsCount > 0
  ) {
    crawlStatus = "is-done";
  }

  let crawlDetail = "Chờ kích hoạt";
  if (crawlActive && activeSources.length > 0) {
    crawlDetail = `Đang cào: ${activeSources.map(getSourceLabel).join(", ")}`;
  } else if (crawl?.total_sources != null && crawl.total_sources > 0) {
    crawlDetail = `${crawl.completed_sources}/${crawl.total_sources} nguồn xong`;
  } else if (totalSourcesCount > 0) {
    crawlDetail = `${enabledSourcesCount}/${totalSourcesCount} nguồn bật`;
  }

  // Step 2: Trích xuất & Nhúng AI
  const isExtractStage = pipStage === "extracting" || pipStage === "recovering";
  let extractStatus: StepStatus = "is-idle";
  if (isBudgetPaused && (pending > 0 || processing > 0)) {
    extractStatus = "is-paused";
  } else if (
    progress?.active &&
    (isExtractStage || processing > 0 || (pending > 0 && pipStage !== "deduping"))
  ) {
    extractStatus = "is-active";
  } else if (
    pending === 0 &&
    processing === 0 &&
    (done > 0 || dedupPending > 0 || canonicalCount > 0)
  ) {
    extractStatus = "is-done";
  }
  const extractDetail = `Chờ: ${viNumberFormatter.format(pending)} · Đang chạy: ${viNumberFormatter.format(processing)}`;

  // Step 3: Khử trùng lặp (Dedup)
  let dedupStatus: StepStatus = "is-idle";
  if (isBudgetPaused && dedupPending > 0) {
    dedupStatus = "is-paused";
  } else if (
    progress?.active &&
    (pipStage === "deduping" || (dedupPending > 0 && pending === 0 && processing === 0))
  ) {
    dedupStatus = "is-active";
  } else if (
    dedupPending === 0 &&
    pending === 0 &&
    processing === 0 &&
    (canonicalCount > 0 || dedupLinked > 0 || done > 0)
  ) {
    dedupStatus = "is-done";
  }

  const dedupDetail = `Chờ dedup: ${viNumberFormatter.format(dedupPending)} · Đã gộp: ${viNumberFormatter.format(dedupLinked)}`;

  // Step 4: Hoàn tất
  const remaining = progress?.remaining_postings ?? pending + processing + dedupPending;
  let doneStatus: StepStatus = "is-idle";
  if (isBudgetPaused) {
    doneStatus = "is-paused";
  } else if (
    !crawl?.active &&
    !progress?.active &&
    remaining === 0 &&
    pending === 0 &&
    processing === 0 &&
    dedupPending === 0 &&
    (canonicalCount > 0 || done > 0)
  ) {
    doneStatus = "is-done";
  }

  return [
    {
      key: "crawl",
      index: 1,
      title: "Thu thập (Crawl)",
      detail: crawlDetail,
      status: crawlStatus,
    },
    {
      key: "extract",
      index: 2,
      title: "Trích xuất & Nhúng AI",
      detail: extractDetail,
      status: extractStatus,
    },
    {
      key: "dedup",
      index: 3,
      title: "Khử trùng lặp (Dedup)",
      detail: dedupDetail,
      status: dedupStatus,
    },
    {
      key: "done",
      index: 4,
      title: "Hoàn tất",
      detail: `${viNumberFormatter.format(canonicalCount)} job chuẩn hóa`,
      status: doneStatus,
    },
  ];
}

export function OpsPage() {
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const { inProcessCrawl, isLoading: featuresLoading } = useFeatures();
  const [adminToken, setAdminTokenState] = useState("");
  const [tokenSaved, setTokenSaved] = useState<boolean>(() => Boolean(getAdminToken()));
  const [autoRefreshOverride, setAutoRefreshOverride] = useState<boolean | null>(null);
  const [derivedAutoRefresh, setDerivedAutoRefresh] = useState(false);

  const effectiveAutoRefresh =
    tokenSaved && (autoRefreshOverride !== null ? autoRefreshOverride : derivedAutoRefresh);
  const refetchInterval: number | false = effectiveAutoRefresh ? AUTO_REFRESH_MS : false;

  const runsQuery = useCrawlRuns(20, { enabled: tokenSaved, refetchInterval });
  const pipelineQuery = usePipelineStatus({ enabled: tokenSaved, refetchInterval });
  const sourcesQuery = useSources({ enabled: tokenSaved });
  const triggerCrawl = useTriggerCrawl();
  const retryDead = useRetryDead();

  const runs = runsQuery.data ?? [];
  const pipeline = pipelineQuery.data;
  const progress = pipeline?.progress;
  const crawl = pipeline?.crawl;
  const sources = sourcesQuery.data ?? [];
  const llmUsage = pipeline?.llm_usage ?? [];
  const activeSources = crawl?.active_sources ?? [];
  const currentWorkers = progress?.current_items ?? [];

  const isWorkActive = Boolean(
    crawl?.active || progress?.active || (progress?.remaining_postings ?? 0) > 0,
  );
  const hasRunningCrawlRun = runs.some((r) => r.status === "running");
  const isLiveClockActive =
    tokenSaved && Boolean(crawl?.active || progress?.active || hasRunningCrawlRun);

  useEffect(() => {
    setDerivedAutoRefresh(isWorkActive);
  }, [isWorkActive]);

  const [nowMs, setNowMs] = useState<number>(() => Date.now());

  useEffect(() => {
    setNowMs(Date.now());
  }, [pipelineQuery.dataUpdatedAt, runsQuery.dataUpdatedAt]);

  useEffect(() => {
    if (!isLiveClockActive) return;
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, [isLiveClockActive]);

  const adminError = runsQuery.error ?? pipelineQuery.error ?? sourcesQuery.error;
  const isUnauthorized = adminError instanceof APIError && adminError.status === 401;

  const lastUpdatedAt = Math.max(
    pipelineQuery.dataUpdatedAt || 0,
    runsQuery.dataUpdatedAt || 0,
  );
  const isManualRefreshing =
    pipelineQuery.isFetching || runsQuery.isFetching || sourcesQuery.isFetching;

  const handleToggleAutoRefresh = () => {
    setAutoRefreshOverride(!effectiveAutoRefresh);
  };

  const handleManualRefresh = () => {
    if (!tokenSaved) return;
    void Promise.all([
      pipelineQuery.refetch(),
      runsQuery.refetch(),
      sourcesQuery.refetch(),
    ]);
  };

  const handleSaveToken = () => {
    const trimmed = adminToken.trim();
    if (!trimmed) return;
    setAdminToken(trimmed);
    setAdminTokenState("");
    setTokenSaved(true);
    void queryClient.invalidateQueries({ queryKey: ["crawl", "runs"] });
    void queryClient.invalidateQueries({ queryKey: queryKeys.pipelineStatus });
    void queryClient.invalidateQueries({ queryKey: queryKeys.sources });
    toast({
      type: "success",
      title: "Đã lưu ADMIN_TOKEN",
      message: "Token được lưu trong sessionStorage của phiên hiện tại.",
    });
  };

  const handleClearToken = () => {
    clearAdminToken();
    setAdminTokenState("");
    setTokenSaved(false);
    setAutoRefreshOverride(null);
    setDerivedAutoRefresh(false);
    queryClient.removeQueries({ queryKey: ["crawl", "runs"] });
    queryClient.removeQueries({ queryKey: queryKeys.pipelineStatus });
    queryClient.removeQueries({ queryKey: queryKeys.sources });
    toast({
      type: "info",
      title: "Đã xóa ADMIN_TOKEN khỏi phiên làm việc",
    });
  };

  const handleTriggerCrawl = async () => {
    if (!tokenSaved || triggerCrawl.isPending) return;
    try {
      const res = await triggerCrawl.mutateAsync({});
      const isAccepted = res.httpStatus === 202;
      toast({
        type: "success",
        title: isAccepted
          ? "Đã kích hoạt crawl chạy nền (202 Accepted)"
          : "Đã kích hoạt crawl",
        message: res.message || "Tiến trình crawl đang được thực thi.",
      });
    } catch (err) {
      if (err instanceof APIError && err.status === 409) {
        toast({
          type: "warning",
          title: "Crawl đang chạy (409 Conflict)",
          message:
            err.message ||
            "Hiện đã có tiến trình crawl đang hoạt động. Vui lòng chờ hoàn tất.",
        });
        return;
      }
      toast({
        type: "error",
        title: "Không thể kích hoạt crawl",
        message: err instanceof Error ? err.message : "Đã xảy ra lỗi không xác định.",
      });
    }
  };

  const handleRetryDead = async () => {
    if (!tokenSaved || retryDead.isPending) return;
    try {
      const res = await retryDead.mutateAsync();
      toast({
        type: "success",
        title: "Đã thử lại job dead",
        message: `Đã đưa ${res.retried} job vào hàng đợi xử lý lại.`,
      });
    } catch (err) {
      toast({
        type: "error",
        title: "Không thể thử lại job dead",
        message: err instanceof Error ? err.message : "Đã xảy ra lỗi không xác định.",
      });
    }
  };

  // Derived operational metrics
  const pendingCount = pipeline?.pending ?? 0;
  const processingCount = pipeline?.processing ?? 0;
  const doneCount = pipeline?.done ?? 0;
  const failedCount = pipeline?.failed ?? 0;
  const deadCount = pipeline?.dead ?? 0;
  const dedupPendingCount = progress?.dedup_pending ?? 0;
  const dedupLinkedCount = progress?.dedup_linked ?? 0;
  const dedupFailedCount = progress?.dedup_failed ?? 0;
  const canonicalJobsCount = progress?.canonical_jobs_count ?? 0;
  const totalCrawledCount =
    progress?.total_postings ??
    pendingCount + processingCount + doneCount + failedCount + deadCount;
  const errorTotalCount = failedCount + deadCount + dedupFailedCount;

  const tokensUsed = pipeline?.daily_tokens_used ?? 0;
  const tokenBudget = pipeline?.daily_token_budget ?? 0;
  const rawTokenPct = tokenBudget > 0 ? (tokensUsed / tokenBudget) * 100 : 0;
  const tokenPct = Math.max(0, Number.isFinite(rawTokenPct) ? rawTokenPct : 0);
  const tokenFillPct = Math.min(100, tokenPct);
  const tokenSeverityClass =
    tokenPct >= 95
      ? "budget-fill--danger"
      : tokenPct >= 80
        ? "budget-fill--warn"
        : "budget-fill--ok";

  // Live Progress derived values
  const isBudgetPaused = progress?.stage === "budget_paused";
  const progressTotal = progress?.total_postings ?? totalCrawledCount;
  const progressCompleted = progress?.completed_postings ?? 0;
  const progressRemaining =
    progress?.remaining_postings ??
    Math.max(0, progressTotal - progressCompleted);
  const rawProgressPct =
    progress?.progress_pct ??
    (progressTotal > 0 ? (progressCompleted / progressTotal) * 100 : 0);
  const progressPct = Math.max(
    0,
    Math.min(100, Number.isFinite(rawProgressPct) ? rawProgressPct : 0),
  );

  const elapsedSeconds = computeElapsedSeconds(
    crawl,
    progress,
    pipelineQuery.dataUpdatedAt,
    nowMs,
    isLiveClockActive,
  );
  const itemsPerMinute = progress?.items_per_minute ?? 0;
  const sessionProcessed = progress?.session_processed ?? 0;
  const sessionFailed = progress?.session_failed ?? 0;
  const showEta =
    (Boolean(progress?.active) || progressRemaining > 0) &&
    progress?.eta_seconds != null &&
    progress.eta_seconds > 0;
  const nextSchedule = formatNextSchedule(progress?.next_scheduled_crawl, nowMs);

  const enabledSourcesCount = sources.filter((s) => s.enabled).length;
  const steps = buildPipelineSteps(
    pipeline,
    runs.length,
    enabledSourcesCount,
    sources.length,
  );

  const liveStatusBadge = isBudgetPaused
    ? { label: "Tạm dừng (Hết budget)", cls: "live-badge--paused" }
    : crawl?.active && crawl.stage !== "draining_pipeline"
      ? { label: "Đang thu thập dữ liệu", cls: "live-badge--active" }
      : progress?.active
        ? { label: "Đang xử lý AI & Dedup", cls: "live-badge--active" }
        : progressRemaining > 0
          ? { label: "Còn tin chờ xử lý", cls: "live-badge--queued" }
          : { label: "Hệ thống rảnh", cls: "live-badge--idle" };

  return (
    <div className="page">
      <div className="page__header ops-page__header">
        <div>
          <h1 className="page__title">Hệ thống vận hành</h1>
          <p className="page__subtitle">
            Giám sát crawl, pipeline, mức tiêu thụ token LLM và quản lý nguồn dữ
            liệu.
          </p>
        </div>

        {/* Live refresh toolbar */}
        <div className="ops-live-controls" aria-label="Điều khiển cập nhật trực tiếp">
          <button
            type="button"
            className={`live-ctrl-btn ${effectiveAutoRefresh ? "live-ctrl-btn--on" : ""}`}
            aria-pressed={effectiveAutoRefresh}
            disabled={!tokenSaved}
            onClick={handleToggleAutoRefresh}
            title="Tự động làm mới dữ liệu mỗi 3 giây"
          >
            <span
              className={`live-dot ${effectiveAutoRefresh ? "live-dot--pulse" : ""}`}
              aria-hidden="true"
            />
            <span>Auto-refresh 3s: {effectiveAutoRefresh ? "Bật" : "Tắt"}</span>
          </button>

          <button
            type="button"
            className="live-ctrl-btn"
            disabled={!tokenSaved || isManualRefreshing}
            onClick={handleManualRefresh}
          >
            {isManualRefreshing ? "Đang tải…" : "Làm mới"}
          </button>

          <span className="ops-live-controls__time" title="Thời điểm cập nhật gần nhất">
            Cập nhật: <strong>{formatTimeHMS(lastUpdatedAt)}</strong>
          </span>
        </div>
      </div>

      {/* Admin token */}
      <div className="card ops__token-card">
        <div className="card__header">
          <span className="card__title">Xác thực quản trị</span>
        </div>
        <div className="card__body">
          {!tokenSaved ? (
            <>
              <span className="token-hint">
                Nhập ADMIN_TOKEN để truy cập các endpoint quản trị (chỉ lưu trong
                sessionStorage của tab hiện tại).
              </span>
              <form
                className="token-input-wrap"
                onSubmit={(e) => {
                  e.preventDefault();
                  handleSaveToken();
                }}
              >
                <input
                  type="password"
                  className="token-input"
                  value={adminToken}
                  onChange={(e) => setAdminTokenState(e.target.value)}
                  placeholder="ADMIN_TOKEN"
                  aria-label="ADMIN_TOKEN"
                  autoComplete="off"
                />
                <button
                  type="submit"
                  className="save-token-btn"
                  disabled={!adminToken.trim()}
                >
                  Lưu
                </button>
              </form>
            </>
          ) : (
            <div className="ops__token-saved-row">
              <span className="token-saved">
                ✓ Đã lưu ADMIN_TOKEN trong phiên làm việc.
              </span>
              <button
                type="button"
                className="save-token-btn"
                onClick={handleClearToken}
              >
                Xóa token
              </button>
            </div>
          )}
        </div>
      </div>

      {tokenSaved && adminError && (
        <div className="error-banner" role="alert">
          <span>
            {isUnauthorized
              ? "ADMIN_TOKEN không hợp lệ hoặc đã hết hạn (401 Unauthorized). Vui lòng xóa và nhập lại token."
              : `Không thể tải dữ liệu vận hành: ${adminError.message}`}
          </span>
          {isUnauthorized && (
            <button
              type="button"
              className="error-banner__retry"
              onClick={handleClearToken}
            >
              Nhập lại token
            </button>
          )}
        </div>
      )}

      {/* Live Progress Card */}
      <section className="card ops__live-card" aria-label="Tiến trình xử lý trực tiếp">
        <div className="card__header ops-live__header">
          <span className="card__title">Tiến trình xử lý trực tiếp (Live Progress)</span>
          {tokenSaved && (
            <span className={`live-badge ${liveStatusBadge.cls}`}>
              {liveStatusBadge.label}
            </span>
          )}
        </div>
        <div className="card__body ops-live__body">
          {!tokenSaved ? (
            <div className="ops-runs__empty">
              Nhập ADMIN_TOKEN để theo dõi tiến trình crawl, worker AI và lịch tự động.
            </div>
          ) : (
            <>
              {/* 4-step stepper */}
              <ol className="ops-stepper" aria-label="Các giai đoạn xử lý">
                {steps.map((step) => (
                  <li key={step.key} className={`ops-step ${step.status}`}>
                    <div className="ops-step__head">
                      <span className="ops-step__num" aria-hidden="true">
                        {step.status === "is-done" ? "✓" : step.index}
                      </span>
                      <span className="ops-step__title">{step.title}</span>
                    </div>
                    <span className="ops-step__detail">{step.detail}</span>
                  </li>
                ))}
              </ol>

              {/* Master Progress Bar */}
              <div className="ops-master-progress">
                <div className="ops-master-progress__top">
                  <div className="ops-master-progress__label">
                    <span>Tiến độ tổng:</span>
                    <strong>
                      {viNumberFormatter.format(progressCompleted)} /{" "}
                      {viNumberFormatter.format(progressTotal)}
                    </strong>
                    <span className="ops-master-progress__pct">
                      ({progressPct.toFixed(1)}%)
                    </span>
                  </div>
                  <div className="ops-master-progress__meta">
                    <span>
                      Còn lại:{" "}
                      <strong>{viNumberFormatter.format(progressRemaining)}</strong>
                    </span>
                    {isBudgetPaused && (
                      <span className="live-badge live-badge--paused">
                        Tạm dừng do hết budget
                      </span>
                    )}
                  </div>
                </div>
                <div
                  className="live-progress__track"
                  role="progressbar"
                  aria-label="Tiến độ xử lý tổng"
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={Math.round(progressPct)}
                >
                  <div
                    className={`live-progress__fill ${
                      isBudgetPaused
                        ? "live-progress__fill--paused"
                        : progressPct >= 100
                          ? "live-progress__fill--done"
                          : ""
                    }`}
                    style={{ width: `${progressPct}%` }}
                  />
                </div>
              </div>

              {/* 5 Operational Metrics */}
              <div className="ops-live-metrics">
                <div className="ops-live-metric">
                  <span className="ops-live-metric__label">Thời gian đã chạy</span>
                  <strong className="ops-live-metric__value">
                    {elapsedSeconds !== null ? formatDuration(elapsedSeconds) : "—"}
                  </strong>
                  <span className="ops-live-metric__sub">
                    {crawl?.active
                      ? "Đang thu thập"
                      : progress?.active
                        ? "Đang chạy pipeline"
                        : "Phiên gần nhất"}
                  </span>
                </div>

                <div className="ops-live-metric">
                  <span className="ops-live-metric__label">Tốc độ xử lý</span>
                  <strong className="ops-live-metric__value">
                    {itemsPerMinute > 0 ? `${itemsPerMinute.toFixed(1)} tin/phút` : "0 tin/phút"}
                  </strong>
                  <span className="ops-live-metric__sub">
                    đã xử lý {viNumberFormatter.format(sessionProcessed)} · lỗi{" "}
                    {viNumberFormatter.format(sessionFailed)} trong phiên
                  </span>
                </div>

                <div className="ops-live-metric">
                  <span className="ops-live-metric__label">Ước tính còn lại (ETA)</span>
                  <strong className="ops-live-metric__value">
                    {showEta ? `~${formatDuration(progress?.eta_seconds)}` : "—"}
                  </strong>
                  <span className="ops-live-metric__sub">
                    {showEta ? "Theo tốc độ hiện tại" : "Đang rảnh"}
                  </span>
                </div>

                <div className="ops-live-metric">
                  <span className="ops-live-metric__label">Workers đang chạy</span>
                  <strong className="ops-live-metric__value">
                    {progress?.active_workers ?? 0} / {progress?.worker_capacity ?? 0}
                  </strong>
                  <span className="ops-live-metric__sub">
                    {currentWorkers.length > 0
                      ? `${currentWorkers.length} item đang xử lý`
                      : "Không có worker bận"}
                  </span>
                </div>

                <div className="ops-live-metric">
                  <span className="ops-live-metric__label">Lịch crawl tự động kế tiếp</span>
                  <strong className="ops-live-metric__value">
                    {nextSchedule.timeLabel}
                  </strong>
                  <span className="ops-live-metric__sub">
                    {nextSchedule.countdownLabel ?? "Chưa cấu hình lịch"}
                  </span>
                </div>
              </div>

              {/* Active crawl sources */}
              {crawl?.active && (
                <div className="ops-active-sources">
                  <span className="ops-active-sources__label">Nguồn đang crawl:</span>
                  <div className="ops-active-sources__pills">
                    {activeSources.length > 0 ? (
                      activeSources.map((src) => (
                        <span
                          key={src}
                          className={`source-badge ${getSourceBadgeModifier(src)}`}
                        >
                          {getSourceLabel(src)}
                        </span>
                      ))
                    ) : (
                      <span className="ops-active-sources__empty">
                        Đang chuẩn bị danh sách nguồn…
                      </span>
                    )}
                  </div>
                </div>
              )}

              {/* Active worker items */}
              {currentWorkers.length > 0 && (
                <div className="ops-workers">
                  <div className="ops-workers__title">
                    Workers đang xử lý ({currentWorkers.length})
                  </div>
                  <ul className="ops-workers__list">
                    {currentWorkers.map((item) => {
                      const workerElapsed = getWorkerElapsedSeconds(
                        item,
                        Boolean(progress?.active),
                        pipelineQuery.dataUpdatedAt,
                        nowMs,
                      );
                      return (
                        <li
                          key={`${item.posting_id}-${item.step}`}
                          className="ops-worker-item"
                        >
                          <span className="ops-worker-item__id">#{item.posting_id}</span>
                          <span
                            className={`source-badge ${getSourceBadgeModifier(item.source)}`}
                          >
                            {getSourceLabel(item.source)}
                          </span>
                          <span className="ops-worker-item__title" title={item.title}>
                            {item.title || "(Chưa có tiêu đề)"}
                          </span>
                          <span className="ops-worker-item__step">
                            {getWorkerStepLabel(item.step)}
                          </span>
                          <span className="ops-worker-item__elapsed">
                            {formatDuration(workerElapsed)}
                          </span>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              )}

              {/* Last error warning box */}
              {progress?.last_error && (
                <div className="ops-last-error" role="status">
                  <div className="ops-last-error__head">
                    <strong>Cảnh báo lỗi gần nhất</strong>
                    {progress.last_error_at && (
                      <span className="ops-last-error__time">
                        {new Date(progress.last_error_at).toLocaleString("vi-VN")}
                      </span>
                    )}
                  </div>
                  <p className="ops-last-error__msg">{progress.last_error}</p>
                </div>
              )}
            </>
          )}
        </div>
      </section>

      {/* Pipeline status KPI grid + Token Budget */}
      <div className="ops-grid ops-grid--status">
        <KpiStat
          label="Tổng tin đã cào"
          value={viNumberFormatter.format(totalCrawledCount)}
          sub={`Hoàn tất extract: ${viNumberFormatter.format(doneCount)}`}
        />
        <KpiStat
          label="Chờ trích xuất"
          value={viNumberFormatter.format(pendingCount)}
        />
        <KpiStat
          label="Đang xử lý"
          value={viNumberFormatter.format(processingCount)}
        />
        <KpiStat
          label="Chờ dedup"
          value={viNumberFormatter.format(dedupPendingCount)}
        />
        <KpiStat
          label="Job chuẩn hóa"
          value={viNumberFormatter.format(canonicalJobsCount)}
          sub={`đã gộp ${viNumberFormatter.format(dedupLinkedCount)} tin trùng`}
        />
        <KpiStat
          label="Lỗi / Dead"
          value={viNumberFormatter.format(errorTotalCount)}
          sub={
            errorTotalCount > 0
              ? `Extract: ${failedCount} · Dead: ${deadCount} · Dedup: ${dedupFailedCount}`
              : "Không có lỗi"
          }
        />
        <div className="kpi-stat kpi-stat--budget">
          <div className="kpi-stat__budget-head">
            <span className="kpi-stat__label">Token LLM hôm nay</span>
            <span className={`kpi-stat__budget-pct ${tokenSeverityClass}`}>
              {tokenBudget > 0 ? `${tokenPct.toFixed(1)}%` : "Không giới hạn"}
            </span>
          </div>
          <div className="kpi-stat__value">
            {viNumberFormatter.format(tokensUsed)}
            <span className="kpi-stat__budget-cap">
              {" "}
              / {viNumberFormatter.format(tokenBudget)}
            </span>
          </div>
          <div
            className="budget-track"
            role="progressbar"
            aria-label="Mức sử dụng ngân sách token LLM hôm nay"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(tokenFillPct)}
          >
            <div
              className={`budget-fill ${tokenSeverityClass}`}
              style={{ width: `${tokenFillPct}%` }}
            />
          </div>
        </div>
      </div>

      {/* Actions */}
      <div className="card ops__actions">
        <div className="card__header">
          <span className="card__title">Hành động quản trị</span>
        </div>
        <div className="card__body ops__actions-body">
          <div className="ops__actions-row">
            {inProcessCrawl && (
              <button
                type="button"
                className="action-btn action-btn--trigger"
                disabled={!tokenSaved || triggerCrawl.isPending}
                onClick={() => void handleTriggerCrawl()}
              >
                {triggerCrawl.isPending ? "Đang kích hoạt…" : "Kích hoạt crawl"}
              </button>
            )}
            <button
              type="button"
              className="action-btn action-btn--retry"
              disabled={!tokenSaved || retryDead.isPending}
              onClick={() => void handleRetryDead()}
            >
              {retryDead.isPending ? "Đang xử lý…" : "Thử lại job dead"}
            </button>
          </div>
          {!featuresLoading && !inProcessCrawl && (
            <span className="action-hint">
              Crawl được lên lịch tự động qua GitHub Actions ở chế độ web-only.
            </span>
          )}
          {!tokenSaved && (
            <span className="action-hint admin-hint">
              Cần lưu ADMIN_TOKEN trước khi thực hiện hành động quản trị.
            </span>
          )}
        </div>
      </div>

      {/* Sources */}
      <div className="card ops__sources">
        <div className="card__header">
          <span className="card__title">Nguồn dữ liệu</span>
        </div>
        <div className="card__body ops__sources-body">
          {!tokenSaved ? (
            <div className="ops-runs__empty">
              Nhập ADMIN_TOKEN để xem và cấu hình nguồn dữ liệu.
            </div>
          ) : sourcesQuery.isLoading ? (
            <div className="ops-runs__empty">Đang tải danh sách nguồn…</div>
          ) : sources.length === 0 ? (
            <div className="ops-runs__empty">Chưa có cấu hình nguồn dữ liệu.</div>
          ) : (
            sources.map((s) => <SourceToggle key={s.source} source={s} />)
          )}
        </div>
      </div>

      {/* Crawl runs history */}
      <div className="card ops__runs">
        <div className="card__header">
          <span className="card__title">Lịch sử crawl runs</span>
        </div>
        <div className="card__body ops__runs-body">
          <table className="ops-runs-table">
            <thead>
              <tr>
                <th scope="col">#</th>
                <th scope="col">Nguồn</th>
                <th scope="col">Trạng thái</th>
                <th scope="col">Bắt đầu</th>
                <th scope="col">Thời lượng</th>
                <th scope="col">Đã lấy</th>
                <th scope="col">Lấy mới</th>
                <th scope="col">Cập nhật</th>
                <th scope="col">Bỏ qua</th>
                <th scope="col">Thất bại</th>
                <th scope="col">Lỗi</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => {
                const runDuration = getRunDurationSeconds(
                  r,
                  runsQuery.dataUpdatedAt,
                  nowMs,
                );
                return (
                  <tr key={r.id} className="ops-runs__row">
                    <td data-label="#" className="ops-runs__id">
                      #{r.id}
                    </td>
                    <td data-label="Nguồn" className="ops-runs__cell">
                      {r.source}
                    </td>
                    <td data-label="Trạng thái" className="ops-runs__cell">
                      <span className={`run-status run-status--${r.status}`}>
                        {r.status}
                      </span>
                    </td>
                    <td data-label="Bắt đầu" className="ops-runs__cell">
                      {r.started_at?.slice(0, 16) ?? "—"}
                    </td>
                    <td
                      data-label="Thời lượng"
                      className={`ops-runs__cell ops-runs__duration ${
                        r.status === "running" ? "ops-runs__duration--live" : ""
                      }`}
                    >
                      {formatDuration(runDuration)}
                    </td>
                    <td data-label="Đã lấy" className="ops-runs__cell">
                      {r.fetched_count}
                    </td>
                    <td data-label="Lấy mới" className="ops-runs__cell">
                      {r.new_count}
                    </td>
                    <td data-label="Cập nhật" className="ops-runs__cell">
                      {r.updated_count}
                    </td>
                    <td data-label="Bỏ qua" className="ops-runs__cell">
                      {r.skipped_count}
                    </td>
                    <td data-label="Thất bại" className="ops-runs__cell">
                      {r.failed_count}
                    </td>
                    <td
                      data-label="Lỗi"
                      className="ops-runs__cell ops-runs__error"
                      title={r.error_summary ?? undefined}
                    >
                      {r.error_summary ?? "—"}
                    </td>
                  </tr>
                );
              })}
              {!tokenSaved ? (
                <tr>
                  <td colSpan={11} className="ops-runs__empty">
                    Nhập ADMIN_TOKEN để xem lịch sử crawl.
                  </td>
                </tr>
              ) : runsQuery.isLoading ? (
                <tr>
                  <td colSpan={11} className="ops-runs__empty">
                    Đang tải lịch sử crawl…
                  </td>
                </tr>
              ) : runs.length === 0 ? (
                <tr>
                  <td colSpan={11} className="ops-runs__empty">
                    Chưa có lịch sử crawl.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </div>

      {/* LLM usage by day */}
      <div className="card ops__llm">
        <div className="card__header">
          <span className="card__title">Mức tiêu thụ token LLM theo ngày</span>
        </div>
        <div className="card__body ops__llm-body">
          <table className="ops-llm-table">
            <thead>
              <tr>
                <th scope="col">Ngày</th>
                <th scope="col">Mục đích</th>
                <th scope="col">Mô hình</th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Prompt tokens
                </th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Completion tokens
                </th>
                <th scope="col" style={{ textAlign: "right" }}>
                  Yêu cầu
                </th>
              </tr>
            </thead>
            <tbody>
              {llmUsage.map((u) => (
                <tr
                  key={`${u.day}-${u.purpose}-${u.model}`}
                  className="ops-llm__row"
                >
                  <td data-label="Ngày" className="ops-llm__cell">
                    {u.day}
                  </td>
                  <td data-label="Mục đích" className="ops-llm__cell">
                    {u.purpose}
                  </td>
                  <td data-label="Mô hình" className="ops-llm__cell">
                    {u.model}
                  </td>
                  <td
                    data-label="Prompt tokens"
                    className="ops-llm__cell ops-llm__num"
                  >
                    {viNumberFormatter.format(u.prompt_tokens)}
                  </td>
                  <td
                    data-label="Completion tokens"
                    className="ops-llm__cell ops-llm__num"
                  >
                    {viNumberFormatter.format(u.completion_tokens)}
                  </td>
                  <td data-label="Yêu cầu" className="ops-llm__cell ops-llm__num">
                    {viNumberFormatter.format(u.requests)}
                  </td>
                </tr>
              ))}
              {!tokenSaved ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Nhập ADMIN_TOKEN để xem mức tiêu thụ LLM.
                  </td>
                </tr>
              ) : pipelineQuery.isLoading ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Đang tải dữ liệu sử dụng LLM…
                  </td>
                </tr>
              ) : llmUsage.length === 0 ? (
                <tr>
                  <td colSpan={6} className="ops-llm__empty">
                    Chưa có dữ liệu sử dụng LLM.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

function KpiStat({
  label,
  value,
  sub,
}: {
  label: string;
  value: number | string;
  sub?: string;
}) {
  return (
    <div className="kpi-stat">
      <span className="kpi-stat__label">{label}</span>
      <div className="kpi-stat__value">{value}</div>
      {sub && <span className="kpi-stat__sub">{sub}</span>}
    </div>
  );
}
