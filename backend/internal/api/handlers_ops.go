// Package api provides HTTP ops handlers (§6.1).
package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"job-market-listener/backend/internal/pipeline"
	"job-market-listener/backend/internal/runner"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

const maxCrawlRunsLimit = 200

// handleHealthz GET /api/healthz
func (a *App) handleHealthz(w http.ResponseWriter, r *http.Request) {
	features := a.healthFeatures()
	var err error
	if a.ops != nil && a.ops.ping != nil {
		err = a.ops.ping(r.Context())
	} else {
		err = a.Store.Ping(r.Context())
	}
	if err != nil {
		a.log().Error("healthz ping failed", "error", err)
		respondJSON(w, http.StatusServiceUnavailable, HealthResponse{Status: "degraded", DB: "unavailable", Features: features})
		return
	}
	respondJSON(w, http.StatusOK, HealthResponse{Status: "ok", DB: "ok", Features: features})
}

// handleCrawlRuns GET /api/crawl/runs
func (a *App) handleCrawlRuns(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > maxCrawlRunsLimit {
				n = maxCrawlRunsLimit
			}
			limit = n
		}
	}
	var (
		runs []store.CrawlRun
		err  error
	)
	if a.ops != nil && a.ops.listCrawlRuns != nil {
		runs, err = a.ops.listCrawlRuns(r.Context(), limit)
	} else {
		runs, err = a.Store.ListCrawlRuns(r.Context(), limit)
	}
	if err != nil {
		a.log().Error("list crawl runs failed", "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list crawl runs", Code: "list_failed"})
		return
	}
	now := time.Now().UTC()
	out := make([]CrawlRunDTO, len(runs))
	for i, run := range runs {
		var durSec int64
		if run.FinishedAt != nil {
			durSec = int64(run.FinishedAt.Sub(run.StartedAt).Seconds())
		} else if run.Status == "running" {
			durSec = int64(now.Sub(run.StartedAt).Seconds())
		}
		if durSec < 0 {
			durSec = 0
		}
		out[i] = CrawlRunDTO{
			ID:              run.ID,
			Source:          run.Source,
			Status:          run.Status,
			StartedAt:       run.StartedAt,
			FinishedAt:      run.FinishedAt,
			DurationSeconds: durSec,
			FetchedCount:    run.FetchedCount,
			NewCount:        run.NewCount,
			UpdatedCount:    run.UpdatedCount,
			SkippedCount:    run.SkippedCount,
			FailedCount:     run.FailedCount,
			ErrorSummary:    run.ErrorSummary,
		}
	}
	respondJSON(w, http.StatusOK, out)
}

// handleCrawlTrigger POST /api/crawl/trigger
// Acquires the crawl lock synchronously and launches the crawl in the background,
// returning 202 Accepted (or 409 Conflict if a crawl is already in progress).
func (a *App) handleCrawlTrigger(w http.ResponseWriter, r *http.Request) {
	var req CrawlTriggerRequest
	if err := readJSON(w, r, &req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respondJSON(w, http.StatusRequestEntityTooLarge, ErrorResponse{Error: "request body too large", Code: "entity_too_large"})
			return
		}
		req.Sources = nil
	}
	var (
		sources []string
		err     error
	)
	if a.ops != nil && a.ops.triggerCrawlAsync != nil {
		sources, err = a.ops.triggerCrawlAsync(a.context(), req.Sources)
	} else if a.CrawlRunner == nil {
		respondJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "crawl runner unavailable", Code: "crawl_unavailable"})
		return
	} else {
		sources, err = a.CrawlRunner.TriggerAsync(a.context(), req.Sources)
	}
	if err != nil {
		if errors.Is(err, scheduler.ErrLocked) {
			respondJSON(w, http.StatusConflict, ErrorResponse{Error: "a crawl is already running", Code: "locked"})
			return
		}
		a.log().Error("trigger crawl failed", "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to trigger crawl", Code: "crawl_failed"})
		return
	}
	if len(sources) == 0 && len(req.Sources) == 0 {
		var (
			cfgs    []store.SourceConfig
			listErr error
		)
		if a.ops != nil && a.ops.listSources != nil {
			cfgs, listErr = a.ops.listSources(r.Context())
		} else if a.Store != nil {
			cfgs, listErr = a.Store.ListSources(r.Context())
		}
		if listErr == nil {
			for _, sc := range cfgs {
				if sc.Enabled {
					sources = append(sources, sc.Source)
				}
			}
		}
	}
	respondJSON(w, http.StatusAccepted, CrawlTriggerResponse{
		Started: true,
		Sources: nonNilStrings(sources),
		Message: "crawl accepted",
	})
}

