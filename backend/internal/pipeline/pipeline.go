// Package pipeline runs the extraction/deduplication worker pool (§4.2).
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"job-market-listener/backend/internal/dedup"
	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/prompts"
)

const (
	// maxAttempts is the maximum extraction attempts before a posting goes dead.
	maxAttempts = 3
	// defaultBatch is how many postings are claimed per round.
	defaultBatch = 20
	// defaultWorkerN is the pipeline worker pool size.
	defaultWorkerN = 4
	// defaultMaxConsecutiveErrors is the consecutive provider error threshold that opens the circuit breaker.
	defaultMaxConsecutiveErrors = 5
	// defaultLoopInterval is how often RunLoop polls when idle.
	defaultLoopInterval = 1 * time.Minute
	// startupStaleAfter is the shorter age threshold used on startup to quickly recover
	// postings left in 'processing' after an abrupt crash/restart.
	startupStaleAfter = 5 * time.Minute
	// defaultStaleAfter is the age after which a 'processing' posting is recovered periodically.
	defaultStaleAfter = 15 * time.Minute
	// releaseTimeout bounds ReleaseToPending/ReleaseClaimedPosting on shutdown/circuit-trip.
	releaseTimeout = 5 * time.Second
	// drainDeadlineReserve stops claiming new batches when remaining context deadline is within this reserve.
	drainDeadlineReserve = 30 * time.Second
)

// ErrCircuitOpen is returned by Pipeline.Run when the circuit breaker trips due to
// a non-retryable provider/configuration error or repeated consecutive provider errors.
var ErrCircuitOpen = errors.New("pipeline circuit breaker open")

// storeOps holds function seams used in unit tests without live Postgres.
// In production, every field delegates directly to *store.Store.
type storeOps struct {
	claimPendingExtraction func(ctx context.Context, limit int) ([]store.JobPosting, error)
	releaseToPending       func(ctx context.Context, id int64) error
	releaseClaimedPosting  func(ctx context.Context, id int64, errMsg string) error
	recoverStaleProcessing func(ctx context.Context, olderThan time.Duration) (int64, error)
	listPendingDedup       func(ctx context.Context, limit int) ([]store.JobPosting, error)
	markExtracted          func(ctx context.Context, id int64, metrics store.ExtractedMetrics, version int) error
	markExtractFailed      func(ctx context.Context, id int64, errMsg string, maxAttempts int) error
	findDedupCandidates    func(ctx context.Context, title string, embedding []float32, companyNorm string, city *string, postedAt *time.Time, excludeSource string) ([]store.DedupCandidate, error)
	createCanonical        func(ctx context.Context, c store.CanonicalJob, embedding []float32) (int64, error)
	updateCanonical        func(ctx context.Context, id int64, c store.CanonicalJob, embedding []float32, lastSeen time.Time) (bool, int, error)
	mergeIntoCanonical     func(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error
	markDedupResult        func(ctx context.Context, postingID int64, canonicalID *int64, status string) error
	getDedupDecision       func(ctx context.Context, postingID, canonicalID int64) (*store.DedupDecision, error)
	saveDedupDecision      func(ctx context.Context, d store.DedupDecision) error
	tokensUsedToday        func(ctx context.Context) (int64, error)
	recordLLMUsage         func(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error
}

func opsFromStore(st *store.Store) storeOps {
	return storeOps{
		claimPendingExtraction: st.ClaimPendingExtraction,
		releaseToPending:       st.ReleaseToPending,
		releaseClaimedPosting:  st.ReleaseClaimedPosting,
		recoverStaleProcessing: st.RecoverStaleProcessing,
		listPendingDedup:       st.ListPendingDedup,
		markExtracted:          st.MarkExtracted,
		markExtractFailed:      st.MarkExtractFailed,
		findDedupCandidates:    st.FindDedupCandidates,
		createCanonical:        st.CreateCanonical,
		updateCanonical:        st.UpdateCanonical,
		mergeIntoCanonical:     st.MergeIntoCanonical,
		markDedupResult:        st.MarkDedupResult,
		getDedupDecision:       st.GetDedupDecision,
		saveDedupDecision:      st.SaveDedupDecision,
		tokensUsedToday:        st.TokensUsedToday,
		recordLLMUsage:         st.RecordLLMUsage,
	}
}

// runCircuit tracks consecutive provider errors and trips fast on non-retryable errors
// or repeated provider outages across concurrent pipeline workers.
type runCircuit struct {
	mu                   sync.Mutex
	maxConsecutiveErrors int
	consecutiveErrors    int
	open                 bool
	tripErr              error
	cancel               context.CancelFunc
	logger               *slog.Logger
}

func newRunCircuit(maxConsec int, cancel context.CancelFunc, logger *slog.Logger) *runCircuit {
	if logger == nil {
		logger = slog.Default()
	}
	return &runCircuit{
		maxConsecutiveErrors: maxConsec,
		cancel:               cancel,
		logger:               logger,
	}
}

func (c *runCircuit) recordSuccess() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.consecutiveErrors = 0
	c.mu.Unlock()
}

func (c *runCircuit) isOpen() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open
}

func (c *runCircuit) err() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tripErr
}

func (c *runCircuit) setCancel(cancel context.CancelFunc) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancel = cancel
	alreadyOpen := c.open
	c.mu.Unlock()
	if alreadyOpen && cancel != nil {
		cancel()
	}
}

