// Package runner orchestrates concurrent job-board crawling and post-crawl
// pipeline draining under a PostgreSQL advisory lock.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"job-market-listener/backend/internal/crawler"
	"job-market-listener/backend/internal/crawler/ashby"
	"job-market-listener/backend/internal/crawler/greenhouse"
	"job-market-listener/backend/internal/crawler/itviec"
	"job-market-listener/backend/internal/crawler/smartrecruiters"
	"job-market-listener/backend/internal/crawler/topdev"
	"job-market-listener/backend/internal/crawler/vietnamworks"
	"job-market-listener/backend/internal/pipeline"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

const finishRunTimeout = 5 * time.Second

// CrawlSnapshot captures a concurrency-safe runtime view of the crawl runner.
type CrawlSnapshot struct {
	Active           bool
	Stage            string // "idle" | "crawling" | "draining_pipeline"
	StartedAt        *time.Time
	LastFinishedAt   *time.Time
	TotalSources     int
	CompletedSources int
	ActiveSources    []string // sorted ascending
}

// BoardConfig holds optional per-ATS board slug overrides.
type BoardConfig struct {
	Greenhouse      []string
	SmartRecruiters []string
	Ashby           []string
}

// CrawlRunner coordinates multi-source crawling and pipeline draining.
// Concurrency is protected by PostgreSQL advisory locks, a local mutex for
// lifecycle transitions, and a WaitGroup tracking background runs.
type CrawlRunner struct {
	store   *store.Store
	fetcher *crawler.Fetcher
	pip     *pipeline.Pipeline
	lockKey int64
	log     *slog.Logger
	boards  BoardConfig

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup

	progMu           sync.RWMutex
	crawlActive      bool
	crawlStage       string
	crawlStartedAt   *time.Time
	crawlFinishedAt  *time.Time
	totalSources     int
	completedSources int
	activeSources    map[string]struct{}

	// unexported test seams for offline unit testing without live Postgres
	tryLockFn     func(ctx context.Context, key int64) (unlock func(context.Context) error, acquired bool, err error)
	listSrcFn     func(ctx context.Context) ([]store.SourceConfig, error)
	startRunFn    func(ctx context.Context, source string) (int64, error)
	finishRunFn   func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errorSummary *string) error
	upsertFn      crawler.UpsertFunc
	buildSrcFn    func(name string, f *crawler.Fetcher) crawler.Source
	drainFn       func(ctx context.Context) error
	listKnownTSFn func(ctx context.Context, source string) (map[string]time.Time, error)
	touchLastFn   func(ctx context.Context, source string, runID int64, sourceJobIDs []string) (int64, error)
}

// New constructs a CrawlRunner wired to concrete store, fetcher, and pipeline.
func New(st *store.Store, fetcher *crawler.Fetcher, pip *pipeline.Pipeline, lockKey int64, log *slog.Logger) *CrawlRunner {
	if lockKey == 0 {
		lockKey = scheduler.DefaultLockKey
	}
	if fetcher == nil {
		fetcher = crawler.NewFetcher()
	}
	if log == nil {
		log = slog.Default()
	}
	return &CrawlRunner{
		store:   st,
		fetcher: fetcher,
		pip:     pip,
		lockKey: lockKey,
		log:     log,
	}
}

func (r *CrawlRunner) acquireLock(ctx context.Context) (func(context.Context) error, bool, error) {
	if r.tryLockFn != nil {
		return r.tryLockFn(ctx, r.lockKey)
	}
	if r.store == nil {
		return nil, false, errors.New("runner: store is required")
	}
	lock, err := r.store.TryAdvisoryLock(ctx, r.lockKey)
	if err != nil {
		return nil, false, err
	}
	if lock == nil {
		return nil, false, nil
	}
	return lock.Unlock, true, nil
}

func (r *CrawlRunner) listSources(ctx context.Context) ([]store.SourceConfig, error) {
	if r.listSrcFn != nil {
		return r.listSrcFn(ctx)
	}
	return r.store.ListSources(ctx)
}

