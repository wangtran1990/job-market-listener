package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"job-market-listener/backend/internal/analytics"
	"job-market-listener/backend/internal/api"
	"job-market-listener/backend/internal/config"
	"job-market-listener/backend/internal/crawler"
	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/pipeline"
	"job-market-listener/backend/internal/runner"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/internal/tui"
	"job-market-listener/backend/migrations"
)

const (
	crawlTimeout       = 40 * time.Minute
	maintenanceTimeout = 2 * time.Minute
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
	case "tui":
		return runTUI(ctx, args[1:])
	case "crawl":
		return runCrawl(ctx, args[1:])
	case "reprocess":
		return runReprocess(ctx, args[1:])
	case "migrate":
		return runMigrate(ctx, args[1:])
	case "-h", "--help", "help":
		fmt.Println("Usage: jml <serve|tui|crawl|reprocess|migrate> [args]")
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q\n%w", args[0], usageError())
	}
}

func usageError() error {
	return errors.New("usage: jml <serve|tui|crawl|reprocess|migrate> [args]")
}

func runTUI(ctx context.Context, args []string) error {
	defaultAPI := strings.TrimSpace(os.Getenv("JML_API_URL"))
	if defaultAPI == "" {
		port := "8080"
		if rawPort := strings.TrimSpace(os.Getenv("PORT")); rawPort != "" {
			if p, err := strconv.Atoi(rawPort); err == nil && p >= 1 && p <= 65535 {
				port = strconv.Itoa(p)
			}
		}
		defaultAPI = "http://127.0.0.1:" + port
	}
	defaultToken := strings.TrimSpace(os.Getenv("ADMIN_TOKEN"))

	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	apiFlag := fs.String("api", defaultAPI, "JML API base URL (default JML_API_URL or http://127.0.0.1:<PORT>)")
	tokenFlag := fs.String("token", defaultToken, "Admin bearer token (default ADMIN_TOKEN)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	apiURL := strings.TrimRight(strings.TrimSpace(*apiFlag), "/")
	u, err := url.Parse(apiURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid --api URL %q (must be http:// or https://)", *apiFlag)
	}

	return tui.Run(ctx, tui.Options{
		APIURL: apiURL,
		Token:  strings.TrimSpace(*tokenFlag),
	})
}

func runServe(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	var schedule *scheduler.Schedule
	if !cfg.WebOnly {
		schedule, err = scheduler.Parse(cfg.CrawlSchedule, cfg.CrawlJitterMinutes)
		if err != nil {
			return fmt.Errorf("parse crawl schedule: %w", err)
		}
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	log.Info("starting server", "web_only", cfg.WebOnly, "enable_cv_match", cfg.EnableCVMatch)

	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	var llmClient, embedClient *llm.Client
	if !cfg.WebOnly || cfg.EnableCVMatch {
		llmClient, embedClient = buildLLMClients(cfg)
	}

	var cvMatcher *cv.Matcher
	if cfg.EnableCVMatch {
		cvMatcher = cv.NewMatcher(st, llmClient).WithEmbedClient(embedClient)
	}

	var (
		pip      *pipeline.Pipeline
		crawlRun *runner.CrawlRunner
		sched    *scheduler.Scheduler
	)
	if !cfg.WebOnly {
		pip = buildPipeline(st, llmClient, embedClient, cfg, log)
		crawlRun = runner.New(st, crawler.NewFetcher(crawler.WithRealBrowser(), crawler.WithLogger(log)), pip, scheduler.DefaultLockKey, log).
			WithBoardConfig(boardConfigFromCfg(cfg))
		defer func() { _ = crawlRun.Close() }()

		sched = scheduler.New(schedule, st, scheduler.DefaultLockKey, func(ctx context.Context) error {
			return crawlRun.RunLocked(ctx, nil)
		})
	}

	app := &api.App{
		Store:       st,
		Analytics:   analytics.New(st),
		LLM:         llmClient,
		Pipeline:    pip,
		CrawlRunner: crawlRun,
		Scheduler:   sched,
		CVMatcher:   cvMatcher,
		Cfg:         &cfg,
		Log:         log,
	}

	bgCtx, bgCancel := context.WithCancel(ctx)
	var bgWG sync.WaitGroup
	if !cfg.WebOnly {
		bgWG.Add(2)
		go func() {
			defer bgWG.Done()
			if err := pip.RunLoop(bgCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("pipeline loop stopped", "error", err)
			}
		}()
		go func() {
			defer bgWG.Done()
			if err := sched.RunScheduler(bgCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("scheduler stopped", "error", err)
			}
		}()
	}

	err = app.Run(ctx)
	bgCancel()
	bgWG.Wait()
	return err
}

func buildLLMClients(cfg config.Config) (chatClient, embedClient *llm.Client) {
	timeout := time.Duration(cfg.LLMTimeoutSeconds) * time.Second
	chatClient = llm.New(cfg.LLMBaseURL, cfg.LLMAPIKey, timeout).
		WithEmbeddingDims(cfg.EmbeddingDims).
		WithRPMLimit(cfg.LLMRPMLimit)
	if cfg.EmbeddingBaseURL != cfg.LLMBaseURL || cfg.EmbeddingAPIKey != cfg.LLMAPIKey {
		embedClient = llm.New(cfg.EmbeddingBaseURL, cfg.EmbeddingAPIKey, timeout).
			WithEmbeddingDims(cfg.EmbeddingDims).
			WithRPMLimit(cfg.LLMRPMLimit)
	} else {
		embedClient = chatClient
	}
	return chatClient, embedClient
}

func boardConfigFromCfg(cfg config.Config) runner.BoardConfig {
	return runner.BoardConfig{
		Greenhouse:      cfg.GreenhouseBoards,
		SmartRecruiters: cfg.SmartRecruitersBoards,
		Ashby:           cfg.AshbyBoards,
	}
}

func buildPipeline(st *store.Store, chatClient, embedClient *llm.Client, cfg config.Config, log *slog.Logger) *pipeline.Pipeline {
	return pipeline.New(st, chatClient, cfg.LLMModelExtract, cfg.EmbeddingModel, cfg.LLMDailyTokenBudget, cfg.USDToVNDRate).
		WithEmbedClient(embedClient).
		WithWorkers(cfg.PipelineWorkers).
		WithMaxConsecutiveErrors(cfg.PipelineMaxConsecutiveErrors).
		WithLogger(log)
}

func runPostCrawlMaintenance(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) {
	if ctx.Err() != nil {
		return
	}
	if cfg.CompactAfterDedup {
		if n, err := st.CompactFinalizedPostings(ctx); err != nil {
			log.Warn("compact finalized postings failed", "error", err)
		} else {
			log.Info("compacted finalized postings", "count", n)
		}
	}
	if !cfg.EnableCVMatch && cfg.EmbeddingRetentionDays > 0 {
		if n, err := st.PruneOldEmbeddings(ctx, cfg.EmbeddingRetentionDays); err != nil {
			log.Warn("prune old embeddings failed", "error", err)
		} else {
			log.Info("pruned old embeddings", "count", n, "retention_days", cfg.EmbeddingRetentionDays)
		}
	}
	if cfg.DedupDecisionRetentionDays > 0 {
		if n, err := st.PruneOldDedupDecisions(ctx, cfg.DedupDecisionRetentionDays); err != nil {
			log.Warn("prune old dedup decisions failed", "error", err)
		} else {
			log.Info("pruned old dedup decisions", "count", n, "retention_days", cfg.DedupDecisionRetentionDays)
		}
	}
	if cfg.CrawlRunRetentionDays > 0 {
		if n, err := st.PruneOldCrawlRuns(ctx, cfg.CrawlRunRetentionDays); err != nil {
			log.Warn("prune old crawl runs failed", "error", err)
		} else {
			log.Info("pruned old crawl runs", "count", n, "retention_days", cfg.CrawlRunRetentionDays)
		}
	}
	if n, err := st.PruneOrphanCanonicals(ctx); err != nil {
		log.Warn("prune orphan canonical jobs failed", "error", err)
	} else {
		log.Info("pruned orphan canonical jobs", "count", n)
	}
}

func runCrawl(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("crawl", flag.ContinueOnError)
	sourcesFlag := fs.String("source", "", "comma-separated sources to crawl (default: all enabled)")
	maxPagesFlag := fs.Int("max-pages", crawler.DefaultMaxListPages, "max list pages per source")
	if err := fs.Parse(args); err != nil {
		return err
	}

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

	crawlCtx, cancel := context.WithTimeout(ctx, crawlTimeout)
	defer cancel()

	llmClient, embedClient := buildLLMClients(cfg)
	pip := buildPipeline(st, llmClient, embedClient, cfg, log)

	fetcher := crawler.NewFetcher(crawler.WithRealBrowser(), crawler.WithMaxListPages(*maxPagesFlag), crawler.WithLogger(log))
	crawlRun := runner.New(st, fetcher, pip, scheduler.DefaultLockKey, log).
		WithBoardConfig(boardConfigFromCfg(cfg))
	defer func() { _ = crawlRun.Close() }()

	var sources []string
	if *sourcesFlag != "" {
		for _, s := range strings.Split(*sourcesFlag, ",") {
			if s = strings.TrimSpace(s); s != "" {
				sources = append(sources, s)
			}
		}
	}
	crawlErr := crawlRun.Run(crawlCtx, sources)

	// Always run post-crawl maintenance (even after crawl/pipeline timeout or circuit trip)
	// using a fresh bounded context canceled only if parent SIGINT/SIGTERM ctx was canceled.
	if ctx.Err() == nil {
		maintCtx, maintCancel := context.WithTimeout(ctx, maintenanceTimeout)
		defer maintCancel()
		runPostCrawlMaintenance(maintCtx, st, cfg, log)
	}

	if crawlErr != nil {
		return crawlErr
	}

	log.Info("crawl complete")
	return nil
}

func runReprocess(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("reprocess", flag.ContinueOnError)
	sinceFlag := fs.String("since", "", "only reset postings last_seen_at >= RFC3339 timestamp")
	deadOnlyFlag := fs.Bool("dead-only", false, "only retry dead/failed postings without touching done postings")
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

	cfg, err := config.LoadDBOnly()
	if err != nil {
		return err
	}
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	var n int64
	if *deadOnlyFlag {
		n, err = st.RetryDead(ctx)
	} else {
		n, err = st.ResetForReprocess(ctx, since)
	}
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
	cfg, err := config.LoadDBOnly()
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