// handlePipelineStatus GET /api/pipeline/status
func (a *App) handlePipelineStatus(w http.ResponseWriter, r *http.Request) {
	var dailyBudget int64
	if a.Cfg != nil {
		dailyBudget = a.Cfg.LLMDailyTokenBudget
	}
	var (
		st  store.PipelineStatus
		err error
	)
	if a.ops != nil && a.ops.getPipelineStatus != nil {
		st, err = a.ops.getPipelineStatus(r.Context(), dailyBudget)
	} else {
		st, err = a.Store.GetPipelineStatus(r.Context(), dailyBudget)
	}
	if err != nil {
		a.log().Error("get pipeline status failed", "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to get pipeline status", Code: "status_failed"})
		return
	}
	usage := make([]LLMUsageDTO, len(st.LLMUsage))
	for i, u := range st.LLMUsage {
		usage[i] = LLMUsageDTO{
			Day:              u.Day.Format("2006-01-02"),
			Purpose:          u.Purpose,
			Model:            u.Model,
			PromptTokens:     u.PromptTokens,
			CompletionTokens: u.CompletionTokens,
			Requests:         u.Requests,
		}
	}

	now := time.Now().UTC()

	pipSnap := pipeline.RuntimeSnapshot{Stage: "idle", CurrentItems: []pipeline.ActiveWorker{}}
	if a.Pipeline != nil {
		pipSnap = a.Pipeline.Snapshot()
	}

	crawlSnap := runner.CrawlSnapshot{Stage: "idle", ActiveSources: []string{}}
	if a.CrawlRunner != nil {
		crawlSnap = a.CrawlRunner.Snapshot()
	}

	var nextScheduled *time.Time
	if a.Scheduler != nil {
		nextScheduled = a.Scheduler.NextRunAt()
	}

	remaining := st.Pending + st.Processing + st.DedupPending
	completed := st.DedupCompleted
	progressPct := 0.0
	if st.TotalPostings > 0 {
		progressPct = math.Round((float64(completed)/float64(st.TotalPostings))*1000) / 10
		if progressPct < 0 {
			progressPct = 0
		} else if progressPct > 100 {
			progressPct = 100
		}
	}

	var pipElapsedDur time.Duration
	if pipSnap.StartedAt != nil {
		end := now
		if !pipSnap.Active && pipSnap.LastFinishedAt != nil {
			end = *pipSnap.LastFinishedAt
		}
		if d := end.Sub(*pipSnap.StartedAt); d > 0 {
			pipElapsedDur = d
		}
	}
	pipElapsedSec := int64(pipElapsedDur.Seconds())

	itemsPerMinute := 0.0
	if pipElapsedDur >= 5*time.Second && pipSnap.SessionProcessed > 0 {
		itemsPerMinute = math.Round((float64(pipSnap.SessionProcessed)/(pipElapsedDur.Seconds()/60.0))*10) / 10
	}

	var etaSeconds *int64
	if pipSnap.Active && itemsPerMinute > 0 && remaining > 0 {
		v := int64(math.Round(float64(remaining) * 60.0 / itemsPerMinute))
		etaSeconds = &v
	}

	currentItems := make([]ActiveWorkerDTO, len(pipSnap.CurrentItems))
	for i, w := range pipSnap.CurrentItems {
		wElapsed := int64(now.Sub(w.StartedAt).Seconds())
		if wElapsed < 0 {
			wElapsed = 0
		}
		currentItems[i] = ActiveWorkerDTO{
			PostingID:      w.PostingID,
			Source:         w.Source,
			Title:          w.Title,
			Step:           w.Step,
			StartedAt:      w.StartedAt,
			ElapsedSeconds: wElapsed,
		}
	}

	var crawlElapsedSec int64
	if crawlSnap.StartedAt != nil {
		end := now
		if !crawlSnap.Active && crawlSnap.LastFinishedAt != nil {
			end = *crawlSnap.LastFinishedAt
		}
		if d := end.Sub(*crawlSnap.StartedAt); d > 0 {
			crawlElapsedSec = int64(d.Seconds())
		}
	}

	respondJSON(w, http.StatusOK, PipelineStatusResponse{
		Pending:          st.Pending,
		Processing:       st.Processing,
		Done:             st.Done,
		Failed:           st.Failed,
		Dead:             st.Dead,
		DailyTokensUsed:  st.DailyTokensUsed,
		DailyTokenBudget: st.DailyTokenBudget,
		LLMUsage:         usage,
		Progress: PipelineProgressDTO{
			Active:             pipSnap.Active,
			Stage:              pipSnap.Stage,
			TotalPostings:      st.TotalPostings,
			CompletedPostings:  completed,
			RemainingPostings:  remaining,
			DedupPending:       st.DedupPending,
			DedupLinked:        st.DedupLinked,
			DedupFailed:        st.DedupFailed,
			CanonicalJobsCount: st.CanonicalJobsCount,
			ProgressPct:        progressPct,
			StartedAt:          pipSnap.StartedAt,
			ElapsedSeconds:     pipElapsedSec,
			LastFinishedAt:     pipSnap.LastFinishedAt,
			SessionProcessed:   pipSnap.SessionProcessed,
			SessionFailed:      pipSnap.SessionFailed,
			ItemsPerMinute:     itemsPerMinute,
			ETASeconds:         etaSeconds,
			ActiveWorkers:      len(currentItems),
			WorkerCapacity:     pipSnap.WorkerCapacity,
			CurrentItems:       currentItems,
			LastError:          pipSnap.LastError,
			LastErrorAt:        pipSnap.LastErrorAt,
			NextScheduledCrawl: nextScheduled,
			ServerTime:         now,
		},
		Crawl: CrawlProgressDTO{
			Active:           crawlSnap.Active,
			Stage:            crawlSnap.Stage,
			StartedAt:        crawlSnap.StartedAt,
			ElapsedSeconds:   crawlElapsedSec,
			TotalSources:     crawlSnap.TotalSources,
			CompletedSources: crawlSnap.CompletedSources,
			ActiveSources:    nonNilStrings(crawlSnap.ActiveSources),
			LastFinishedAt:   crawlSnap.LastFinishedAt,
		},
	})
}