func (r *CrawlRunner) startRun(ctx context.Context, source string) (int64, error) {
	if r.startRunFn != nil {
		return r.startRunFn(ctx, source)
	}
	return r.store.StartCrawlRun(ctx, source)
}

func (r *CrawlRunner) finishRun(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
	if r.finishRunFn != nil {
		return r.finishRunFn(ctx, runID, status, fetched, new_, updated, skipped, failed, errSummary)
	}
	return r.store.FinishCrawlRun(ctx, runID, status, fetched, new_, updated, skipped, failed, errSummary)
}

func (r *CrawlRunner) upsertPosting() crawler.UpsertFunc {
	if r.upsertFn != nil {
		return r.upsertFn
	}
	return r.store.UpsertPosting
}

// WithBoardConfig sets optional per-ATS curated board slug overrides.
func (r *CrawlRunner) WithBoardConfig(bc BoardConfig) *CrawlRunner {
	if r != nil {
		r.boards = bc
	}
	return r
}

func (r *CrawlRunner) listKnownTimestamps(ctx context.Context, source string) (map[string]time.Time, error) {
	if r.listKnownTSFn != nil {
		return r.listKnownTSFn(ctx, source)
	}
	if r.store == nil {
		return nil, nil
	}
	return r.store.ListKnownPostingTimestamps(ctx, source)
}

func (r *CrawlRunner) touchLastSeen(ctx context.Context, source string, runID int64, sourceJobIDs []string) (int64, error) {
	if r.touchLastFn != nil {
		return r.touchLastFn(ctx, source, runID, sourceJobIDs)
	}
	if r.store == nil {
		return 0, nil
	}
	return r.store.TouchPostingsLastSeen(ctx, source, runID, sourceJobIDs)
}

func (r *CrawlRunner) buildAdapter(name string, f *crawler.Fetcher) crawler.Source {
	if r.buildSrcFn != nil {
		return r.buildSrcFn(name, f)
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "vietnamworks":
		return vietnamworks.New(f)
	case "topdev":
		return topdev.New(f)
	case "itviec":
		return itviec.New(f)
	case "greenhouse":
		return greenhouse.New(f).WithBoards(r.boards.Greenhouse).WithLogger(r.log)
	case "smartrecruiters":
		return smartrecruiters.New(f).WithBoards(r.boards.SmartRecruiters).WithLogger(r.log)
	case "ashby":
		return ashby.New(f).WithBoards(r.boards.Ashby).WithLogger(r.log)
	default:
		return nil
	}
}

func (r *CrawlRunner) drainPipeline(ctx context.Context) error {
	if r.drainFn != nil {
		return r.drainFn(ctx)
	}
	if r.pip == nil {
		return nil
	}
	r.pip.Wake()
	return r.pip.Run(ctx)
}

// Run synchronously acquires the advisory lock, crawls the requested (or all enabled)
// sources, records crawl_runs lifecycle rows, and drains the extraction pipeline.
func (r *CrawlRunner) Run(ctx context.Context, sources []string) error {
	unlock, ok, err := r.acquireLock(ctx)
	if err != nil {
		return fmt.Errorf("acquire crawl lock: %w", err)
	}
	if !ok {
		return scheduler.ErrLocked
	}
	defer func() {
		if uerr := unlock(context.WithoutCancel(ctx)); uerr != nil {
			r.log.Error("release crawl lock failed", "error", uerr)
		}
	}()
	return r.RunLocked(ctx, sources)
}

