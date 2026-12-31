package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
)

// fakeLLMServer serves OpenAI-compatible /chat/completions and /embeddings for tests.
type fakeLLMServer struct {
	mu              sync.Mutex
	srv             *httptest.Server
	chatCalls       int
	embedCalls      int
	responses       []string
	embedVecs       [][]float32
	failChat        bool
	failChatStatus  int
	failChatBody    string
	failEmbed       bool
	failEmbedStatus int
	failEmbedBody   string
	promptTok       int64
	compTok         int64
	chatDelay       time.Duration
	embedDelay      time.Duration
	lastUserBody    string
}

func newFakeLLMServer(t *testing.T) (*fakeLLMServer, *llm.Client) {
	t.Helper()
	f := &fakeLLMServer{promptTok: 5, compTok: 5}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.mu.Lock()
			f.chatCalls++
			if len(req.Messages) > 0 {
				f.lastUserBody = req.Messages[len(req.Messages)-1].Content
			}
			delay := f.chatDelay
			fail := f.failChat
			failStatus := f.failChatStatus
			failBody := f.failChatBody
			pt, ct := f.promptTok, f.compTok
			var resp string
			if len(f.responses) > 0 {
				resp = f.responses[0]
				f.responses = f.responses[1:]
			} else {
				resp = `{"role":"dev","level":"Mid-level","skills":["Go"],"salary_min":15000000,"salary_max":25000000,"salary_currency":"VND","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":2,"exp_years_max":5,"language_req":["English"],"domain":"SaaS","summary":"Go backend role"}`
			}
			f.mu.Unlock()

			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if fail {
				if failStatus == 0 {
					failStatus = http.StatusBadRequest
				}
				if failBody == "" {
					failBody = `{"error":{"message":"chat boom","type":"invalid_request_error"}}`
				}
				w.WriteHeader(failStatus)
				_, _ = io.WriteString(w, failBody)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]string{"role": "assistant", "content": resp}},
				},
				"usage": map[string]int64{
					"prompt_tokens":     pt,
					"completion_tokens": ct,
					"total_tokens":      pt + ct,
				},
			})
		case "/embeddings":
			f.mu.Lock()
			f.embedCalls++
			delay := f.embedDelay
			fail := f.failEmbed
			failStatus := f.failEmbedStatus
			failBody := f.failEmbedBody
			var vec []float32
			if len(f.embedVecs) > 0 {
				vec = f.embedVecs[0]
				f.embedVecs = f.embedVecs[1:]
			} else {
				vec = []float32{0.1, 0.2, 0.3}
			}
			f.mu.Unlock()

			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if fail {
				if failStatus == 0 {
					failStatus = http.StatusBadRequest
				}
				if failBody == "" {
					failBody = `{"error":{"message":"embed boom","type":"invalid_request_error"}}`
				}
				w.WriteHeader(failStatus)
				_, _ = io.WriteString(w, failBody)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"embedding": vec},
				},
				"usage": map[string]int64{
					"prompt_tokens": 5,
					"total_tokens":  5,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f, llm.New(f.srv.URL, "sk-test", 5*time.Second)
}

// memStore is a thread-safe in-memory backing used via storeOps seams for offline tests.
type memStore struct {
	mu            sync.Mutex
	postings      map[int64]store.JobPosting
	extracted     map[int64]store.ExtractedMetrics
	failed        map[int64]int
	dead          map[int64]bool
	released      map[int64]int
	releasedErrs  map[int64]string
	recovered     int
	canonicals    map[int64]store.CanonicalJob
	dedupResults  map[int64]*int64
	decisions     map[[2]int64]store.DedupDecision
	tokensUsed    int64
	usagePurposes []string
	mergeCalls    int
	createCalls   int
	updateCalls   int
	candidates    []store.DedupCandidate
	lastDedupCity *string
}

func newMemStore() *memStore {
	return &memStore{
		postings:     map[int64]store.JobPosting{},
		extracted:    map[int64]store.ExtractedMetrics{},
		failed:       map[int64]int{},
		dead:         map[int64]bool{},
		released:     map[int64]int{},
		releasedErrs: map[int64]string{},
		canonicals:   map[int64]store.CanonicalJob{},
		dedupResults: map[int64]*int64{},
		decisions:    map[[2]int64]store.DedupDecision{},
	}
}

