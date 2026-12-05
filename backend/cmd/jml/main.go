package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	// Pre-load M3 dependencies so they stay in go.mod after `go mod tidy`.
	_ "github.com/go-rod/rod"
	_ "github.com/go-rod/stealth"
	_ "golang.org/x/time/rate"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"job-market-listener/backend/internal/api"
	"job-market-listener/backend/internal/config"
	"job-market-listener/backend/internal/crawler"
	"job-market-listener/backend/internal/crawler/itviec"
	"job-market-listener/backend/internal/crawler/topcv"
	"job-market-listener/backend/internal/crawler/topdev"
	"job-market-listener/backend/internal/crawler/vietnamworks"
	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/pipeline"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/migrations"
)

const (
	advisoryLockKey = int64(0x4A4D4C4C) // "JMLL", shared by scheduler & crawl trigger
	crawlTimeout    = 45 * time.Minute
)

func main() {
	ctx, stop := api.NotifyContext()
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "jml: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	switch args[0] {
	case "serve":
		return runServe(ctx)
	case "crawl":
		return runCrawl(ctx, args[1:])
	case "reprocess":
		return runReprocess(ctx, args[1:])
	case "migrate":
		return runMigrate(ctx, args[1:])
	case "-h", "--help", "help":
		fmt.Println("Usage: jml <serve|crawl|reprocess|migrate> [args]")
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q\n%w", args[0], usageError())
	}
}

func usageError() error {
	return errors.New("usage: jml <serve|crawl|reprocess|migrate> [args]")
}

func openStore(ctx context.Context) (*store.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return store.New(ctx, cfg.DatabaseURL)
}

func runServe(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	llmClient := llm.New(cfg.LLMBaseURL, cfg.LLMAPIKey, 60*time.Second)
	llmAdapter := &api.LLMClientAdapter{Client: llmClient}
	cvAdapter := &api.CVAdapter{Client: llmClient}

	pip := pipeline.New(st, llmAdapter, cfg.LLMModelExtract, cfg.LLMModelMatch, cfg.LLMDailyTokenBudget, cfg.USDToVNDRate)
	pip = pip.WithLogger(log)

	app := &api.App{
		Store:     st,
		LLM:       llmClient,
		Pipeline:  pip,
		CVMatcher: &cvMatcher{store: st, llm: cvAdapter},
		Cfg:       &cfg,
		Log:       log,
	}

	// Crawl runner: lock + crawl enabled sources + pipeline drain.
	runner := &crawlRunner{store: st, fetcher: crawler.NewFetcher(), pip: pip}
	app.CrawlRunner = runner

	// Scheduler shares the same advisory lock; onTrigger runs crawl + pipeline.
	sched := scheduler.New(&scheduler.Schedule{
		Minute: 0,
		Hours:  []int{7, 19},
		Jitter: time.Duration(cfg.CrawlJitterMinutes) * time.Minute,
	}, runner, advisoryLockKey, runner.runLocked)

	// Background pipeline drain (continuous extraction).
	go func() {
		if err := pip.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("pipeline drain stopped", "error", err)
		}
	}()

	// Background scheduler loop.
	go func() {
		if err := sched.RunScheduler(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("scheduler stopped", "error", err)
		}
	}()

	return app.Run(ctx)
}

func runCrawl(ctx context.Context, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	fs := flag.NewFlagSet("crawl", flag.ContinueOnError)
	sourcesFlag := fs.String("source", "", "comma-separated sources to crawl (default: all enabled)")
	maxPagesFlag := fs.Int("max-pages", crawler.MaxListPages, "max list pages per source")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *maxPagesFlag > 0 {
		crawler.MaxListPages = *maxPagesFlag
	}

	ctx, cancel := context.WithTimeout(ctx, crawlTimeout)
	defer cancel()

	llmClient := llm.New(cfg.LLMBaseURL, cfg.LLMAPIKey, 60*time.Second)
	pip := pipeline.New(st, &api.LLMClientAdapter{Client: llmClient}, cfg.LLMModelExtract, cfg.LLMModelMatch, cfg.LLMDailyTokenBudget, cfg.USDToVNDRate)
	pip = pip.WithLogger(log)

	runner := &crawlRunner{store: st, fetcher: crawler.NewFetcher(crawler.WithRealBrowser()), pip: pip}
	var sources []string
	if *sourcesFlag != "" {
		for _, s := range strings.Split(*sourcesFlag, ",") {
			if s = strings.TrimSpace(s); s != "" {
				sources = append(sources, s)
			}
		}
	}
	if err := runner.Run(ctx, sources); err != nil {
		return err
	}
	log.Info("crawl complete")
	return nil
}