// TriggerAsync synchronously acquires the advisory lock and starts crawling in a
// tracked background goroutine bound to appCtx. Returns scheduler.ErrLocked immediately
// if another crawl is already running.
func (r *CrawlRunner) TriggerAsync(appCtx context.Context, sources []string) ([]string, error) {
	if appCtx == nil {
		appCtx = context.Background()
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("crawl runner is shutting down")
	}

	unlock, ok, err := r.acquireLock(appCtx)
	if err != nil {
		r.mu.Unlock()
		return nil, fmt.Errorf("acquire crawl lock: %w", err)
	}
	if !ok {
		r.mu.Unlock()
		return nil, scheduler.ErrLocked
	}

	targetSources := append([]string(nil), sources...)
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		defer func() {
			if uerr := unlock(context.WithoutCancel(appCtx)); uerr != nil {
				r.log.Error("release async crawl lock failed", "error", uerr)
			}
		}()
		if err := r.RunLocked(appCtx, targetSources); err != nil && !errors.Is(err, context.Canceled) {
			r.log.Error("async crawl failed", "error", err)
		}
	}()

	return targetSources, nil
}

// Snapshot returns a concurrency-safe runtime telemetry snapshot of the crawl runner.
func (r *CrawlRunner) Snapshot() CrawlSnapshot {
	if r == nil {
		return CrawlSnapshot{Stage: "idle", ActiveSources: []string{}}
	}
	r.progMu.RLock()
	defer r.progMu.RUnlock()

	stage := r.crawlStage
	if stage == "" {
		stage = "idle"
	}
	srcs := make([]string, 0, len(r.activeSources))
	for s := range r.activeSources {
		srcs = append(srcs, s)
	}
	sort.Strings(srcs)

	var startedCopy, finCopy *time.Time
	if r.crawlStartedAt != nil {
		t := *r.crawlStartedAt
		startedCopy = &t
	}
	if r.crawlFinishedAt != nil {
		t := *r.crawlFinishedAt
		finCopy = &t
	}
	return CrawlSnapshot{
		Active:           r.crawlActive,
		Stage:            stage,
		StartedAt:        startedCopy,
		LastFinishedAt:   finCopy,
		TotalSources:     r.totalSources,
		CompletedSources: r.completedSources,
		ActiveSources:    srcs,
	}
}

// RunLocked crawls sources and drains the pipeline assuming the caller already holds
// the crawl advisory lock (used by Scheduler and Run/TriggerAsync).
func (r *CrawlRunner) RunLocked(ctx context.Context, sources []string) error {
	targetSources := sources
	if len(targetSources) == 0 {
		sc, err := r.listSources(ctx)
		if err != nil {
			return fmt.Errorf("list sources: %w", err)
		}
		for _, s := range sc {
			if s.Enabled {
				targetSources = append(targetSources, s.Source)
			}
		}
	}

	adapters := make([]crawler.Source, 0, len(targetSources))
	for _, s := range targetSources {
		srcFetcher := r.fetcher.CloneForSource()
		if a := r.buildAdapter(s, srcFetcher); a != nil {
			adapters = append(adapters, a)
		}
	}

	now := time.Now().UTC()
	r.progMu.Lock()
	r.crawlActive = true
	r.crawlStage = "crawling"
	r.crawlStartedAt = &now
	r.totalSources = len(adapters)
	r.completedSources = 0
	r.activeSources = make(map[string]struct{}, len(adapters))
	r.progMu.Unlock()

	defer func() {
		fin := time.Now().UTC()
		r.progMu.Lock()
		r.crawlActive = false
		r.crawlStage = "idle"
		r.crawlFinishedAt = &fin
		r.activeSources = nil
		r.progMu.Unlock()
	}()

	upsert := r.upsertPosting()
	var swg sync.WaitGroup
	for _, adapter := range adapters {
		swg.Add(1)
		go func(src crawler.Source) {
			defer swg.Done()
			r.runOneSource(ctx, src, upsert)
		}(adapter)
	}
	swg.Wait()

	r.progMu.Lock()
	r.crawlStage = "draining_pipeline"
	r.progMu.Unlock()

	// Drain pipeline after crawl.
	if err := r.drainPipeline(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("pipeline drain: %w", err)
	}
	return ctx.Err()
}

const zeroJobsErrorSummary = "fetched 0 jobs (possible markup change or anti-bot block)"