func (m *memStore) AddPosting(j store.JobPosting) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.postings[j.ID] = j
}

func (m *memStore) statusOf(id int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.postings[id]; ok {
		return j.ExtractionStatus
	}
	return ""
}

func (m *memStore) dedupStatusOf(id int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.postings[id]; ok {
		return j.DedupStatus
	}
	return ""
}

func (m *memStore) ops() storeOps {
	return storeOps{
		claimPendingExtraction: func(ctx context.Context, limit int) ([]store.JobPosting, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			var out []store.JobPosting
			for _, j := range m.postings {
				if j.ExtractionStatus == "pending" {
					j.ExtractionStatus = "processing"
					m.postings[j.ID] = j
					out = append(out, j)
					if len(out) >= limit {
						break
					}
				}
			}
			return out, nil
		},
		releaseToPending: func(ctx context.Context, id int64) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.released[id]++
			if j, ok := m.postings[id]; ok && j.ExtractionStatus == "processing" {
				j.ExtractionStatus = "pending"
				m.postings[id] = j
			}
			return nil
		},
		releaseClaimedPosting: func(ctx context.Context, id int64, errMsg string) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.released[id]++
			m.releasedErrs[id] = errMsg
			if j, ok := m.postings[id]; ok && j.ExtractionStatus == "processing" {
				j.ExtractionStatus = "pending"
				msg := errMsg
				j.ExtractionError = &msg
				m.postings[id] = j
			}
			return nil
		},
		recoverStaleProcessing: func(ctx context.Context, olderThan time.Duration) (int64, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.recovered++
			var n int64
			for id, j := range m.postings {
				if j.ExtractionStatus == "processing" {
					j.ExtractionStatus = "pending"
					m.postings[id] = j
					n++
				}
			}
			return n, nil
		},
		listPendingDedup: func(ctx context.Context, limit int) ([]store.JobPosting, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			var out []store.JobPosting
			for _, j := range m.postings {
				if j.ExtractionStatus == "done" && j.DedupStatus == "pending" {
					out = append(out, j)
					if len(out) >= limit {
						break
					}
				}
			}
			return out, nil
		},
		markExtracted: func(ctx context.Context, id int64, metrics store.ExtractedMetrics, version int) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.extracted[id] = metrics
			if j, ok := m.postings[id]; ok {
				j.ExtractionStatus = "done"
				j.ExtractedMetrics = &metrics
				now := time.Now()
				j.ExtractedAt = &now
				m.postings[id] = j
			}
			return nil
		},
		markExtractFailed: func(ctx context.Context, id int64, errMsg string, maxAtt int) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.failed[id]++
			if j, ok := m.postings[id]; ok {
				j.ExtractionAttempts++
				j.ExtractionError = &errMsg
				if m.failed[id] >= maxAtt {
					j.ExtractionStatus = "dead"
					m.dead[id] = true
				} else {
					j.ExtractionStatus = "pending"
				}
				m.postings[id] = j
			}
			return nil
		},
		findDedupCandidates: func(ctx context.Context, title string, embedding []float32, companyNorm string, city *string, postedAt *time.Time, excludeSource string) ([]store.DedupCandidate, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.lastDedupCity = city
			return append([]store.DedupCandidate(nil), m.candidates...), nil
		},
		createCanonical: func(ctx context.Context, c store.CanonicalJob, embedding []float32) (int64, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.createCalls++
			id := int64(len(m.canonicals) + 1)
			c.ID = id
			m.canonicals[id] = c
			return id, nil
		},
		updateCanonical: func(ctx context.Context, id int64, c store.CanonicalJob, embedding []float32, lastSeen time.Time) (bool, int, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.updateCalls++
			existing, ok := m.canonicals[id]
			if !ok {
				return false, 0, nil
			}
			// Merge unique sources like the SQL query.
			srcSet := map[string]struct{}{}
			var mergedSources []string
			for _, s := range existing.Sources {
				if _, seen := srcSet[s]; !seen {
					srcSet[s] = struct{}{}
					mergedSources = append(mergedSources, s)
				}
			}
			for _, s := range c.Sources {
				if _, seen := srcSet[s]; !seen {
					srcSet[s] = struct{}{}
					mergedSources = append(mergedSources, s)
				}
			}
			c.ID = id
			c.Sources = mergedSources
			m.canonicals[id] = c
			return true, len(mergedSources), nil
		},
		mergeIntoCanonical: func(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.mergeCalls++
			return nil
		},
		markDedupResult: func(ctx context.Context, postingID int64, canonicalID *int64, status string) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.dedupResults[postingID] = canonicalID
			if j, ok := m.postings[postingID]; ok {
				j.DedupStatus = status
				j.CanonicalJobID = canonicalID
				m.postings[postingID] = j
			}
			return nil
		},
		getDedupDecision: func(ctx context.Context, postingID, canonicalID int64) (*store.DedupDecision, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			d, ok := m.decisions[[2]int64{postingID, canonicalID}]
			if !ok {
				return nil, nil
			}
			return &d, nil
		},
		saveDedupDecision: func(ctx context.Context, d store.DedupDecision) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.decisions[[2]int64{d.JobPostingID, d.CandidateCanonicalID}] = d
			return nil
		},
		tokensUsedToday: func(ctx context.Context) (int64, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.tokensUsed, nil
		},
		recordLLMUsage: func(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.tokensUsed += promptTokens + completionTokens
			m.usagePurposes = append(m.usagePurposes, purpose)
			return nil
		},
	}
}