func (c *runCircuit) recordError(stage string, postingID int64, err error) (bool, error) {
	if c == nil || c.maxConsecutiveErrors <= 0 || err == nil {
		return false, nil
	}
	nonRetryable := llm.IsNonRetryable(err)
	if !nonRetryable && !llm.IsProviderError(err) {
		return false, nil
	}

	c.mu.Lock()
	if c.open {
		openErr := c.tripErr
		c.mu.Unlock()
		return true, openErr
	}
	c.consecutiveErrors++
	if !nonRetryable && c.consecutiveErrors < c.maxConsecutiveErrors {
		c.mu.Unlock()
		return false, nil
	}
	c.open = true
	c.tripErr = fmt.Errorf("%w: %v", ErrCircuitOpen, err)
	openErr := c.tripErr
	consec := c.consecutiveErrors
	cancel := c.cancel
	c.mu.Unlock()

	reason := "consecutive provider errors reached threshold"
	if nonRetryable {
		reason = "non-retryable provider or configuration error"
	}
	c.logger.Error("pipeline circuit breaker opened; stopping drain",
		"reason", reason,
		"stage", stage,
		"posting_id", postingID,
		"consecutive_errors", consec,
		"threshold", c.maxConsecutiveErrors,
		"error", err,
	)
	if cancel != nil {
		cancel()
	}
	return true, openErr
}

// ActiveWorker describes a single posting currently being processed by a pipeline worker.
type ActiveWorker struct {
	PostingID int64
	Source    string
	Title     string
	Step      string // "extracting_llm" | "embedding" | "saving" | "deduplicating" | "tier3_llm"
	StartedAt time.Time
}

// RuntimeSnapshot captures a point-in-time concurrency-safe view of pipeline execution.
type RuntimeSnapshot struct {
	Active           bool
	Stage            string // "idle" | "recovering" | "extracting" | "deduping" | "budget_paused"
	StartedAt        *time.Time
	LastFinishedAt   *time.Time
	SessionProcessed int64
	SessionFailed    int64
	WorkerCapacity   int
	CurrentItems     []ActiveWorker // sorted by StartedAt asc
	LastError        *string
	LastErrorAt      *time.Time
}

// Pipeline drives extract → validate → save → embed → dedup for pending postings.
type Pipeline struct {
	store                *store.Store
	ops                  storeOps
	llm                  *llm.Client
	embedLLM             *llm.Client
	extractModel         string
	embedModel           string
	dailyBudget          int64
	usdToVND             int64
	workerN              int
	maxConsecutiveErrors int
	version              int
	loopInterval         time.Duration
	staleAfter           time.Duration
	wakeCh               chan struct{}
	dedupMu              sync.Mutex
	runMu                sync.Mutex
	logger               *slog.Logger

	progMu           sync.RWMutex
	active           bool
	stage            string
	startedAt        *time.Time
	lastFinishedAt   *time.Time
	sessionProcessed int64
	sessionFailed    int64
	workers          map[int64]ActiveWorker
	lastErr          *string
	lastErrAt        *time.Time
}

// New builds a Pipeline wired to concrete *store.Store and *llm.Client.
func New(st *store.Store, llmClient *llm.Client, extractModel, embedModel string, dailyBudget, usdToVND int64) *Pipeline {
	if st == nil || llmClient == nil {
		panic("pipeline: store and llm are required")
	}
	return &Pipeline{
		store:                st,
		ops:                  opsFromStore(st),
		llm:                  llmClient,
		extractModel:         extractModel,
		embedModel:           embedModel,
		dailyBudget:          dailyBudget,
		usdToVND:             usdToVND,
		workerN:              defaultWorkerN,
		maxConsecutiveErrors: defaultMaxConsecutiveErrors,
		version:              1,
		loopInterval:         defaultLoopInterval,
		staleAfter:           defaultStaleAfter,
		wakeCh:               make(chan struct{}, 1),
		logger:               slog.Default(),
		stage:                "idle",
		workers:              make(map[int64]ActiveWorker),
	}
}

// WithWorkers overrides the worker pool concurrency when n > 0.
func (p *Pipeline) WithWorkers(n int) *Pipeline {
	if p != nil && n > 0 {
		p.workerN = n
	}
	return p
}

// WithEmbedClient configures a dedicated LLM client for embedding requests.
// When nil, the primary chat LLM client is used.
func (p *Pipeline) WithEmbedClient(c *llm.Client) *Pipeline {
	if p != nil {
		p.embedLLM = c
	}
	return p
}

// WithMaxConsecutiveErrors configures the circuit breaker threshold.
// Setting n == 0 disables the circuit breaker.
func (p *Pipeline) WithMaxConsecutiveErrors(n int) *Pipeline {
	if p != nil && n >= 0 {
		p.maxConsecutiveErrors = n
	}
	return p
}

func (p *Pipeline) embedClient() *llm.Client {
	if p.embedLLM != nil {
		return p.embedLLM
	}
	return p.llm
}

// Snapshot returns a concurrency-safe runtime telemetry snapshot of the pipeline.
func (p *Pipeline) Snapshot() RuntimeSnapshot {
	if p == nil {
		return RuntimeSnapshot{Stage: "idle", CurrentItems: []ActiveWorker{}}
	}
	p.progMu.RLock()
	defer p.progMu.RUnlock()

	stage := p.stage
	if stage == "" {
		stage = "idle"
	}
	items := make([]ActiveWorker, 0, len(p.workers))
	for _, w := range p.workers {
		items = append(items, w)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].StartedAt.Equal(items[j].StartedAt) {
			return items[i].StartedAt.Before(items[j].StartedAt)
		}
		return items[i].PostingID < items[j].PostingID
	})
	return RuntimeSnapshot{
		Active:           p.active,
		Stage:            stage,
		StartedAt:        copyTimePtr(p.startedAt),
		LastFinishedAt:   copyTimePtr(p.lastFinishedAt),
		SessionProcessed: p.sessionProcessed,
		SessionFailed:    p.sessionFailed,
		WorkerCapacity:   p.workerN,
		CurrentItems:     items,
		LastError:        copyStrPtr(p.lastErr),
		LastErrorAt:      copyTimePtr(p.lastErrAt),
	}
}

