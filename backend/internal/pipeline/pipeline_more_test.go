package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
)

const extractOK = `{"role":"dev","level":"Mid-level","skills":["Go"],"salary_min":15000000,"salary_max":25000000,"salary_currency":"VND","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":2,"exp_years_max":5,"language_req":["English"],"domain":"SaaS","summary":"Go backend role"}`

func seedPending(ms *memStore, id int64) {
	ms.AddPosting(store.JobPosting{
		ID: id, Source: "x", SourceJobID: fmt.Sprintf("s-%d", id), RawTitle: "Go Dev",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
	})
}

func TestPipelineAutoMerge(t *testing.T) {
	ms := newMemStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 5, TitleSim: 0.9, VecSim: 0.96, Title: "T", CompanyRaw: "C"}}
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.mergeCalls != 1 {
		t.Fatalf("mergeCalls = %d, want 1", ms.mergeCalls)
	}
	if ms.statusOf(1) != "done" || ms.dedupStatusOf(1) != "linked" {
		t.Fatalf("status=%q dedup=%q", ms.statusOf(1), ms.dedupStatusOf(1))
	}
}

func TestPipelineTier3MergeRecordsDedupUsage(t *testing.T) {
	ms := newMemStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 7, TitleSim: 0.5, VecSim: 0.8, Title: "T", CompanyRaw: "C"}}
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{extractOK, `{"verdict":"duplicate","confidence":0.9,"reason":"same"}`}
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.mergeCalls != 1 {
		t.Fatalf("mergeCalls = %d, want 1", ms.mergeCalls)
	}
	if len(ms.decisions) != 1 {
		t.Fatalf("decisions saved = %d, want 1", len(ms.decisions))
	}
	if !slices.Contains(ms.usagePurposes, "dedup") {
		t.Fatalf("expected 'dedup' usage recorded, got purposes=%v", ms.usagePurposes)
	}
}

func TestPipelineTier3Distinct(t *testing.T) {
	ms := newMemStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 8, TitleSim: 0.4, VecSim: 0.7, Title: "T", CompanyRaw: "C"}}
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{extractOK, `{"verdict":"distinct","confidence":0.9}`}
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ms.canonicals) != 1 {
		t.Fatalf("canonicals = %d, want 1", len(ms.canonicals))
	}
	if ms.dedupStatusOf(1) != "canonical_created" {
		t.Fatalf("dedup status = %q, want canonical_created", ms.dedupStatusOf(1))
	}
}

func TestPipelineTier3CacheHit(t *testing.T) {
	ms := newMemStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 9, TitleSim: 0.4, VecSim: 0.7, Title: "T", CompanyRaw: "C"}}
	ms.decisions[[2]int64{1, 9}] = store.DedupDecision{Verdict: "duplicate", Confidence: 0.9}
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{extractOK}
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.mergeCalls != 1 {
		t.Fatalf("mergeCalls = %d, want 1 (cache hit)", ms.mergeCalls)
	}
	if fl.chatCalls != 1 {
		t.Fatalf("chatCalls = %d, want 1 (extract only, no tier3 LLM)", fl.chatCalls)
	}
}

func TestPipelineEmbedBudgetPreservesExtracted(t *testing.T) {
	ms := newMemStore()
	ms.tokensUsed = 995 // budget - 5
	fl, client := newFakeLLMServer(t)
	fl.promptTok = 10
	fl.compTok = 0
	p := newTestPipeline(ms, client, 1000)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fl.embedCalls != 0 {
		t.Fatalf("embedCalls = %d, want 0 (budget exhausted after extract)", fl.embedCalls)
	}
	// Extracted metrics are preserved so the next run resumes at dedup without re-extracting.
	if ms.statusOf(1) != "done" || ms.dedupStatusOf(1) != "pending" {
		t.Fatalf("status=%q dedup=%q, want done/pending", ms.statusOf(1), ms.dedupStatusOf(1))
	}
	if _, ok := ms.extracted[1]; !ok {
		t.Fatalf("expected extracted metrics preserved when budget stops before embed")
	}
}