func newTestPipeline(ms *memStore, client *llm.Client, budget int64) *Pipeline {
	p := &Pipeline{
		ops:                  ms.ops(),
		llm:                  client,
		extractModel:         "extract-m",
		embedModel:           "embed-m",
		dailyBudget:          budget,
		usdToVND:             25500,
		workerN:              defaultWorkerN,
		maxConsecutiveErrors: defaultMaxConsecutiveErrors,
		version:              1,
		loopInterval:         20 * time.Millisecond,
		staleAfter:           defaultStaleAfter,
		wakeCh:               make(chan struct{}, 1),
		logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return p
}

// ----- tests -----

func TestPipelineBudgetStopsLLM(t *testing.T) {
	ms := newMemStore()
	ms.tokensUsed = 1_000_000
	fl, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending", DedupStatus: "pending"})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fl.chatCalls != 0 {
		t.Errorf("chatCalls = %d, want 0 (budget exceeded)", fl.chatCalls)
	}
	if ms.statusOf(1) != "pending" {
		t.Errorf("status = %q, want pending", ms.statusOf(1))
	}
}

func TestPipelineThreeFailuresDead(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	// Per-posting malformed LLM responses (not provider errors) retry 3 times then go dead.
	fl.responses = []string{"not json 1", "not json 2", "not json 3"}
	p := newTestPipeline(ms, client, 1_000_000)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending", DedupStatus: "pending"})

	// A single Run retries pending across batches until dead after 3 failures.
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.statusOf(1) != "dead" {
		t.Errorf("status = %q, want dead after 3 failures", ms.statusOf(1))
	}
	if ms.failed[1] != 3 {
		t.Errorf("failed attempts = %d, want 3", ms.failed[1])
	}
}

func TestPipelineInvalidJSONFailedThenRecovers(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	// First call returns invalid JSON, second call returns valid JSON.
	fl.responses = []string{"not json"}
	p := newTestPipeline(ms, client, 1_000_000)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending", DedupStatus: "pending"})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.failed[1] != 1 {
		t.Errorf("failed attempts = %d, want 1", ms.failed[1])
	}
	if ms.statusOf(1) != "done" {
		t.Errorf("status = %q, want done on retry", ms.statusOf(1))
	}
}

