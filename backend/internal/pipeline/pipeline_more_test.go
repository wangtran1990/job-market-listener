package pipeline

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"job-market-listener/backend/internal/store"
)

const extractOK = `{"role":"dev","level":"Mid-level","skills":["Go"],"salary_min":15,"salary_max":25,"salary_currency":"VND","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":2,"exp_years_max":5,"language_req":["English"],"domain":"SaaS","summary":"Go backend role"}`

func seedPending(ms *mockStore, id int64) {
	ms.AddPosting(store.JobPosting{
		ID: id, Source: "x", SourceJobID: "s", RawTitle: "Go Dev", URL: "u", URLNorm: "u",
		ContentHash: "h", LastSeenAt: time.Now(), ExtractionStatus: "pending",
	})
}

func TestPipelineAutoMerge(t *testing.T) {
	ms := newMockStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 5, TitleSim: 0.9, VecSim: 0.96, Title: "T", CompanyRaw: "C"}}
	ll := &mockLLM{}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.mergeCalls != 1 {
		t.Fatalf("mergeCalls = %d, want 1", ms.mergeCalls)
	}
	if ms.statusOf(1) != "done" {
		t.Fatalf("status = %q, want done", ms.statusOf(1))
	}
	if ms.postings[1].DedupStatus != "linked" {
		t.Fatalf("dedup status = %q, want linked", ms.postings[1].DedupStatus)
	}
}

func TestPipelineTier3MergeCacheMiss(t *testing.T) {
	ms := newMockStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 7, TitleSim: 0.5, VecSim: 0.8, Title: "T", CompanyRaw: "C"}}
	ll := &mockLLM{responses: []string{extractOK, `{"verdict":"duplicate","confidence":0.9,"reason":"same"}`}}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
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
}

func TestPipelineTier3Distinct(t *testing.T) {
	ms := newMockStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 8, TitleSim: 0.4, VecSim: 0.7, Title: "T", CompanyRaw: "C"}}
	ll := &mockLLM{responses: []string{extractOK, `{"verdict":"distinct","confidence":0.9}`}}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ms.canonicals) != 1 {
		t.Fatalf("canonicals = %d, want 1 (distinct -> new)", len(ms.canonicals))
	}
	if ms.postings[1].DedupStatus != "canonical_created" {
		t.Fatalf("dedup status = %q, want canonical_created", ms.postings[1].DedupStatus)
	}
}

func TestPipelineTier3CacheHit(t *testing.T) {
	ms := newMockStore()
	ms.candidates = []store.DedupCandidate{{CanonicalJobID: 9, TitleSim: 0.4, VecSim: 0.7, Title: "T", CompanyRaw: "C"}}
	ms.decisions[[2]int64{1, 9}] = store.DedupDecision{Verdict: "duplicate", Confidence: 0.9}
	ll := &mockLLM{responses: []string{extractOK}} // no adjudication call expected
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.mergeCalls != 1 {
		t.Fatalf("mergeCalls = %d, want 1 (cache hit)", ms.mergeCalls)
	}
	if len(ms.decisions) != 1 {
		t.Fatalf("decisions = %d, want 1 (no new save on cache hit)", len(ms.decisions))
	}
	if ll.chatCalls != 1 {
		t.Fatalf("chatCalls = %d, want 1 (extract only, no tier3 LLM)", ll.chatCalls)
	}
}

func TestPipelineEmbedFail(t *testing.T) {
	ms := newMockStore()
	ll := &mockLLM{failEmbed: true}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ll.embedCalls != 1 {
		t.Fatalf("embedCalls = %d, want 1", ll.embedCalls)
	}
	if ms.statusOf(1) != "pending" {
		t.Fatalf("status = %q, want pending after 1 embed failure", ms.statusOf(1))
	}
}

func TestPipelineEmbedBudgetStop(t *testing.T) {
	ms := newMockStore()
	ms.tokensUsed = 995 // budget - 5
	ll := &mockLLM{promptTok: 10}
	p := New(ms, ll, "extract-m", "embed-m", 1000, 25500)
	seedPending(ms, 1)

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ll.embedCalls != 0 {
		t.Fatalf("embedCalls = %d, want 0 (budget exhausted after extract)", ll.embedCalls)
	}
	if ms.statusOf(1) != "processing" {
		t.Fatalf("status = %q, want processing (left pending embed)", ms.statusOf(1))
	}
}

func TestPipelineNewPanicsOnNil(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil store")
		}
	}()
	New(nil, &mockLLM{}, "m", "e", 1, 1)
}

func TestPipelineWithLoggerAndCancel(t *testing.T) {
	ms := newMockStore()
	ll := &mockLLM{}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500).
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx); err != context.Canceled {
		t.Fatalf("Run cancelled = %v, want context.Canceled", err)
	}
}

func TestTrimJSONFenceAndHelpers(t *testing.T) {
	if got := trimJSONFence("```json\n{}\n```"); got != "{}" {
		t.Fatalf("trimJSONFence = %q", got)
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
	if *ptrI64(3) != 3 {
		t.Fatal("ptrI64 wrong")
	}
	if postingBody(store.JobPosting{RawPayload: []byte("body"), RawTitle: "t"}) != "body" {
		t.Fatal("postingBody payload wrong")
	}
	if postingBody(store.JobPosting{RawTitle: "t"}) != "t" {
		t.Fatal("postingBody title fallback wrong")
	}
}

func f64(v float64) *float64 { return &v }
func strp(s string) *string  { return &s }