func TestPipelineCancelReleasesProcessingItems(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.chatDelay = 200 * time.Millisecond
	p := newTestPipeline(ms, client, 1_000_000)
	for i := int64(1); i <= 6; i++ {
		seedPending(ms, i)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_ = p.Run(ctx)

	// No item may remain stuck in 'processing' after cancellation.
	for i := int64(1); i <= 6; i++ {
		if st := ms.statusOf(i); st == "processing" {
			t.Errorf("posting %d stuck in processing after cancel", i)
		}
	}
}

func TestPipelineDrainPendingDedup(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)

	role := "Backend"
	ms.AddPosting(store.JobPosting{
		ID: 42, Source: "itviec", SourceJobID: "42", RawTitle: "Go Dev",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "done", DedupStatus: "pending",
		ExtractedMetrics: &store.ExtractedMetrics{Role: &role, Skills: []string{"Go"}},
	})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.dedupStatusOf(42) != "canonical_created" {
		t.Fatalf("dedup status = %q, want canonical_created", ms.dedupStatusOf(42))
	}
}

func TestPipelineRunLoopWakeAndRecover(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	p.loopInterval = 1 * time.Hour

	// Seed a stale processing item to verify recovery on RunLoop start.
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "x", SourceJobID: "1", RawTitle: "Stale Job",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "processing", DedupStatus: "pending",
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- p.RunLoop(ctx)
	}()

	// Wait for initial recovery + drain.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && ms.statusOf(1) != "done" {
		time.Sleep(10 * time.Millisecond)
	}
	if ms.statusOf(1) != "done" {
		t.Fatalf("stale item not recovered and processed: status=%q", ms.statusOf(1))
	}

	// Add a new item and Wake().
	seedPending(ms, 2)
	p.Wake()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && ms.statusOf(2) != "done" {
		time.Sleep(10 * time.Millisecond)
	}
	if ms.statusOf(2) != "done" {
		t.Fatalf("woken item not processed: status=%q", ms.statusOf(2))
	}

	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("RunLoop err = %v, want context.Canceled", err)
	}
}

func TestPipelineConcurrencyRace(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	for i := int64(1); i <= 25; i++ {
		seedPending(ms, i)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for i := int64(1); i <= 25; i++ {
		if ms.statusOf(i) != "done" {
			t.Fatalf("posting %d status = %q, want done", i, ms.statusOf(i))
		}
	}
}

func TestPipelineNewPanicsOnNil(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil store")
		}
	}()
	New(nil, llm.New("http://localhost", "k", time.Second), "m", "e", 1, 1)
}

func TestPipelineWithLoggerAndCancel(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000).
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx); err != context.Canceled {
		t.Fatalf("Run cancelled = %v, want context.Canceled", err)
	}
}

func TestPostingBodyAndHelpers(t *testing.T) {
	if got := postingBody(store.JobPosting{
		RawTitle:   "Go Dev",
		RawPayload: json.RawMessage(`{"title":"Go Dev","company":"Acme","city":"HCM","body":"Write Go"}`),
	}); got == "" || got == "Go Dev" {
		t.Fatalf("postingBody JSON = %q", got)
	}
	if got := postingBody(store.JobPosting{RawTitle: "Go Dev"}); got != "Go Dev" {
		t.Fatalf("postingBody fallback = %q", got)
	}
	if float64Ptr(nil) != 0 || float64Ptr(f64(5)) != 5 {
		t.Fatal("float64Ptr wrong")
	}
	if strPtrDeref(nil) != "" || strPtrDeref(strp("x")) != "x" {
		t.Fatal("strPtrDeref wrong")
	}
	if orEmpty(nil) != "" || orEmpty(strp("y")) != "y" {
		t.Fatal("orEmpty wrong")
	}
}