func TestPipelineSuccessPathSalaryAndBody(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{
		`{"role":"Backend Engineer","level":"Senior","skills":["Go","Postgres"],"salary_min":24000,"salary_max":36000,"salary_currency":"USD","salary_period":"year","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":5,"exp_years_max":3,"language_req":["English"],"domain":"SaaS","summary":"Go backend"}`,
	}
	fl.embedVecs = [][]float32{{0.1, 0.2, 0.3}}
	p := newTestPipeline(ms, client, 1_000_000)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "vietnamworks", SourceJobID: "1", RawTitle: "Senior Go Dev",
		RawPayload: json.RawMessage(`{"title":"Senior Go Dev","company":"VNG","city":"Ho Chi Minh","body":"Build distributed Go services"}`),
		URL:        "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
	})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.statusOf(1) != "done" {
		t.Fatalf("status = %q, want done", ms.statusOf(1))
	}
	m, ok := ms.extracted[1]
	if !ok {
		t.Fatal("expected extracted metrics stored")
	}
	// 24000 USD/year * 25500 / 12 = 51_000_000 VND/month
	if m.SalaryMinVND == nil || *m.SalaryMinVND != 51_000_000 {
		t.Errorf("SalaryMinVND = %v, want 51000000", m.SalaryMinVND)
	}
	// exp_years 5..3 swapped to 3..5
	if m.ExpYearsMin == nil || m.ExpYearsMax == nil || *m.ExpYearsMin != 3 || *m.ExpYearsMax != 5 {
		t.Errorf("exp years = %v..%v, want 3..5", m.ExpYearsMin, m.ExpYearsMax)
	}
	// LLM received parsed body text
	if !strings.Contains(fl.lastUserBody, "Build distributed Go services") {
		t.Errorf("LLM did not receive JD body: %q", fl.lastUserBody)
	}
	// FindDedupCandidates received extracted city
	if ms.lastDedupCity == nil || *ms.lastDedupCity != "Ho Chi Minh" {
		t.Errorf("dedup city = %v, want Ho Chi Minh", ms.lastDedupCity)
	}
}

func TestPipelineMarkExtractedPreservedWhenEmbedFails(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.failEmbed = true
	fl.failEmbedStatus = http.StatusBadRequest
	fl.failEmbedBody = `{"detail":"DEGRADED function cannot be invoked"}`
	p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "itviec", SourceJobID: "1", RawTitle: "Go Dev",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
	})

	err := p.Run(context.Background())
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Run err = %v, want ErrCircuitOpen", err)
	}
	// Extracted metrics MUST be preserved even though Embed() failed.
	if ms.statusOf(1) != "done" {
		t.Fatalf("extraction_status = %q, want done", ms.statusOf(1))
	}
	if ms.dedupStatusOf(1) != "pending" {
		t.Fatalf("dedup_status = %q, want pending", ms.dedupStatusOf(1))
	}
	if _, ok := ms.extracted[1]; !ok {
		t.Fatal("expected extracted metrics to be saved before Embed()")
	}
	if ms.dead[1] {
		t.Fatal("posting must not be marked dead on embed failure")
	}

	// Once embed recovers, a second Run finishes dedup via Phase 2 WITHOUT re-running Chat().
	fl.mu.Lock()
	fl.failEmbed = false
	chatBefore := fl.chatCalls
	fl.mu.Unlock()

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	fl.mu.Lock()
	chatAfter := fl.chatCalls
	fl.mu.Unlock()
	if chatAfter != chatBefore {
		t.Errorf("Chat was called again on recovery run: before=%d after=%d", chatBefore, chatAfter)
	}
	if ms.dedupStatusOf(1) != "canonical_created" {
		t.Errorf("dedup_status = %q, want canonical_created", ms.dedupStatusOf(1))
	}
}

func TestPipelineCircuitBreakerDEGRADEDReleasesWithoutDead(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.failChat = true
	fl.failChatStatus = http.StatusBadRequest
	fl.failChatBody = `{"detail":"DEGRADED function cannot be invoked"}`

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	p := newTestPipeline(ms, client, 1_000_000).WithWorkers(2).WithLogger(logger)
	for i := int64(1); i <= 6; i++ {
		ms.AddPosting(store.JobPosting{
			ID: i, Source: "x", SourceJobID: "s", RawTitle: "Go Dev",
			URL: "u", URLNorm: "u", ContentHash: "h",
			ExtractionStatus: "pending", DedupStatus: "pending",
		})
	}

	err := p.Run(context.Background())
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Run err = %v, want ErrCircuitOpen", err)
	}
	for i := int64(1); i <= 6; i++ {
		if st := ms.statusOf(i); st != "pending" {
			t.Errorf("posting %d status = %q, want pending (not dead or stuck processing)", i, st)
		}
		if ms.dead[i] {
			t.Errorf("posting %d must not be dead", i)
		}
		if ms.failed[i] != 0 {
			t.Errorf("posting %d extraction_attempts incremented (%d), want 0", i, ms.failed[i])
		}
	}
	if !strings.Contains(logBuf.String(), "pipeline circuit breaker opened") {
		t.Errorf("expected circuit breaker ERROR log, got: %s", logBuf.String())
	}
}

