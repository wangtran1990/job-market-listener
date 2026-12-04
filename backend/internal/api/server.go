// Package api implements the HTTP API (§6.1) and SPA static serving.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"job-market-listener/backend/internal/config"
	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/dedup"
	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
)

// respondJSON writes a JSON response with the given status code.
func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readJSON reads and decodes a JSON request body.
func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

// StoreAPI is the subset of store used by the HTTP handlers.
// *store.Store satisfies it; tests may inject a mock.
type StoreAPI interface {
	ListJobs(ctx context.Context, f store.JobFilter) ([]store.CanonicalJob, int64, error)
	GetJobDetail(ctx context.Context, id int64) (store.CanonicalJob, []store.SourceLink, error)
	GetFacets(ctx context.Context) (store.Facets, error)
	GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error)
	GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error)
	GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error)
	MatchCandidates(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error)
	GetPipelineStatus(ctx context.Context, dailyBudget int64) (store.PipelineStatus, error)
	RetryDead(ctx context.Context) (int64, error)
	ListCrawlRuns(ctx context.Context, limit int) ([]store.CrawlRun, error)
	ListSources(ctx context.Context) ([]store.SourceConfig, error)
	SetSourceEnabled(ctx context.Context, source string, enabled bool) error
	StartCrawlRun(ctx context.Context, source string) (int64, error)
	FinishCrawlRun(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errorSummary *string) error
	Ping(ctx context.Context) error
}

// PipelineAPI is the subset of pipeline used by the HTTP handlers.
type PipelineAPI interface {
	Run(ctx context.Context) error
}

// CrawlRunner runs a crawl for the given sources.
type CrawlRunner interface {
	Run(ctx context.Context, sources []string) error
}

// CVMatcher matches a CV against jobs.
type CVMatcher interface {
	MatchCV(ctx context.Context, text string, filter store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error)
}

// App holds all dependencies for the HTTP API.
type App struct {
	Store       StoreAPI
	LLM         *llm.Client
	Pipeline    PipelineAPI
	CrawlRunner CrawlRunner
	CVMatcher   CVMatcher
	Cfg         *config.Config
	Log         *slog.Logger
}

// LLMClientAdapter adapts *llm.Client to pipeline.LLMClient (dedup.Usage).
type LLMClientAdapter struct {
	Client *llm.Client
}

func (a *LLMClientAdapter) Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, dedup.Usage, error) {
	c, u, err := a.Client.Chat(ctx, model, system, user, jsonMode)
	return c, dedup.Usage(u), err
}

func (a *LLMClientAdapter) Embed(ctx context.Context, model string, texts []string) ([][]float32, dedup.Usage, error) {
	v, u, err := a.Client.Embed(ctx, model, texts)
	return v, dedup.Usage(u), err
}

// CVAdapter adapts *llm.Client to cv.LLMClient (cv.Usage).
type CVAdapter struct {
	Client *llm.Client
}

func (a *CVAdapter) Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, cv.Usage, error) {
	c, u, err := a.Client.Chat(ctx, model, system, user, jsonMode)
	return c, cv.Usage(u), err
}

func (a *CVAdapter) Embed(ctx context.Context, model string, texts []string) ([][]float32, cv.Usage, error) {
	v, u, err := a.Client.Embed(ctx, model, texts)
	return v, cv.Usage(u), err
}

// Server builds the http.Handler with routes and middleware.
func (a *App) Server() (http.Handler, error) {
	spa, err := NewSPA()
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()

	// Public routes.
	mux.HandleFunc("GET /api/healthz", a.handleHealthz)
	mux.HandleFunc("GET /api/trends/summary", a.handleTrendsSummary)
	mux.HandleFunc("GET /api/trends/skills", a.handleTrendsSkills)
	mux.HandleFunc("GET /api/trends/series", a.handleTrendsSeries)
	mux.HandleFunc("GET /api/jobs", a.handleJobsList)
	mux.HandleFunc("GET /api/jobs/{id}", a.handleJobDetail)
	mux.HandleFunc("GET /api/facets", a.handleFacets)
	mux.HandleFunc("POST /api/cv/match", a.handleCVMatch)

	// Admin routes (protected by ADMIN_TOKEN).
	mux.Handle("GET /api/crawl/runs", ADMINTokenMiddleware(http.HandlerFunc(a.handleCrawlRuns), a.Cfg.AdminToken, a.Log))
	mux.Handle("POST /api/crawl/trigger", ADMINTokenMiddleware(http.HandlerFunc(a.handleCrawlTrigger), a.Cfg.AdminToken, a.Log))
	mux.Handle("GET /api/pipeline/status", ADMINTokenMiddleware(http.HandlerFunc(a.handlePipelineStatus), a.Cfg.AdminToken, a.Log))
	mux.Handle("POST /api/pipeline/retry-dead", ADMINTokenMiddleware(http.HandlerFunc(a.handleRetryDead), a.Cfg.AdminToken, a.Log))
	mux.Handle("GET /api/sources", ADMINTokenMiddleware(http.HandlerFunc(a.handleSourcesList), a.Cfg.AdminToken, a.Log))
	mux.Handle("PATCH /api/sources", ADMINTokenMiddleware(http.HandlerFunc(a.handleSourcesPatch), a.Cfg.AdminToken, a.Log))

	// JSON 404 for any /api/* route without an exact match.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusNotFound, ErrorResponse{Error: "not found", Code: "not_found"})
	})

	// Static SPA fallback for non-API routes (registered after /api/*).
	mux.Handle("/", spa.Handler())

	// Global middleware: access log + recover.
	h := a.accessLog(a.recoverMW(mux))
	return h, nil
}

func (a *App) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.Log.Error("http panic", "method", r.Method, "path", r.URL.Path, "panic", rec)
				respondJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal server error", Code: "internal_error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (a *App) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		a.Log.Info("http request", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
	})
}

// run serves HTTP with graceful shutdown.
func (a *App) Run(ctx context.Context) error {
	handler, err := a.Server()
	if err != nil {
		return err
	}

	port := strconv.Itoa(a.Cfg.Port)
	srv := &http.Server{
		Addr:              "127.0.0.1:" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		a.Log.Info("http server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Log.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// NotifyContext returns a context cancelled on SIGINT/SIGTERM.
func NotifyContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
