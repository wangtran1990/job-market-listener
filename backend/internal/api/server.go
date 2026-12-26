// Package api implements the HTTP API (§6.1) and SPA static serving.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/time/rate"

	"job-market-listener/backend/internal/analytics"
	"job-market-listener/backend/internal/config"
	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/pipeline"
	"job-market-listener/backend/internal/runner"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

const (
	maxJSONBodyBytes = 1 << 20
	cvMaxConcurrency = 2
	cvRateBurst      = 3
	cvRateEvery      = 10 * time.Second
)

// respondJSON writes a JSON response with the given status code.
func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readJSON reads and decodes a bounded JSON request body.
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	return json.NewDecoder(r.Body).Decode(v)
}

// appOps holds unexported function seams for offline handler unit tests without live Postgres.
// In production, every handler delegates directly to the concrete structs on App.
type appOps struct {
	ping              func(ctx context.Context) error
	listJobs          func(ctx context.Context, f store.JobFilter) ([]store.CanonicalJob, int64, error)
	getJobDetail      func(ctx context.Context, id int64) (store.CanonicalJob, []store.SourceLink, error)
	getFacets         func(ctx context.Context) (store.Facets, error)
	getTrendsSummary  func(ctx context.Context, period string) (store.TrendBucket, error)
	getTopSkills      func(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error)
	getTrendsSeries   func(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error)
	matchCV           func(ctx context.Context, text string, f store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error)
	getPipelineStatus func(ctx context.Context, dailyBudget int64) (store.PipelineStatus, error)
	retryDead         func(ctx context.Context) (int64, error)
	wakePipeline      func()
	listCrawlRuns     func(ctx context.Context, limit int) ([]store.CrawlRun, error)
	triggerCrawlAsync func(appCtx context.Context, sources []string) ([]string, error)
	listSources       func(ctx context.Context) ([]store.SourceConfig, error)
	setSourceEnabled  func(ctx context.Context, source string, enabled bool) error
}

// App holds concrete dependencies for the HTTP API.
type App struct {
	Store       *store.Store
	Analytics   *analytics.Analytics
	LLM         *llm.Client
	Pipeline    *pipeline.Pipeline
	CrawlRunner *runner.CrawlRunner
	Scheduler   *scheduler.Scheduler
	CVMatcher   *cv.Matcher
	Cfg         *config.Config
	Log         *slog.Logger

	appCtx    context.Context
	ops       *appOps
	cvLimiter *rate.Limiter
	cvSem     chan struct{}
}

func (a *App) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

func (a *App) context() context.Context {
	if a.appCtx != nil {
		return a.appCtx
	}
	return context.Background()
}

func (a *App) analytics() *analytics.Analytics {
	if a.Analytics != nil {
		return a.Analytics
	}
	if a.Store != nil {
		return analytics.New(a.Store)
	}
	return nil
}

func (a *App) healthFeatures() HealthFeatures {
	return HealthFeatures{
		CVMatch:        a.CVMatcher != nil || (a.ops != nil && a.ops.matchCV != nil),
		InProcessCrawl: a.CrawlRunner != nil || (a.ops != nil && a.ops.triggerCrawlAsync != nil),
	}
}

// Server builds the http.Handler with routes and middleware.
func (a *App) Server() (http.Handler, error) {
	spa, err := NewSPA()
	if err != nil {
		return nil, err
	}

	if a.cvLimiter == nil {
		a.cvLimiter = rate.NewLimiter(rate.Every(cvRateEvery), cvRateBurst)
	}
	if a.cvSem == nil {
		a.cvSem = make(chan struct{}, cvMaxConcurrency)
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

	// Admin routes (protected by ADMIN_TOKEN, logged once at startup).
	adminToken := ""
	if a.Cfg != nil {
		adminToken = a.Cfg.AdminToken
	}
	adminMux := http.NewServeMux()
	adminMux.HandleFunc("GET /api/crawl/runs", a.handleCrawlRuns)
	adminMux.HandleFunc("POST /api/crawl/trigger", a.handleCrawlTrigger)
	adminMux.HandleFunc("GET /api/pipeline/status", a.handlePipelineStatus)
	adminMux.HandleFunc("POST /api/pipeline/retry-dead", a.handleRetryDead)
	adminMux.HandleFunc("GET /api/sources", a.handleSourcesList)
	adminMux.HandleFunc("PATCH /api/sources", a.handleSourcesPatch)

	adminHandler := ADMINTokenMiddleware(adminMux, adminToken, a.log())
	mux.Handle("GET /api/crawl/runs", adminHandler)
	mux.Handle("POST /api/crawl/trigger", adminHandler)
	mux.Handle("GET /api/pipeline/status", adminHandler)
	mux.Handle("POST /api/pipeline/retry-dead", adminHandler)
	mux.Handle("GET /api/sources", adminHandler)
	mux.Handle("PATCH /api/sources", adminHandler)

	// JSON 404 for any /api/* route without an exact match.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusNotFound, ErrorResponse{Error: "not found", Code: "not_found"})
	})

	// Static SPA fallback for non-API routes (registered after /api/*).
	mux.Handle("/", spa.Handler())

	// Global middleware: security headers, access log, panic recovery, CSRF/Origin check.
	h := securityHeadersMW(a.accessLog(a.recoverMW(csrfMW(mux))))
	return h, nil
}

func (a *App) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.log().Error("http panic", "method", r.Method, "path", r.URL.Path, "panic", rec)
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
		a.log().Info("http request", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
	})
}

// Run serves HTTP with graceful shutdown and propagates startup/listen errors
// without calling os.Exit so caller defers always execute cleanly.
func (a *App) Run(ctx context.Context) error {
	a.appCtx = ctx

	handler, err := a.Server()
	if err != nil {
		return err
	}

	bindAddr := "127.0.0.1"
	port := 8080
	if a.Cfg != nil {
		if b := strings.TrimSpace(a.Cfg.BindAddr); b != "" {
			bindAddr = b
		}
		if a.Cfg.Port > 0 {
			port = a.Cfg.Port
		}
	}

	srv := &http.Server{
		Addr:              net.JoinHostPort(bindAddr, strconv.Itoa(port)),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	errCh := make(chan error, 1)
	go func() {
		a.log().Info("http server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

// NotifyContext returns a context cancelled on SIGINT/SIGTERM.
func NotifyContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