func (r *CrawlRunner) runOneSource(ctx context.Context, src crawler.Source, upsert crawler.UpsertFunc) {
	r.progMu.Lock()
	if r.activeSources == nil {
		r.activeSources = make(map[string]struct{})
	}
	r.activeSources[src.Name()] = struct{}{}
	r.progMu.Unlock()

	defer func() {
		r.progMu.Lock()
		delete(r.activeSources, src.Name())
		r.completedSources++
		r.progMu.Unlock()
	}()

	runID, startErr := r.startRun(ctx, src.Name())
	if startErr != nil {
		r.log.Error("start crawl run failed", "source", src.Name(), "error", startErr)
		return
	}

	var (
		res    = crawler.RunResult{Source: src.Name()}
		status = "failed"
	)

	defer func() {
		var errSummary *string
		if res.Error != "" {
			s := res.Error
			errSummary = &s
		}
		finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishRunTimeout)
		defer cancel()
		if err := r.finishRun(finCtx, runID, status, res.Fetched, res.New, res.Updated, res.Skipped, res.Failed, errSummary); err != nil {
			r.log.Error("finish crawl run failed", "source", src.Name(), "run_id", runID, "error", err)
		}
	}()

	var (
		skippedMu  sync.Mutex
		skippedIDs []string
	)
	if sr, ok := src.(*smartrecruiters.Adapter); ok {
		knownTS, kerr := r.listKnownTimestamps(ctx, src.Name())
		if kerr != nil {
			r.log.Warn("list known posting timestamps failed; crawling without skip cache",
				"source", src.Name(), "error", kerr)
		} else if len(knownTS) > 0 {
			sr.WithSkipKnown(func(sourceJobID string, releasedAt *time.Time) bool {
				ts, exists := knownTS[sourceJobID]
				if !exists {
					return false
				}
				if releasedAt == nil || !releasedAt.Truncate(time.Second).After(ts.Truncate(time.Second)) {
					skippedMu.Lock()
					skippedIDs = append(skippedIDs, sourceJobID)
					skippedMu.Unlock()
					return true
				}
				return false
			})
		}
	}

	res = crawler.RunSource(ctx, src, runID, nil, upsert)
	if len(skippedIDs) > 0 {
		touchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishRunTimeout)
		if _, terr := r.touchLastSeen(touchCtx, src.Name(), runID, skippedIDs); terr != nil {
			r.log.Warn("touch skipped postings last_seen failed",
				"source", src.Name(), "run_id", runID, "count", len(skippedIDs), "error", terr)
		}
		cancel()
		res.Fetched += len(skippedIDs)
		res.Skipped += len(skippedIDs)
	}

	status = classifyRunStatus(res)
	if res.Fetched == 0 && res.Failed == 0 && res.Error == "" {
		res.Error = zeroJobsErrorSummary
		r.log.Warn("source crawl returned 0 jobs",
			"source", src.Name(),
			"run_id", runID,
			"dur", res.Duration,
		)
	}
	logArgs := []any{
		"source", src.Name(),
		"run_id", runID,
		"status", status,
		"fetched", res.Fetched,
		"new", res.New,
		"updated", res.Updated,
		"skipped", res.Skipped,
		"failed", res.Failed,
		"dur", res.Duration,
	}
	if res.Error != "" {
		logArgs = append(logArgs, "error", res.Error)
	}
	r.log.Info("source crawl complete", logArgs...)
}

func classifyRunStatus(res crawler.RunResult) string {
	hasErr := res.Failed > 0 || res.Error != ""
	if !hasErr {
		if res.Fetched == 0 {
			return "partial"
		}
		return "success"
	}
	if res.New+res.Updated == 0 {
		return "failed"
	}
	return "partial"
}

// Wait blocks until all background crawls launched via TriggerAsync have finished.
func (r *CrawlRunner) Wait() {
	r.wg.Wait()
}

// Close prevents new async triggers, waits for active crawls to complete, and
// closes the shared lazy browser if it was initialized.
func (r *CrawlRunner) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()

	r.wg.Wait()
	if r.fetcher != nil {
		return r.fetcher.Close()
	}
	return nil
}
