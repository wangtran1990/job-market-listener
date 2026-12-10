// Package api provides HTTP ops handlers (§6.1).
package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

// handleHealthz GET /api/healthz
func (a *App) handleHealthz(w http.ResponseWriter, r *http.Request) {
	var err error
	if a.ops != nil && a.ops.ping != nil {
		err = a.ops.ping(r.Context())
	} else {
		err = a.Store.Ping(r.Context())
	}
	if err != nil {
		respondJSON(w, http.StatusServiceUnavailable, HealthResponse{Status: "degraded", DB: "error: " + err.Error()})
		return
	}
	respondJSON(w, http.StatusOK, HealthResponse{Status: "ok", DB: "ok"})
}

// handleCrawlRuns GET /api/crawl/runs
func (a *App) handleCrawlRuns(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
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
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "list_failed"})
		return
	}
	out := make([]CrawlRunDTO, len(runs))
	for i, run := range runs {
		out[i] = CrawlRunDTO{
			ID:           run.ID,
			Source:       run.Source,
			Status:       run.Status,
			StartedAt:    run.StartedAt,
			FinishedAt:   run.FinishedAt,
			FetchedCount: run.FetchedCount,
			NewCount:     run.NewCount,
			UpdatedCount: run.UpdatedCount,
			SkippedCount: run.SkippedCount,
			FailedCount:  run.FailedCount,
			ErrorSummary: run.ErrorSummary,
		}
	}
	respondJSON(w, http.StatusOK, out)
}

// handleCrawlTrigger POST /api/crawl/trigger
// Acquires the crawl lock synchronously and launches the crawl in the background,
// returning 202 Accepted (or 409 Conflict if a crawl is already in progress).
func (a *App) handleCrawlTrigger(w http.ResponseWriter, r *http.Request) {
	var req CrawlTriggerRequest
	if err := readJSON(r, &req); err != nil {
		req.Sources = nil
	}
	var (
		sources []string
		err     error
	)
	if a.ops != nil && a.ops.triggerCrawlAsync != nil {
		sources, err = a.ops.triggerCrawlAsync(a.context(), req.Sources)
	} else {
		sources, err = a.CrawlRunner.TriggerAsync(a.context(), req.Sources)
	}
	if err != nil {
		if errors.Is(err, scheduler.ErrLocked) {
			respondJSON(w, http.StatusConflict, ErrorResponse{Error: "a crawl is already running", Code: "locked"})
			return
		}
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "crawl_failed"})
		return
	}
	respondJSON(w, http.StatusAccepted, CrawlTriggerResponse{Started: true, Sources: sources, Message: "crawl accepted"})
}

// handlePipelineStatus GET /api/pipeline/status
func (a *App) handlePipelineStatus(w http.ResponseWriter, r *http.Request) {
	var (
		st  store.PipelineStatus
		err error
	)
	if a.ops != nil && a.ops.getPipelineStatus != nil {
		st, err = a.ops.getPipelineStatus(r.Context(), a.Cfg.LLMDailyTokenBudget)
	} else {
		st, err = a.Store.GetPipelineStatus(r.Context(), a.Cfg.LLMDailyTokenBudget)
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "status_failed"})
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
	respondJSON(w, http.StatusOK, PipelineStatusResponse{
		Pending:          st.Pending,
		Processing:       st.Processing,
		Done:             st.Done,
		Failed:           st.Failed,
		Dead:             st.Dead,
		DailyTokensUsed:  st.DailyTokensUsed,
		DailyTokenBudget: st.DailyTokenBudget,
		LLMUsage:         usage,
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
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "retry_failed"})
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
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "list_failed"})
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
	if err := readJSON(r, &req); err != nil {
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
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "update_failed"})
		return
	}
	respondJSON(w, http.StatusOK, SourceConfigDTO{Source: req.Source, Enabled: req.Enabled, UpdatedAt: time.Now()})
}