// handleRetryDead POST /api/pipeline/retry-dead
func (a *App) handleRetryDead(w http.ResponseWriter, r *http.Request) {
	var (
		n   int64
		err error
	)
	if a.ops != nil && a.ops.retryDead != nil {
		n, err = a.ops.retryDead(r.Context())
	} else {
		n, err = a.Store.RetryDead(r.Context())
	}
	if err != nil {
		a.log().Error("retry dead postings failed", "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to retry dead postings", Code: "retry_failed"})
		return
	}
	if a.ops != nil && a.ops.wakePipeline != nil {
		a.ops.wakePipeline()
	} else if a.Pipeline != nil {
		a.Pipeline.Wake()
	}
	respondJSON(w, http.StatusOK, map[string]any{"retried": n})
}

// handleSourcesList GET /api/sources
func (a *App) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	var (
		sources []store.SourceConfig
		err     error
	)
	if a.ops != nil && a.ops.listSources != nil {
		sources, err = a.ops.listSources(r.Context())
	} else {
		sources, err = a.Store.ListSources(r.Context())
	}
	if err != nil {
		a.log().Error("list sources failed", "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list sources", Code: "list_failed"})
		return
	}
	out := make([]SourceConfigDTO, len(sources))
	for i, s := range sources {
		out[i] = SourceConfigDTO{Source: s.Source, Enabled: s.Enabled, UpdatedAt: s.UpdatedAt}
	}
	respondJSON(w, http.StatusOK, out)
}

// handleSourcesPatch PATCH /api/sources
func (a *App) handleSourcesPatch(w http.ResponseWriter, r *http.Request) {
	var req SourcePatchRequest
	if err := readJSON(w, r, &req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respondJSON(w, http.StatusRequestEntityTooLarge, ErrorResponse{Error: "request body too large", Code: "entity_too_large"})
			return
		}
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body", Code: "bad_request"})
		return
	}
	if req.Source == "" {
		respondJSON(w, http.StatusBadRequest, ErrorResponse{Error: "source is required", Code: "bad_request"})
		return
	}
	var err error
	if a.ops != nil && a.ops.setSourceEnabled != nil {
		err = a.ops.setSourceEnabled(r.Context(), req.Source, req.Enabled)
	} else {
		err = a.Store.SetSourceEnabled(r.Context(), req.Source, req.Enabled)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respondJSON(w, http.StatusNotFound, ErrorResponse{Error: "source not found", Code: "not_found"})
			return
		}
		a.log().Error("update source failed", "source", req.Source, "error", err)
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update source", Code: "update_failed"})
		return
	}
	respondJSON(w, http.StatusOK, SourceConfigDTO{Source: req.Source, Enabled: req.Enabled, UpdatedAt: time.Now()})
}