func (p *Pipeline) setStage(stage string) {
	p.progMu.Lock()
	p.stage = stage
	p.progMu.Unlock()
}

func (p *Pipeline) setWorker(postingID int64, source, title, step string) {
	p.progMu.Lock()
	defer p.progMu.Unlock()
	if p.workers == nil {
		p.workers = make(map[int64]ActiveWorker)
	}
	started := time.Now().UTC()
	if existing, ok := p.workers[postingID]; ok && !existing.StartedAt.IsZero() {
		started = existing.StartedAt
	}
	p.workers[postingID] = ActiveWorker{
		PostingID: postingID,
		Source:    source,
		Title:     title,
		Step:      step,
		StartedAt: started,
	}
}

func (p *Pipeline) clearWorker(postingID int64) {
	p.progMu.Lock()
	delete(p.workers, postingID)
	p.progMu.Unlock()
}

func (p *Pipeline) recordSuccess() {
	p.progMu.Lock()
	p.sessionProcessed++
	p.progMu.Unlock()
}

func (p *Pipeline) recordFailure(errMsg string) {
	clean := sanitizeError(errMsg, 160)
	now := time.Now().UTC()
	p.progMu.Lock()
	p.sessionFailed++
	p.lastErr = &clean
	p.lastErrAt = &now
	p.progMu.Unlock()
}

// WithLogger sets a custom logger.
func (p *Pipeline) WithLogger(l *slog.Logger) *Pipeline {
	if l != nil {
		p.logger = l
	}
	return p
}

// Wake nudges RunLoop to immediately check for pending work (non-blocking).
func (p *Pipeline) Wake() {
	if p == nil || p.wakeCh == nil {
		return
	}
	select {
	case p.wakeCh <- struct{}{}:
	default:
	}
}

// RunDrain is an alias for Run, draining all currently pending extractions and dedups.
func (p *Pipeline) RunDrain(ctx context.Context) error {
	return p.Run(ctx)
}

func (p *Pipeline) recoverStale(ctx context.Context) error {
	if p.ops.recoverStaleProcessing == nil {
		return nil
	}
	olderThan := p.staleAfter
	if olderThan <= 0 {
		olderThan = defaultStaleAfter
	}
	n, err := p.ops.recoverStaleProcessing(ctx, olderThan)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.logger.Warn("recover stale processing failed", "error", err)
		return nil
	}
	if n > 0 {
		p.logger.Info("recovered stale processing postings", "count", n, "older_than", olderThan)
	}
	return nil
}

func remainingBudgetExceeded(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return false
	}
	return time.Until(deadline) <= drainDeadlineReserve
}

// RunLoop runs continuously in the background for `jml serve`:
// recovers stale 'processing' rows on startup, drains immediately, and re-runs
// whenever woken via Wake() or on each periodic tick until ctx is cancelled.
func (p *Pipeline) RunLoop(ctx context.Context) error {
	startupStale := startupStaleAfter
	if p.staleAfter > 0 && p.staleAfter < startupStale {
		startupStale = p.staleAfter
	}
	p.setStage("recovering")
	if n, err := p.ops.recoverStaleProcessing(ctx, startupStale); err != nil {
		if ctx.Err() != nil {
			p.setStage("idle")
			return ctx.Err()
		}
		p.logger.Warn("recover stale processing failed", "error", err)
	} else if n > 0 {
		p.logger.Info("recovered stale processing postings", "count", n)
	}
	if ctx.Err() != nil {
		p.setStage("idle")
		return ctx.Err()
	}

	if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		p.logger.Error("pipeline initial drain error", "error", err)
	}

	interval := p.loopInterval
	if interval <= 0 {
		interval = defaultLoopInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.wakeCh:
			if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				p.logger.Error("pipeline wake drain error", "error", err)
			}
		case <-ticker.C:
			p.setStage("recovering")
			if n, err := p.ops.recoverStaleProcessing(ctx, p.staleAfter); err == nil && n > 0 {
				p.logger.Info("recovered stale processing postings", "count", n)
			}
			if ctx.Err() != nil {
				p.setStage("idle")
				return ctx.Err()
			}
			if err := p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				p.logger.Error("pipeline periodic drain error", "error", err)
			}
		}
	}
}