func TestPipelineCircuitBreakerConsecutiveTimeouts(t *testing.T) {
	ms := newMemStore()
	// Slow server that triggers client timeout on every chat request.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	client := llm.New(srv.URL, "sk-test", 25*time.Millisecond)
	p := newTestPipeline(ms, client, 1_000_000).
		WithWorkers(1).
		WithMaxConsecutiveErrors(2)

	for i := int64(1); i <= 4; i++ {
		ms.AddPosting(store.JobPosting{
			ID: i, Source: "x", SourceJobID: "s", RawTitle: "Go Dev",
			URL: "u", URLNorm: "u", ContentHash: "h",
			ExtractionStatus: "pending", DedupStatus: "pending",
		})
	}

	err := p.Run(context.Background())
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Run err = %v, want ErrCircuitOpen after consecutive timeouts", err)
	}
	for i := int64(1); i <= 4; i++ {
		if ms.dead[i] {
			t.Errorf("posting %d should not be dead", i)
		}
		if st := ms.statusOf(i); st != "pending" {
			t.Errorf("posting %d status = %q, want pending", i, st)
		}
	}
}

func TestPipelineFailLogsWarnWithFields(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{"not valid json"}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1).WithLogger(logger)
	ms.AddPosting(store.JobPosting{
		ID: 77, Source: "x", SourceJobID: "77", RawTitle: "t",
		URL: "u", URLNorm: "u", ContentHash: "h",
		ExtractionStatus: "pending", DedupStatus: "pending",
	})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	out := logBuf.String()
	for _, want := range []string{"level=WARN", "posting_id=77", "stage=parse", "attempt=1", "error="} {
		if !strings.Contains(out, want) {
			t.Errorf("fail WARN log missing %q; got:\n%s", want, out)
		}
	}
}

func TestPipelineRunRecoversStaleAndRespectsOptions(t *testing.T) {
	ms := newMemStore()
	chatSrv, chatClient := newFakeLLMServer(t)
	embedSrv, embedClient := newFakeLLMServer(t)

	p := newTestPipeline(ms, chatClient, 1_000_000).
		WithWorkers(6).
		WithEmbedClient(embedClient)

	if snap := p.Snapshot(); snap.WorkerCapacity != 6 {
		t.Fatalf("WorkerCapacity = %d, want 6", snap.WorkerCapacity)
	}

	// Seed a stale 'processing' row; Pipeline.Run must call recoverStale and process it.
	ms.AddPosting(store.JobPosting{
		ID: 10, Source: "x", SourceJobID: "10", RawTitle: "Stale CLI Job",
		URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
		ExtractionStatus: "processing", DedupStatus: "pending",
	})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.recovered == 0 {
		t.Fatalf("expected recoverStale to be called in Pipeline.Run")
	}
	if ms.statusOf(10) != "done" || ms.dedupStatusOf(10) != "canonical_created" {
		t.Fatalf("stale posting not processed: extraction=%q dedup=%q", ms.statusOf(10), ms.dedupStatusOf(10))
	}
	if chatSrv.chatCalls != 1 || chatSrv.embedCalls != 0 {
		t.Errorf("chatSrv calls: chat=%d embed=%d, want 1/0", chatSrv.chatCalls, chatSrv.embedCalls)
	}
	if embedSrv.embedCalls != 1 || embedSrv.chatCalls != 0 {
		t.Errorf("embedSrv calls: chat=%d embed=%d, want 0/1", embedSrv.chatCalls, embedSrv.embedCalls)
	}
}

func TestPipelineTimeBudgetStopsClaimingCleanly(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	p := newTestPipeline(ms, client, 1_000_000)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t",
		URL: "u", URLNorm: "u", ContentHash: "h",
		ExtractionStatus: "pending", DedupStatus: "pending",
	})

	// Deadline within the 30s reserve must stop claiming before calling LLM.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := p.Run(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run err = %v, want context.DeadlineExceeded", err)
	}
	if fl.chatCalls != 0 {
		t.Errorf("chatCalls = %d, want 0 when within deadline reserve", fl.chatCalls)
	}
	if ms.statusOf(1) != "pending" {
		t.Errorf("status = %q, want pending", ms.statusOf(1))
	}
}