func runReprocess(ctx context.Context, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	fs := flag.NewFlagSet("reprocess", flag.ContinueOnError)
	sinceFlag := fs.String("since", "", "only reset postings last_seen_at >= RFC3339 timestamp")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var since *time.Time
	if *sinceFlag != "" {
		t, err := time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			return fmt.Errorf("invalid --since: %w", err)
		}
		since = &t
	}
	n, err := st.ResetForReprocess(ctx, since)
	if err != nil {
		return fmt.Errorf("reprocess: %w", err)
	}
	fmt.Printf("reprocess: reset %d postings to pending\n", n)
	return nil
}

func runMigrate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	action := "up"
	if fs.NArg() > 0 {
		action = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := sql.Open("pgx", cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	switch action {
	case "up":
		if err := goose.UpContext(ctx, db, "."); err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
	case "down":
		if err := goose.DownContext(ctx, db, "."); err != nil {
			return fmt.Errorf("migrate down: %w", err)
		}
	case "status":
		if err := goose.StatusContext(ctx, db, "."); err != nil {
			return fmt.Errorf("migrate status: %w", err)
		}
	default:
		return fmt.Errorf("unknown migrate action %q (expected up|down|status)", action)
	}
	return nil
}

// crawlRunner runs crawlers for enabled sources under the advisory lock, then drains the pipeline.
// It also implements scheduler.Locker so the scheduled trigger shares the same DB advisory lock.
type crawlRunner struct {
	store   *store.Store
	fetcher *crawler.Fetcher
	pip     *pipeline.Pipeline
	lockAny interface{} // holds *store.advisoryConn when the crawl lock is held
}

func (c *crawlRunner) TryAdvisoryLock(ctx context.Context, key int64) (bool, error) {
	conn, err := c.store.TryAdvisoryLock(ctx, key)
	if err != nil {
		return false, err
	}
	if conn == nil {
		return false, nil
	}
	c.lockAny = conn
	return true, nil
}

func (c *crawlRunner) AdvisoryUnlock(ctx context.Context, key int64) error {
	if c.lockAny == nil {
		return nil
	}
	conn := c.lockAny.(interface {
		AdvisoryUnlock(context.Context, int64) error
	})
	c.lockAny = nil
	return conn.AdvisoryUnlock(ctx, key)
}

func (c *crawlRunner) Run(ctx context.Context, sources []string) error {
	ok, err := c.TryAdvisoryLock(ctx, advisoryLockKey)
	if err != nil {
		return fmt.Errorf("acquire crawl lock: %w", err)
	}
	if !ok {
		return scheduler.ErrLocked
	}
	defer func() { _ = c.AdvisoryUnlock(context.Background(), advisoryLockKey) }()
	return c.crawlSources(ctx, sources)
}

// crawlSources performs the crawl + pipeline drain assuming the crawl lock is held.
func (c *crawlRunner) crawlSources(ctx context.Context, sources []string) error {
	if len(sources) == 0 {
		sc, err := c.store.ListSources(ctx)
		if err != nil {
			return fmt.Errorf("list sources: %w", err)
		}
		for _, s := range sc {
			if s.Enabled {
				sources = append(sources, s.Source)
			}
		}
	}

	adapters := make([]crawler.Source, 0, len(sources))
	for _, s := range sources {
		var a crawler.Source
		switch strings.ToLower(s) {
		case "vietnamworks":
			a = vietnamworks.New(c.fetcher)
		case "topdev":
			a = topdev.New(c.fetcher)
		case "topcv":
			a = topcv.New(c.fetcher)
		case "itviec":
			a = itviec.New(c.fetcher)
		default:
			continue
		}
		adapters = append(adapters, a)
	}

	results := crawler.RunAll(ctx, adapters, func(r crawler.RawJob) (bool, error) {
		return false, nil
	}, c.store.UpsertPosting)

	for _, r := range results {
		status := "success"
		if r.Failed > 0 && r.New+r.Updated == 0 {
			status = "failed"
		} else if r.Failed > 0 {
			status = "partial"
		}
		var errSummary *string
		if r.Error != "" {
			errSummary = &r.Error
		}
		runID, err := c.store.StartCrawlRun(ctx, r.Source)
		if err != nil {
			continue
		}
		_ = c.store.FinishCrawlRun(ctx, runID, status, r.Fetched, r.New, r.Updated, r.Skipped, r.Failed, errSummary)
	}

	// Drain pipeline after crawl.
	if err := c.pip.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("pipeline drain: %w", err)
	}
	return nil
}

// runLocked is the scheduler onTrigger (crawl all enabled sources + drain); lock already held by scheduler.
func (c *crawlRunner) runLocked(ctx context.Context) error {
	return c.crawlSources(ctx, nil)
}

// cvMatcher adapts api.StoreAPI + cv.LLMClient to the api.CVMatcher interface.
type cvMatcher struct {
	store api.StoreAPI
	llm   cv.LLMClient
}

func (m *cvMatcher) MatchCV(ctx context.Context, text string, filter store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error) {
	return cv.MatchCV(ctx, text, filter, matchModel, embedModel, extractModel, m.llm, m.store)
}