// Run processes all pending extractions in bounded batches, waiting for each batch
// to finish before checking the daily token budget and claiming the next batch,
// then drains any postings whose extraction is 'done' with dedup 'pending'.
func (p *Pipeline) Run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	now := time.Now().UTC()
	p.progMu.Lock()
	p.active = true
	p.stage = "recovering"
	p.startedAt = &now
	p.sessionProcessed = 0
	p.sessionFailed = 0
	p.progMu.Unlock()

	budgetPaused := false
	defer func() {
		fin := time.Now().UTC()
		p.progMu.Lock()
		p.active = false
		if budgetPaused {
			p.stage = "budget_paused"
		} else {
			p.stage = "idle"
		}
		p.lastFinishedAt = &fin
		p.workers = make(map[int64]ActiveWorker)
		p.progMu.Unlock()
	}()

	// Recover any 'processing' rows left behind by a previously hard-killed run.
	if err := p.recoverStale(ctx); err != nil {
		return err
	}
	p.setStage("extracting")

	workerN := p.workerN
	if workerN < 1 {
		workerN = defaultWorkerN
	}
	sem := make(chan struct{}, workerN)
	cb := newRunCircuit(p.maxConsecutiveErrors, nil, p.logger)

	// Phase 1: Drain pending extractions in bounded batches.
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if cerr := cb.err(); cerr != nil {
			return cerr
		}
		if remainingBudgetExceeded(ctx) {
			p.logger.Warn("pipeline approaching context deadline; stopping extraction drain cleanly", "reserve", drainDeadlineReserve)
			if err := ctx.Err(); err != nil {
				return err
			}
			return context.DeadlineExceeded
		}
		used, err := p.ops.tokensUsedToday(ctx)
		if err != nil {
			if ctx.Err() == nil {
				p.recordFailure(err.Error())
			}
			return fmt.Errorf("tokens used today: %w", err)
		}
		if used >= p.dailyBudget {
			p.logger.Warn("daily LLM budget exceeded; stopping extraction for the day",
				"used", used, "budget", p.dailyBudget)
			budgetPaused = true
			return nil
		}
		batch, err := p.ops.claimPendingExtraction(ctx, defaultBatch)
		if err != nil {
			if ctx.Err() == nil {
				p.recordFailure(err.Error())
			}
			return fmt.Errorf("claim pending extraction: %w", err)
		}
		if len(batch) == 0 {
			break
		}

		batchCtx, batchCancel := context.WithCancel(ctx)
		cb.setCancel(batchCancel)

		var wg sync.WaitGroup
		for _, posting := range batch {
			wg.Add(1)
			go func(j store.JobPosting) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-batchCtx.Done():
					p.releaseToPending(ctx, j.ID)
					return
				}
				if err := p.processItem(ctx, batchCtx, cb, j); err != nil &&
					!errors.Is(err, context.Canceled) &&
					!errors.Is(err, ErrCircuitOpen) {
					p.logger.Error("process item failed", "posting_id", j.ID, "error", err)
				}
			}(posting)
		}
		wg.Wait()
		batchCancel()

		if cerr := cb.err(); cerr != nil {
			return cerr
		}
	}

	if cerr := cb.err(); cerr != nil {
		return cerr
	}

	// Phase 2: Drain any postings with extraction_status='done' AND dedup_status='pending'.
	p.setStage("deduping")
	paused, err := p.drainPendingDedupTracked(ctx, cb)
	if paused {
		budgetPaused = true
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

func (p *Pipeline) drainPendingDedup(ctx context.Context) error {
	cb := newRunCircuit(p.maxConsecutiveErrors, nil, p.logger)
	_, err := p.drainPendingDedupTracked(ctx, cb)
	return err
}

func (p *Pipeline) drainPendingDedupTracked(ctx context.Context, cb *runCircuit) (bool, error) {
	if p.ops.listPendingDedup == nil {
		return false, nil
	}
	p.dedupMu.Lock()
	defer p.dedupMu.Unlock()

	seen := map[int64]struct{}{}
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if cerr := cb.err(); cerr != nil {
			return false, cerr
		}
		if remainingBudgetExceeded(ctx) {
			p.logger.Warn("pipeline approaching context deadline; stopping dedup drain cleanly", "reserve", drainDeadlineReserve)
			if err := ctx.Err(); err != nil {
				return false, err
			}
			return false, context.DeadlineExceeded
		}
		used, err := p.ops.tokensUsedToday(ctx)
		if err != nil {
			if ctx.Err() == nil {
				p.recordFailure(err.Error())
			}
			return false, fmt.Errorf("tokens used today: %w", err)
		}
		if used >= p.dailyBudget {
			p.logger.Warn("daily LLM budget exceeded; pausing pending dedup",
				"used", used, "budget", p.dailyBudget)
			return true, nil
		}
		batch, err := p.ops.listPendingDedup(ctx, defaultBatch)
		if err != nil {
			if ctx.Err() == nil {
				p.recordFailure(err.Error())
			}
			return false, fmt.Errorf("list pending dedup: %w", err)
		}
		if len(batch) == 0 {
			return false, nil
		}
		progress := false
		for _, j := range batch {
			if _, ok := seen[j.ID]; ok {
				continue
			}
			seen[j.ID] = struct{}{}
			progress = true
			if err := p.dedupExtractedPosting(ctx, cb, j); err != nil {
				if errors.Is(err, ErrCircuitOpen) {
					return false, err
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if llm.IsProviderError(err) {
					p.logger.Warn("pending dedup deferred after provider error", "posting_id", j.ID, "error", err)
					continue
				}
				p.logger.Error("pending dedup failed", "posting_id", j.ID, "error", err)
				_ = p.ops.markDedupResult(ctx, j.ID, nil, "failed")
			}
		}
		if !progress {
			return false, nil
		}
	}
}

func (p *Pipeline) dedupExtractedPosting(ctx context.Context, cb *runCircuit, j store.JobPosting) error {
	defer p.clearWorker(j.ID)
	title := sanitizeTitle(j.RawTitle)
	p.setWorker(j.ID, j.Source, title, "deduplicating")

	if j.ExtractedMetrics == nil {
		j.ExtractedMetrics = &store.ExtractedMetrics{}
	}
	m := j.ExtractedMetrics
	vecText := buildEmbeddingText(j.RawTitle, m)
	vecs, usage, err := p.embedClient().Embed(ctx, p.embedModel, []string{vecText})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.recordFailure(err.Error())
		p.logger.Warn("posting processing failed",
			"posting_id", j.ID,
			"stage", "dedup_embed",
			"attempt", j.ExtractionAttempts+1,
			"error", sanitizeError(err.Error(), 300),
		)
		if tripped, openErr := cb.recordError("dedup_embed", j.ID, err); tripped {
			return openErr
		}
		return fmt.Errorf("embed for pending dedup: %w", err)
	}
	cb.recordSuccess()
	if err := p.ops.recordLLMUsage(ctx, "embed", p.embedModel, usage.PromptTokens, usage.CompletionTokens); err != nil {
		if ctx.Err() == nil {
			p.recordFailure(err.Error())
		}
		return fmt.Errorf("record embed usage: %w", err)
	}
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		err := errors.New("empty embedding for pending dedup")
		p.recordFailure(err.Error())
		return err
	}
	city := pickCity(m.City, j.City)
	if err := p.dedupItem(ctx, cb, j, orEmpty(j.CompanyNorm), city, j.PostedAt, vecs[0], m.Skills); err != nil {
		if ctx.Err() == nil && !errors.Is(err, ErrCircuitOpen) {
			p.recordFailure(err.Error())
		}
		return err
	}
	p.recordSuccess()
	return nil
}

