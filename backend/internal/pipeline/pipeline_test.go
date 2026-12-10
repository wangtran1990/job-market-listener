package pipeline

import (
	"context"
	"encoding/json"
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
	mu           sync.Mutex
	srv          *httptest.Server
	chatCalls    int
	embedCalls   int
	responses    []string
	embedVecs    [][]float32
	failChat     bool
	failEmbed    bool
	promptTok    int64
	compTok      int64
	chatDelay    time.Duration
	lastUserBody string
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
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"chat boom","type":"invalid_request_error"}}`)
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
			fail := f.failEmbed
			var vec []float32
			if len(f.embedVecs) > 0 {
				vec = f.embedVecs[0]
				f.embedVecs = f.embedVecs[1:]
			} else {
				vec = []float32{0.1, 0.2, 0.3}
			}
			f.mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"embed boom","type":"invalid_request_error"}}`)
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
	recovered     int
	canonicals    map[int64]store.CanonicalJob
	dedupResults  map[int64]*int64
	decisions     map[[2]int64]store.DedupDecision
	tokensUsed    int64
	usagePurposes []string
	mergeCalls    int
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
			id := int64(len(m.canonicals) + 1)
			c.ID = id
			m.canonicals[id] = c
			return id, nil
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
		ops:          ms.ops(),
		llm:          client,
		extractModel: "extract-m",
		embedModel:   "embed-m",
		dailyBudget:  budget,
		usdToVND:     25500,
		workerN:      defaultWorkerN,
		version:      1,
		loopInterval: 20 * time.Millisecond,
		staleAfter:   defaultStaleAfter,
		wakeCh:       make(chan struct{}, 1),
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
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
	fl.failChat = true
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
