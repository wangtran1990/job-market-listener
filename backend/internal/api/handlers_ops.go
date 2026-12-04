// Package api provides HTTP ops handlers (§6.1).
package api

import (
	"net/http"
	"strconv"
	"time"

	"job-market-listener/backend/internal/scheduler"
)

// handleHealthz GET /api/healthz
func (a *App) handleHealthz(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	if err := a.Store.Ping(r.Context()); err != nil {
		dbStatus = "error: " + err.Error()
		respondJSON(w, http.StatusServiceUnavailable, HealthResponse{Status: "degraded", DB: dbStatus})
		return
	}
	respondJSON(w, http.StatusOK, HealthResponse{Status: "ok", DB: dbStatus})
}

// handleCrawlRuns GET /api/crawl/runs
func (a *App) handleCrawlRuns(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	runs, err := a.Store.ListCrawlRuns(r.Context(), limit)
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
func (a *App) handleCrawlTrigger(w http.ResponseWriter, r *http.Request) {
	var req CrawlTriggerRequest
	if err := readJSON(r, &req); err != nil {
		req.Sources = nil
	}
	if err := a.CrawlRunner.Run(r.Context(), req.Sources); err != nil {
		if err == scheduler.ErrLocked {
			respondJSON(w, http.StatusConflict, ErrorResponse{Error: "a crawl is already running", Code: "locked"})
			return
		}
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "crawl_failed"})
		return
	}
	respondJSON(w, http.StatusOK, CrawlTriggerResponse{Started: true, Sources: req.Sources, Message: "crawl started"})
}

// handlePipelineStatus GET /api/pipeline/status
func (a *App) handlePipelineStatus(w http.ResponseWriter, r *http.Request) {
	st, err := a.Store.GetPipelineStatus(r.Context(), a.Cfg.LLMDailyTokenBudget)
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
	n, err := a.Store.RetryDead(r.Context())
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "retry_failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"retried": n})
}

// handleSourcesList GET /api/sources
func (a *App) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	sources, err := a.Store.ListSources(r.Context())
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
	if err := a.Store.SetSourceEnabled(r.Context(), req.Source, req.Enabled); err != nil {
		respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: err.Error(), Code: "update_failed"})
		return
	}
	respondJSON(w, http.StatusOK, SourceConfigDTO{Source: req.Source, Enabled: req.Enabled, UpdatedAt: time.Now()})
}