func (p *Pipeline) releaseToPending(ctx context.Context, id int64) {
	if p.ops.releaseToPending == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if err := p.ops.releaseToPending(rctx, id); err != nil {
		p.logger.Error("release to pending failed", "posting_id", id, "error", err)
	}
}

func (p *Pipeline) releaseClaimedPosting(ctx context.Context, id int64, errMsg string) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if p.ops.releaseClaimedPosting != nil {
		if err := p.ops.releaseClaimedPosting(rctx, id, errMsg); err != nil {
			p.logger.Error("release claimed posting failed", "posting_id", id, "error", err)
		}
		return
	}
	if p.ops.releaseToPending != nil {
		if err := p.ops.releaseToPending(rctx, id); err != nil {
			p.logger.Error("release to pending failed", "posting_id", id, "error", err)
		}
	}
}

// processItem handles one posting: extract → validate → save metrics → embed → dedup.
func (p *Pipeline) processItem(parentCtx, batchCtx context.Context, cb *runCircuit, j store.JobPosting) error {
	defer p.clearWorker(j.ID)
	if batchCtx.Err() != nil {
		p.releaseToPending(parentCtx, j.ID)
		return batchCtx.Err()
	}

	title := sanitizeTitle(j.RawTitle)

	// --- Extract (LLM_MODEL_EXTRACT) ---
	p.setWorker(j.ID, j.Source, title, "extracting_llm")
	system, err := readPrompt("extract_jd.txt")
	if err != nil {
		return p.fail(parentCtx, j, "prompt", fmt.Sprintf("prompt load: %v", err))
	}
	content, usage, err := p.llm.Chat(batchCtx, p.extractModel, system, postingBody(j), true)
	if err != nil {
		if parentCtx.Err() != nil || cb.isOpen() || batchCtx.Err() != nil {
			p.releaseToPending(parentCtx, j.ID)
			return batchCtx.Err()
		}
		errMsg := fmt.Sprintf("extract llm: %v", err)
		if tripped, openErr := cb.recordError("extract", j.ID, err); tripped {
			p.recordFailure(errMsg)
			p.releaseClaimedPosting(parentCtx, j.ID, errMsg)
			return openErr
		}
		return p.fail(parentCtx, j, "extract", errMsg)
	}
	cb.recordSuccess()

	if err := p.ops.recordLLMUsage(parentCtx, "extract", p.extractModel, usage.PromptTokens, usage.CompletionTokens); err != nil {
		p.releaseToPending(parentCtx, j.ID)
		p.recordFailure(err.Error())
		return fmt.Errorf("record extract usage: %w", err)
	}

	var wire extractedMetricsWire
	if err := json.Unmarshal([]byte(llm.TrimJSONFence(content)), &wire); err != nil {
		return p.fail(parentCtx, j, "parse", fmt.Sprintf("invalid extract JSON: %v", err))
	}
	metrics := wire.toStoreMetrics()

	// --- Validate & normalize experience range ---
	if err := validateAndSanitizeMetrics(&metrics); err != nil {
		return p.fail(parentCtx, j, "validate", fmt.Sprintf("validation: %v", err))
	}

	// Salary normalization → VND monthly, respecting salary_period.
	period := strPtrDeref(metrics.SalaryPeriod)
	if period == "" {
		period = "month"
	}
	minVND, maxVND, err := ToMonthlyVND(
		float64Ptr(metrics.SalaryMin),
		float64Ptr(metrics.SalaryMax),
		strPtrDeref(metrics.SalaryCurrency),
		period,
		p.usdToVND,
	)
	if err != nil {
		return p.fail(parentCtx, j, "salary", fmt.Sprintf("salary normalize: %v", err))
	}
	metrics.SalaryMinVND = minVND
	metrics.SalaryMaxVND = maxVND

	// --- Save extracted metrics immediately BEFORE Embed() ---
	// If Embed() fails or budget/circuit trips later, extracted_metrics is preserved
	// and Phase 2 / future runs will resume from dedup_status='pending' without re-extracting.
	p.setWorker(j.ID, j.Source, title, "saving")
	if err := p.ops.markExtracted(parentCtx, j.ID, metrics, p.version); err != nil {
		if parentCtx.Err() != nil {
			p.releaseToPending(parentCtx, j.ID)
			return parentCtx.Err()
		}
		p.recordFailure(err.Error())
		return fmt.Errorf("mark extracted: %w", err)
	}
	j.ExtractedMetrics = &metrics
	j.ExtractionStatus = "done"

	if batchCtx.Err() != nil {
		return batchCtx.Err()
	}

	// Budget check before the embed LLM call.
	used, err := p.ops.tokensUsedToday(parentCtx)
	if err != nil {
		p.recordFailure(err.Error())
		return fmt.Errorf("tokens used today: %w", err)
	}
	if used >= p.dailyBudget {
		p.logger.Warn("daily LLM budget exceeded before embed; keeping extracted metrics for pending dedup",
			"posting_id", j.ID)
		return nil
	}

	// --- Embed (EMBEDDING_MODEL) ---
	p.setWorker(j.ID, j.Source, title, "embedding")
	vecText := buildEmbeddingText(j.RawTitle, &metrics)
	vecs, usage, err := p.embedClient().Embed(batchCtx, p.embedModel, []string{vecText})
	if err != nil {
		if parentCtx.Err() != nil || cb.isOpen() || batchCtx.Err() != nil {
			return batchCtx.Err()
		}
		errMsg := fmt.Sprintf("embed llm: %v", err)
		p.recordFailure(errMsg)
		p.logger.Warn("posting processing failed",
			"posting_id", j.ID,
			"stage", "embed",
			"attempt", j.ExtractionAttempts+1,
			"error", sanitizeError(errMsg, 300),
		)
		if tripped, openErr := cb.recordError("embed", j.ID, err); tripped {
			return openErr
		}
		// Leave posting in extraction_status='done', dedup_status='pending' so Phase 2 or a future run retries embed.
		return nil
	}
	cb.recordSuccess()

	if err := p.ops.recordLLMUsage(parentCtx, "embed", p.embedModel, usage.PromptTokens, usage.CompletionTokens); err != nil {
		p.recordFailure(err.Error())
		return fmt.Errorf("record embed usage: %w", err)
	}
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		p.recordFailure("empty embedding")
		p.logger.Warn("posting processing failed",
			"posting_id", j.ID,
			"stage", "embed",
			"attempt", j.ExtractionAttempts+1,
			"error", "empty embedding",
		)
		return nil
	}

	// --- Dedup (Tier 2 + Tier 3) ---
	p.setWorker(j.ID, j.Source, title, "deduplicating")
	city := pickCity(metrics.City, j.City)
	if err := p.dedupItem(batchCtx, cb, j, orEmpty(j.CompanyNorm), city, j.PostedAt, vecs[0], metrics.Skills); err != nil {
		if parentCtx.Err() == nil && !errors.Is(err, ErrCircuitOpen) {
			p.recordFailure(err.Error())
		}
		return err
	}
	p.recordSuccess()
	return nil
}