func TestPipelineGenericHTTP400IncrementsAttemptsWithoutFastTrip(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.failChat = true
	fl.failChatStatus = http.StatusBadRequest
	fl.failChatBody = `{"error":{"message":"context length exceeded","type":"invalid_request_error"}}`

	// Threshold 5 > maxAttempts (3), so a single oversized/bad posting fails 3 times and goes dead
	// without fast-tripping the circuit breaker on the first generic 400.
	p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1).WithMaxConsecutiveErrors(5)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "x", SourceJobID: "1", RawTitle: "Oversized JD",
		URL: "u", URLNorm: "u", ContentHash: "h",
		ExtractionStatus: "pending", DedupStatus: "pending",
	})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run err = %v, want nil (generic 400 should not fast-trip circuit)", err)
	}
	if ms.failed[1] != 3 {
		t.Errorf("failed attempts = %d, want 3", ms.failed[1])
	}
	if ms.statusOf(1) != "dead" {
		t.Errorf("status = %q, want dead after 3 attempts", ms.statusOf(1))
	}
}

func TestPipelineFloatExpYearsAndCityLevelNormalization(t *testing.T) {
	ms := newMemStore()
	fl, client := newFakeLLMServer(t)
	fl.responses = []string{
		`{"role":"Backend Engineer","level":"Experienced (non-manager)","skills":["Go"],"salary_negotiable":true,"city":"TP.HCM, Vietnam","work_mode":"hybrid","exp_years_min":0.5,"exp_years_max":2.6,"summary":"Go role"}`,
		`{"role":"Data Engineer","level":"Tech Lead","skills":["Python"],"salary_negotiable":true,"city":null,"work_mode":"onsite","exp_years_min":-2,"exp_years_max":99,"summary":"Data role"}`,
	}
	p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)
	ms.AddPosting(store.JobPosting{
		ID: 1, Source: "vietnamworks", SourceJobID: "1", RawTitle: "Go Dev",
		URL: "u1", URLNorm: "u1", ContentHash: "h1", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
	})
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run posting 1: %v", err)
	}

	rawCity := "Hà Nội, Vietnam"
	ms.AddPosting(store.JobPosting{
		ID: 2, Source: "greenhouse", SourceJobID: "2", RawTitle: "Data Lead",
		City: &rawCity, URL: "u2", URLNorm: "u2", ContentHash: "h2", LastSeenAt: time.Now(),
		ExtractionStatus: "pending", DedupStatus: "pending",
	})
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run posting 2: %v", err)
	}

	m1 := ms.extracted[1]
	if m1.ExpYearsMin == nil || *m1.ExpYearsMin != 1 || m1.ExpYearsMax == nil || *m1.ExpYearsMax != 3 {
		t.Errorf("posting 1 exp_years = %v..%v, want 1..3", m1.ExpYearsMin, m1.ExpYearsMax)
	}
	if m1.City == nil || *m1.City != "Ho Chi Minh" {
		t.Errorf("posting 1 city = %v, want Ho Chi Minh", m1.City)
	}
	if m1.Level == nil || *m1.Level != "Mid-level" {
		t.Errorf("posting 1 level = %v, want Mid-level", m1.Level)
	}

	m2 := ms.extracted[2]
	if m2.ExpYearsMin != nil || m2.ExpYearsMax != nil {
		t.Errorf("posting 2 out-of-range exp_years should be nil, got %v..%v", m2.ExpYearsMin, m2.ExpYearsMax)
	}
	if m2.Level == nil || *m2.Level != "Lead" {
		t.Errorf("posting 2 level = %v, want Lead", m2.Level)
	}
	// Canonical created for posting 2 should normalize fallback raw City "Hà Nội, Vietnam" -> "Hanoi".
	foundHanoi := false
	for _, c := range ms.canonicals {
		if c.Title == "Data Lead" && c.City != nil && *c.City == "Hanoi" {
			foundHanoi = true
		}
	}
	if !foundHanoi {
		t.Errorf("expected canonical for Data Lead with normalized fallback city Hanoi, got %+v", ms.canonicals)
	}
}