func TestPipelineDrainPendingDedupConcurrentSerialized(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)

	ms.AddPosting(store.JobPosting{
		ID: 101, Source: "x", SourceJobID: "s-101", RawTitle: "Go Dev",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "done", DedupStatus: "pending",
		ExtractedMetrics: &store.ExtractedMetrics{Skills: []string{"go"}},
	})

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- p.drainPendingDedup(context.Background())
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("drainPendingDedup: %v", err)
		}
	}
	if fl.embedCalls != 1 {
		t.Fatalf("embedCalls = %d, want 1 (concurrent drainPendingDedup must serialize)", fl.embedCalls)
	}
	if len(ms.canonicals) != 1 {
		t.Fatalf("canonicals = %d, want 1", len(ms.canonicals))
	}
}

func TestPipelineEmbedFailurePreservesExtractedAndTripsCircuit(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.failEmbed = true
	fl.failEmbedStatus = http.StatusUnauthorized
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	err := p.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), ErrCircuitOpen.Error()) {
		t.Fatalf("Run err = %v, want ErrCircuitOpen", err)
	}
	if ms.statusOf(1) != "done" || ms.dedupStatusOf(1) != "pending" {
		t.Fatalf("status=%q dedup=%q, want done/pending when embed fails", ms.statusOf(1), ms.dedupStatusOf(1))
	}
	if len(ms.extracted) != 1 {
		t.Fatalf("extracted map has %d entries, want 1 (metrics saved before embed)", len(ms.extracted))
	}
}

func TestPipelineRunLoopRecoverStartup5mAndPeriodic15m(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	p.loopInterval = 15 * time.Millisecond

	var mu sync.Mutex
	var staleArgs []time.Duration
	origRecover := p.ops.recoverStaleProcessing
	p.ops.recoverStaleProcessing = func(ctx context.Context, olderThan time.Duration) (int64, error) {
		mu.Lock()
		staleArgs = append(staleArgs, olderThan)
		mu.Unlock()
		return origRecover(ctx, olderThan)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- p.RunLoop(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(staleArgs)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(staleArgs) < 2 {
		t.Fatalf("expected at least 2 recover calls, got %d", len(staleArgs))
	}
	if staleArgs[0] != 5*time.Minute {
		t.Errorf("startup recover threshold = %v, want 5m", staleArgs[0])
	}
	if staleArgs[1] != 15*time.Minute {
		t.Errorf("periodic recover threshold = %v, want 15m", staleArgs[1])
	}
}

func TestPipelineSnapshotTelemetryLifecycle(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)

	initSnap := p.Snapshot()
	if initSnap.Active || initSnap.Stage != "idle" || initSnap.WorkerCapacity != p.workerN || initSnap.CurrentItems == nil {
		t.Fatalf("unexpected initial snapshot: %+v", initSnap)
	}

	// 1. Active extraction snapshot + concurrent Snapshot() calls under -race.
	longTitle := "Senior Go Backend Engineer " + strings.Repeat("A", 100)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "vietnamworks", SourceJobID: "s-1", RawTitle: longTitle,
		URL: "u1", URLNorm: "u1", ContentHash: "h1", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
		RawPayload: json.RawMessage(`{"body":"Go engineer"}`),
	})
	fl.chatDelay = 60 * time.Millisecond

	done := make(chan error, 1)
	go func() {
		done <- p.Run(context.Background())
	}()

	var sawActive RuntimeSnapshot
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := p.Snapshot()
		if snap.Active && len(snap.CurrentItems) > 0 {
			sawActive = snap
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sawActive.Active || sawActive.Stage != "extracting" || len(sawActive.CurrentItems) != 1 {
		t.Fatalf("did not observe active worker snapshot: %+v", sawActive)
	}
	if len([]rune(sawActive.CurrentItems[0].Title)) > 80 {
		t.Fatalf("worker title not truncated to 80 runes: len=%d", len([]rune(sawActive.CurrentItems[0].Title)))
	}
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}

	afterSnap := p.Snapshot()
	if afterSnap.Active || afterSnap.Stage != "idle" || afterSnap.LastFinishedAt == nil || afterSnap.SessionProcessed != 1 || afterSnap.SessionFailed != 0 || len(afterSnap.CurrentItems) != 0 {
		t.Fatalf("unexpected post-run snapshot: %+v", afterSnap)
	}

	// 2. Failure path updates SessionFailed and sanitizes LastError.
	fl.chatDelay = 0
	fl.responses = []string{"bad\njson", "bad\njson", "bad\njson"}
	ms.AddPosting(store.JobPosting{
		ID: 2, Source: "itviec", SourceJobID: "s-2", RawTitle: "Broken Job",
		URL: "u2", URLNorm: "u2", ContentHash: "h2", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
		RawPayload: json.RawMessage(`{"body":"test"}`),
	})
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run fail path: %v", err)
	}
	failSnap := p.Snapshot()
	if failSnap.SessionFailed == 0 || failSnap.LastError == nil || failSnap.LastErrorAt == nil {
		t.Fatalf("expected failure telemetry, got %+v", failSnap)
	}
	if strings.ContainsAny(*failSnap.LastError, "\r\n") || len([]rune(*failSnap.LastError)) > 160 {
		t.Fatalf("LastError not sanitized/truncated: %q", *failSnap.LastError)
	}

	// 3. Budget paused path sets stage="budget_paused".
	pBudget := newTestPipeline(ms, client, 10)
	ms.mu.Lock()
	ms.tokensUsed = 100
	ms.mu.Unlock()
	if err := pBudget.Run(context.Background()); err != nil {
		t.Fatalf("Run budget path: %v", err)
	}
	budgetSnap := pBudget.Snapshot()
	if budgetSnap.Active || budgetSnap.Stage != "budget_paused" {
		t.Fatalf("expected budget_paused snapshot, got %+v", budgetSnap)
	}
}