func buildEmbeddingText(rawTitle string, m *store.ExtractedMetrics) string {
	if m == nil {
		return rawTitle
	}
	return strings.Join([]string{
		rawTitle,
		strPtrDeref(m.Role),
		strPtrDeref(m.Level),
		strings.Join(m.Skills, " "),
		strPtrDeref(m.Summary),
	}, " ")
}

func pickCity(extracted, raw *string) *string {
	if extracted != nil {
		if c := NormalizeCity(*extracted); c != "" {
			return &c
		}
	}
	if raw != nil {
		if c := NormalizeCity(*raw); c != "" {
			return &c
		}
	}
	return nil
}

func (p *Pipeline) dedupItem(ctx context.Context, cb *runCircuit, j store.JobPosting, companyNorm string, city *string, postedAt *time.Time, embedding []float32, skills []string) error {
	if j.CanonicalJobID != nil && *j.CanonicalJobID > 0 && p.ops.updateCanonical != nil {
		updated, sourceCount, err := p.ops.updateCanonical(ctx, *j.CanonicalJobID, p.buildCanonical(j, skills), embedding, j.LastSeenAt)
		if err != nil {
			return fmt.Errorf("update canonical: %w", err)
		}
		if updated {
			status := "canonical_created"
			if sourceCount > 1 {
				status = "linked"
			}
			if err := p.ops.markDedupResult(ctx, j.ID, j.CanonicalJobID, status); err != nil {
				return fmt.Errorf("mark dedup result: %w", err)
			}
			p.logger.Info("dedup decide",
				"posting_id", j.ID,
				"action", "update_existing",
				"target", *j.CanonicalJobID,
				"reason", "posting already linked to canonical",
			)
			return nil
		}
		p.logger.Warn("linked canonical missing; falling back to dedup",
			"posting_id", j.ID,
			"canonical_id", *j.CanonicalJobID,
		)
	}

	candidates, err := p.ops.findDedupCandidates(ctx, j.RawTitle, embedding, companyNorm, city, postedAt, j.Source)
	if err != nil {
		return fmt.Errorf("find dedup candidates: %w", err)
	}

	action, targetID, reason := dedup.Decide(candidates)
	p.logger.Info("dedup decide", "posting_id", j.ID, "action", action, "target", targetID, "reason", reason)

	switch action {
	case dedup.ActionCreateNew:
		canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
		if err != nil {
			return fmt.Errorf("create canonical: %w", err)
		}
		targetID = &canonicalID
		if err := p.ops.markDedupResult(ctx, j.ID, targetID, "canonical_created"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
	case dedup.ActionAutoMerge:
		if err := p.ops.mergeIntoCanonical(ctx, *targetID, j.Source, skills, j.LastSeenAt); err != nil {
			return fmt.Errorf("merge canonical: %w", err)
		}
		if err := p.ops.markDedupResult(ctx, j.ID, targetID, "linked"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
	case dedup.ActionTier3:
		return p.tier3(ctx, cb, j, candidates, embedding, skills)
	}
	return nil
}

func (p *Pipeline) tier3(ctx context.Context, cb *runCircuit, j store.JobPosting, candidates []store.DedupCandidate, embedding []float32, skills []string) error {
	if len(candidates) == 0 {
		canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
		if err != nil {
			return fmt.Errorf("create canonical: %w", err)
		}
		if err := p.ops.markDedupResult(ctx, j.ID, &canonicalID, "canonical_created"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
		return nil
	}

	dedup.SortCandidates(candidates)
	cand := candidates[0]

	// Cache lookup first.
	cached, err := p.ops.getDedupDecision(ctx, j.ID, cand.CanonicalJobID)
	var dec dedup.Decision
	if err == nil && cached != nil {
		dec = dedup.Decision{
			Verdict:    cached.Verdict,
			Confidence: float64(cached.Confidence),
			Reason:     orEmpty(cached.Reason),
		}
		p.logger.Info("tier3 cache hit", "posting_id", j.ID, "verdict", dec.Verdict)
	} else {
		city := pickCity(nil, j.City)
		if j.ExtractedMetrics != nil {
			city = pickCity(j.ExtractedMetrics.City, j.City)
		}
		dp := dedup.Posting{
			ID:      j.ID,
			Title:   j.RawTitle,
			Company: orEmpty(j.CompanyRaw),
			City:    orEmpty(city),
			Body:    postingBody(j),
		}
		dc := dedup.CanonicalJob{
			ID:      cand.CanonicalJobID,
			Title:   cand.Title,
			Company: cand.CompanyRaw,
			City:    "",
			Summary: orEmpty(cand.Summary),
		}
		var usage llm.Usage
		p.setWorker(j.ID, j.Source, sanitizeTitle(j.RawTitle), "tier3_llm")
		dec, usage, err = dedup.RunTier3(ctx, p.extractModel, dp, dc, float64(cand.TitleSim), float64(cand.VecSim), p.llm)
		if usage.Requests > 0 || usage.PromptTokens > 0 || usage.CompletionTokens > 0 {
			if recErr := p.ops.recordLLMUsage(ctx, "dedup", p.extractModel, usage.PromptTokens, usage.CompletionTokens); recErr != nil {
				p.logger.Warn("record dedup llm usage failed", "posting_id", j.ID, "error", recErr)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if tripped, openErr := cb.recordError("tier3", j.ID, err); tripped {
				p.recordFailure(fmt.Sprintf("tier3 llm: %v", err))
				return openErr
			}
			p.logger.Warn("tier3 llm adjudication failed; treating as uncertain", "posting_id", j.ID, "error", err)
		} else {
			cb.recordSuccess()
			reasonCopy := dec.Reason
			if saveErr := p.ops.saveDedupDecision(ctx, store.DedupDecision{
				JobPostingID:         j.ID,
				CandidateCanonicalID: cand.CanonicalJobID,
				TitleSimilarity:      cand.TitleSim,
				VectorSimilarity:     &cand.VecSim,
				Verdict:              dec.Verdict,
				Confidence:           float32(dec.Confidence),
				Model:                p.extractModel,
				Reason:               &reasonCopy,
			}); saveErr != nil {
				return fmt.Errorf("save dedup decision: %w", saveErr)
			}
		}
	}

	if dedup.ShouldMerge(dec.Verdict, dec.Confidence) {
		if err := p.ops.mergeIntoCanonical(ctx, cand.CanonicalJobID, j.Source, skills, j.LastSeenAt); err != nil {
			return fmt.Errorf("merge canonical: %w", err)
		}
		if err := p.ops.markDedupResult(ctx, j.ID, &cand.CanonicalJobID, "linked"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
		return nil
	}

	// Not a duplicate → create new canonical.
	canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
	if err != nil {
		return fmt.Errorf("create canonical: %w", err)
	}
	if err := p.ops.markDedupResult(ctx, j.ID, &canonicalID, "canonical_created"); err != nil {
		return fmt.Errorf("mark dedup result: %w", err)
	}
	return nil
}

func (p *Pipeline) buildCanonical(j store.JobPosting, skills []string) store.CanonicalJob {
	m := j.ExtractedMetrics
	if m == nil {
		m = &store.ExtractedMetrics{}
	}
	city := pickCity(m.City, j.City)
	embedModel := p.embedModel
	return store.CanonicalJob{
		Title:             j.RawTitle,
		CompanyRaw:        orEmpty(j.CompanyRaw),
		CompanyNorm:       orEmpty(j.CompanyNorm),
		Role:              m.Role,
		Level:             m.Level,
		Skills:            skills,
		SalaryMin:         m.SalaryMin,
		SalaryMax:         m.SalaryMax,
		SalaryCurrency:    m.SalaryCurrency,
		SalaryNegotiable:  m.SalaryNegotiable,
		SalaryMinVND:      m.SalaryMinVND,
		SalaryMaxVND:      m.SalaryMaxVND,
		City:              city,
		District:          m.District,
		WorkMode:          m.WorkMode,
		ExpYearsMin:       m.ExpYearsMin,
		ExpYearsMax:       m.ExpYearsMax,
		LanguageReq:       m.LanguageReq,
		Domain:            m.Domain,
		Summary:           m.Summary,
		Sources:           []string{j.Source},
		PostedAt:          j.PostedAt,
		EmbeddingModel:    &embedModel,
		ExtractionVersion: p.version,
	}
}

func (p *Pipeline) createCanonical(ctx context.Context, j store.JobPosting, embedding []float32, skills []string) (int64, error) {
	return p.ops.createCanonical(ctx, p.buildCanonical(j, skills), embedding)
}

func (p *Pipeline) fail(ctx context.Context, j store.JobPosting, stage, msg string) error {
	p.recordFailure(msg)
	p.logger.Warn("posting processing failed",
		"posting_id", j.ID,
		"stage", stage,
		"attempt", j.ExtractionAttempts+1,
		"error", sanitizeError(msg, 300),
	)
	if err := p.ops.markExtractFailed(ctx, j.ID, msg, maxAttempts); err != nil {
		return fmt.Errorf("mark extract failed: %w", err)
	}
	return nil
}

func sanitizeTitle(s string) string {
	return truncateRunes(sanitizeSingleLine(s), 80)
}

func sanitizeError(s string, maxChars int) string {
	return truncateRunes(sanitizeSingleLine(s), maxChars)
}

func sanitizeSingleLine(s string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(clean)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func copyStrPtr(s *string) *string {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// postingBody extracts human-readable JD text (title, company, city, body) from
// RawPayload JSON so the LLM receives structured description text instead of raw JSON noise.
func postingBody(j store.JobPosting) string {
	var payload struct {
		Title          string `json:"title"`
		Company        string `json:"company"`
		City           string `json:"city"`
		Body           string `json:"body"`
		Description    string `json:"description"`
		JobDescription string `json:"jobDescription"`
	}
	if len(j.RawPayload) > 0 && json.Unmarshal(j.RawPayload, &payload) == nil {
		title := strings.TrimSpace(payload.Title)
		if title == "" {
			title = strings.TrimSpace(j.RawTitle)
		}
		company := strings.TrimSpace(payload.Company)
		if company == "" {
			company = strings.TrimSpace(orEmpty(j.CompanyRaw))
		}
		city := strings.TrimSpace(payload.City)
		if city == "" {
			city = strings.TrimSpace(orEmpty(j.City))
		}
		body := strings.TrimSpace(payload.Body)
		if body == "" {
			body = strings.TrimSpace(payload.Description)
		}
		if body == "" {
			body = strings.TrimSpace(payload.JobDescription)
		}
		if title != "" || company != "" || city != "" || body != "" {
			var parts []string
			if title != "" {
				parts = append(parts, "Title: "+title)
			}
			if company != "" {
				parts = append(parts, "Company: "+company)
			}
			if city != "" {
				parts = append(parts, "City: "+city)
			}
			if body != "" {
				parts = append(parts, "\n"+body)
			}
			return strings.Join(parts, "\n")
		}
	}
	if trimmed := strings.TrimSpace(string(j.RawPayload)); trimmed != "" && trimmed != "{}" {
		return j.RawTitle + "\n\n" + trimmed
	}
	return j.RawTitle
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func strPtrDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func float64Ptr(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

func readPrompt(name string) (string, error) {
	b, err := prompts.FS.ReadFile(name)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// extractedMetricsWire accepts float64 exp_years from LLMs (e.g. 0.5 or 1.5)
// and rounds them into int16 for store.ExtractedMetrics without failing JSON unmarshal.
type extractedMetricsWire struct {
	store.ExtractedMetrics
	ExpYearsMin *float64 `json:"exp_years_min,omitempty"`
	ExpYearsMax *float64 `json:"exp_years_max,omitempty"`
}

func roundExpYears(v *float64) *int16 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 || *v > 50 {
		return nil
	}
	r := int16(math.Round(*v))
	return &r
}

func (w extractedMetricsWire) toStoreMetrics() store.ExtractedMetrics {
	m := w.ExtractedMetrics
	m.ExpYearsMin = roundExpYears(w.ExpYearsMin)
	m.ExpYearsMax = roundExpYears(w.ExpYearsMax)
	return m
}

func validateAndSanitizeMetrics(m *store.ExtractedMetrics) error {
	if m.City != nil {
		c := NormalizeCity(*m.City)
		if c == "" {
			m.City = nil
		} else {
			m.City = &c
		}
	}
	if m.Level != nil {
		lvl := NormalizeLevel(*m.Level)
		if lvl == "" {
			m.Level = nil
		} else {
			m.Level = &lvl
		}
	}

	sanitizeSalaryBound := func(p *float64) *float64 {
		if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || *p <= 0 {
			return nil
		}
		return p
	}
	m.SalaryMin = sanitizeSalaryBound(m.SalaryMin)
	m.SalaryMax = sanitizeSalaryBound(m.SalaryMax)
	if m.SalaryMin != nil && m.SalaryMax != nil && *m.SalaryMin > *m.SalaryMax {
		mn, mx := *m.SalaryMax, *m.SalaryMin
		m.SalaryMin, m.SalaryMax = &mn, &mx
	}

	clearSalary := func() {
		m.SalaryMin = nil
		m.SalaryMax = nil
		m.SalaryCurrency = nil
		m.SalaryMinVND = nil
		m.SalaryMaxVND = nil
	}
	if m.SalaryCurrency != nil && strings.TrimSpace(*m.SalaryCurrency) != "" {
		norm := NormalizeSalaryCurrency(*m.SalaryCurrency)
		if norm != "" {
			m.SalaryCurrency = &norm
		} else {
			clearSalary()
		}
	} else {
		m.SalaryCurrency = nil
		if m.SalaryMin != nil || m.SalaryMax != nil {
			hi := math.Max(float64Ptr(m.SalaryMin), float64Ptr(m.SalaryMax))
			if hi >= 1_000_000 {
				vnd := "VND"
				m.SalaryCurrency = &vnd
			} else {
				clearSalary()
			}
		}
	}
	if m.SalaryMin == nil && m.SalaryMax == nil {
		m.SalaryCurrency = nil
	}
	if m.SalaryPeriod != nil {
		p := strings.ToLower(strings.TrimSpace(*m.SalaryPeriod))
		if p == "" {
			m.SalaryPeriod = nil
		} else {
			m.SalaryPeriod = &p
		}
	}

	mm := map[string]any{}
	if m.WorkMode != nil {
		mm["work_mode"] = *m.WorkMode
	}
	if m.SalaryCurrency != nil {
		mm["salary_currency"] = *m.SalaryCurrency
	}
	if m.SalaryMin != nil {
		mm["salary_min"] = *m.SalaryMin
	}
	if m.SalaryMax != nil {
		mm["salary_max"] = *m.SalaryMax
	}
	if m.ExpYearsMin != nil {
		mm["exp_years_min"] = *m.ExpYearsMin
	}
	if m.ExpYearsMax != nil {
		mm["exp_years_max"] = *m.ExpYearsMax
	}
	if err := ValidateMetrics(mm); err != nil {
		return err
	}
	// Apply normalized exp_years back onto metrics struct.
	if v, ok := mm["exp_years_min"].(int); ok {
		iv := int16(v)
		m.ExpYearsMin = &iv
	} else if _, exists := mm["exp_years_min"]; !exists {
		m.ExpYearsMin = nil
	}
	if v, ok := mm["exp_years_max"].(int); ok {
		iv := int16(v)
		m.ExpYearsMax = &iv
	} else if _, exists := mm["exp_years_max"]; !exists {
		m.ExpYearsMax = nil
	}
	return nil
}