func TestPipelineUpdateExistingCanonicalInPlace(t *testing.T) {
	t.Run("single-source linked posting updates canonical in place with canonical_created", func(t *testing.T) {
		ms := newMemStore()
		ms.canonicals[42] = store.CanonicalJob{
			ID:      42,
			Title:   "Old Title",
			Sources: []string{"vietnamworks"},
		}
		_, client := newFakeLLMServer(t)
		p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)

		cid := int64(42)
		ms.AddPosting(store.JobPosting{
			ID: 1, Source: "vietnamworks", SourceJobID: "1", CanonicalJobID: &cid,
			RawTitle: "Updated Go Engineer", URL: "u1", URLNorm: "u1", ContentHash: "h2",
			LastSeenAt: time.Now(), ExtractionStatus: "pending", DedupStatus: "pending",
		})

		if err := p.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if ms.updateCalls != 1 || ms.createCalls != 0 {
			t.Fatalf("updateCalls=%d createCalls=%d, want 1/0", ms.updateCalls, ms.createCalls)
		}
		if ms.dedupStatusOf(1) != "canonical_created" {
			t.Errorf("dedup_status = %q, want canonical_created", ms.dedupStatusOf(1))
		}
		if ms.canonicals[42].Title != "Updated Go Engineer" {
			t.Errorf("canonical title = %q, want Updated Go Engineer", ms.canonicals[42].Title)
		}
		if len(ms.canonicals) != 1 {
			t.Errorf("canonicals count = %d, want 1 (no orphan created)", len(ms.canonicals))
		}
	})

	t.Run("multi-source linked posting updates canonical in place with linked status", func(t *testing.T) {
		ms := newMemStore()
		ms.canonicals[55] = store.CanonicalJob{
			ID:      55,
			Title:   "Old Shared Title",
			Sources: []string{"vietnamworks", "topdev"},
		}
		_, client := newFakeLLMServer(t)
		p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)

		cid := int64(55)
		ms.AddPosting(store.JobPosting{
			ID: 2, Source: "vietnamworks", SourceJobID: "2", CanonicalJobID: &cid,
			RawTitle: "Updated Shared Title", URL: "u2", URLNorm: "u2", ContentHash: "h2",
			LastSeenAt: time.Now(), ExtractionStatus: "pending", DedupStatus: "pending",
		})

		if err := p.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if ms.updateCalls != 1 || ms.createCalls != 0 {
			t.Fatalf("updateCalls=%d createCalls=%d, want 1/0", ms.updateCalls, ms.createCalls)
		}
		if ms.dedupStatusOf(2) != "linked" {
			t.Errorf("dedup_status = %q, want linked (sourceCount=2)", ms.dedupStatusOf(2))
		}
		if len(ms.canonicals[55].Sources) != 2 {
			t.Errorf("sources = %v, want 2 preserved sources", ms.canonicals[55].Sources)
		}
	})

	t.Run("missing linked canonical falls back to createCanonical", func(t *testing.T) {
		ms := newMemStore()
		_, client := newFakeLLMServer(t)
		p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)

		missingID := int64(999)
		ms.AddPosting(store.JobPosting{
			ID: 3, Source: "topdev", SourceJobID: "3", CanonicalJobID: &missingID,
			RawTitle: "Recovered Role", URL: "u3", URLNorm: "u3", ContentHash: "h3",
			LastSeenAt: time.Now(), ExtractionStatus: "pending", DedupStatus: "pending",
		})

		if err := p.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if ms.updateCalls != 1 || ms.createCalls != 1 {
			t.Fatalf("updateCalls=%d createCalls=%d, want 1/1 (fallback after missing canonical)", ms.updateCalls, ms.createCalls)
		}
		if ms.dedupStatusOf(3) != "canonical_created" {
			t.Errorf("dedup_status = %q, want canonical_created", ms.dedupStatusOf(3))
		}
		if gotID := ms.dedupResults[3]; gotID == nil || *gotID != 1 {
			t.Errorf("new canonical_id = %v, want 1", gotID)
		}
	})
}