func TestPipelineConcurrentRunDoesNotOverwriteTelemetry(t *testing.T) {
	ms := newMemStore()
	_, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	seedPending(ms, 1)

	origMark := p.ops.markExtracted
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	p.ops.markExtracted = func(ctx context.Context, id int64, metrics store.ExtractedMetrics, version int) error {
		if id == 1 {
			once.Do(func() { close(entered) })
			<-release
		}
		return origMark(ctx, id, metrics, version)
	}

	err1 := make(chan error, 1)
	go func() {
		err1 <- p.Run(context.Background())
	}()

	<-entered

	snap1 := p.Snapshot()
	if !snap1.Active || snap1.Stage != "extracting" || len(snap1.CurrentItems) != 1 || snap1.CurrentItems[0].PostingID != 1 {
		close(release)
		t.Fatalf("unexpected active snapshot before 2nd Run: %+v", snap1)
	}

	err2 := make(chan error, 1)
	go func() {
		err2 <- p.Run(context.Background())
	}()

	// Poll Snapshot concurrently while 2nd Run is blocked on runMu.
	for i := 0; i < 10; i++ {
		snap := p.Snapshot()
		if !snap.Active || snap.Stage != "extracting" || len(snap.CurrentItems) != 1 || snap.CurrentItems[0].PostingID != 1 {
			close(release)
			t.Fatalf("2nd Run overwrote active/workers telemetry: %+v", snap)
		}
		time.Sleep(3 * time.Millisecond)
	}

	select {
	case e := <-err2:
		close(release)
		t.Fatalf("2nd Run returned before 1st Run released: %v", e)
	default:
	}

	close(release)
	if e := <-err1; e != nil {
		t.Fatalf("1st Run: %v", e)
	}
	if e := <-err2; e != nil {
		t.Fatalf("2nd Run: %v", e)
	}
	if ms.statusOf(1) != "done" {
		t.Fatalf("status = %q, want done", ms.statusOf(1))
	}
	finalSnap := p.Snapshot()
	if finalSnap.Active || finalSnap.Stage != "idle" || len(finalSnap.CurrentItems) != 0 {
		t.Fatalf("unexpected final snapshot: %+v", finalSnap)
	}
}

func f64(v float64) *float64 { return &v }
func strp(s string) *string  { return &s }