func TestPipelineSalarySanitization(t *testing.T) {
	tests := []struct {
		name           string
		llmJSON        string
		wantCurrency   string
		wantMinVND     *int64
		wantMaxVND     *int64
		wantMinCleared bool
	}{
		{
			name:         "missing currency with >= 1M inferred as VND",
			llmJSON:      `{"role":"Backend","level":"Mid-level","skills":["Go"],"salary_min":20000000,"salary_max":30000000,"salary_currency":null,"salary_period":"month","salary_negotiable":false,"city":"Hanoi","work_mode":"onsite","summary":"ok"}`,
			wantCurrency: "VND",
			wantMinVND:   ipr(20_000_000),
			wantMaxVND:   ipr(30_000_000),
		},
		{
			name:           "missing currency with ambiguous < 1M cleared and succeeds",
			llmJSON:        `{"role":"Backend","level":"Senior","skills":["Go"],"salary_min":2000,"salary_max":3000,"salary_currency":null,"salary_period":"month","salary_negotiable":false,"city":"Hanoi","work_mode":"remote","summary":"ok"}`,
			wantCurrency:   "",
			wantMinCleared: true,
		},
		{
			name:           "unsupported currency EUR cleared and succeeds",
			llmJSON:        `{"role":"Backend","level":"Senior","skills":["Go"],"salary_min":4000,"salary_max":5000,"salary_currency":"EUR","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","summary":"ok"}`,
			wantCurrency:   "",
			wantMinCleared: true,
		},
		{
			name:         "lowercase vnd normalized",
			llmJSON:      `{"role":"Backend","level":"Junior","skills":["Go"],"salary_min":15000000,"salary_max":18000000,"salary_currency":"vnd","salary_period":"month","salary_negotiable":false,"city":"Hanoi","work_mode":"onsite","summary":"ok"}`,
			wantCurrency: "VND",
			wantMinVND:   ipr(15_000_000),
			wantMaxVND:   ipr(18_000_000),
		},
		{
			name:         "dollar symbol normalized to USD",
			llmJSON:      `{"role":"Backend","level":"Senior","skills":["Go"],"salary_min":2000,"salary_max":3000,"salary_currency":"$","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","summary":"ok"}`,
			wantCurrency: "USD",
			wantMinVND:   ipr(51_000_000),
			wantMaxVND:   ipr(76_500_000),
		},
		{
			name:         "VND symbol VNĐ and inverted min > max swapped",
			llmJSON:      `{"role":"Backend","level":"Mid-level","skills":["Go"],"salary_min":35000000,"salary_max":25000000,"salary_currency":"VNĐ","salary_period":"month","salary_negotiable":false,"city":"Da Nang","work_mode":"onsite","summary":"ok"}`,
			wantCurrency: "VND",
			wantMinVND:   ipr(25_000_000),
			wantMaxVND:   ipr(35_000_000),
		},
		{
			name:           "negative and zero salary bounds cleared",
			llmJSON:        `{"role":"Backend","level":"Intern","skills":["Go"],"salary_min":-100,"salary_max":0,"salary_currency":"USD","salary_period":"month","salary_negotiable":true,"city":"Hanoi","work_mode":"onsite","summary":"ok"}`,
			wantCurrency:   "",
			wantMinCleared: true,
		},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ms := newMemStore()
			fl, client := newFakeLLMServer(t)
			fl.responses = []string{tc.llmJSON}
			p := newTestPipeline(ms, client, 1_000_000).WithWorkers(1)

			id := int64(i + 1)
			ms.AddPosting(store.JobPosting{
				ID: id, Source: "vietnamworks", SourceJobID: "s", RawTitle: "Go Dev",
				URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(),
				ExtractionStatus: "pending", DedupStatus: "pending",
			})
			if err := p.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if ms.statusOf(id) != "done" || ms.dead[id] {
				t.Fatalf("status=%q dead=%v, want done/false (must not die on salary edge case)", ms.statusOf(id), ms.dead[id])
			}
			m := ms.extracted[id]
			if gotCur := strPtrDeref(m.SalaryCurrency); gotCur != tc.wantCurrency {
				t.Errorf("SalaryCurrency = %q, want %q", gotCur, tc.wantCurrency)
			}
			if tc.wantMinCleared {
				if m.SalaryMin != nil || m.SalaryMax != nil || m.SalaryMinVND != nil || m.SalaryMaxVND != nil {
					t.Errorf("expected salary cleared, got min=%v max=%v minVND=%v maxVND=%v", m.SalaryMin, m.SalaryMax, m.SalaryMinVND, m.SalaryMaxVND)
				}
				return
			}
			if !eqI64(m.SalaryMinVND, tc.wantMinVND) || !eqI64(m.SalaryMaxVND, tc.wantMaxVND) {
				t.Errorf("SalaryVND = (%v, %v), want (%v, %v)", derefI64(m.SalaryMinVND), derefI64(m.SalaryMaxVND), derefI64(tc.wantMinVND), derefI64(tc.wantMaxVND))
			}
		})
	}
}
