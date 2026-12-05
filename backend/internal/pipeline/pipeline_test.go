package pipeline

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"job-market-listener/backend/internal/dedup"
	"job-market-listener/backend/internal/store"
)

// ----- mock LLM -----

type mockLLM struct {
	mu           sync.Mutex
	chatCalls    int
	embedCalls   int
	responses    []string // canned chat responses, in order
	embedVecs    [][]float32
	failChat     bool
	failEmbed    bool
	budgetReject bool
	promptTok    int64
	compTok      int64
}

func (m *mockLLM) Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, dedup.Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chatCalls++
	if m.failChat {
		return "", dedup.Usage{}, errors.New("chat boom")
	}
	if len(m.responses) == 0 {
		return `{"role":"dev","level":"Mid-level","skills":["Go"],"salary_min":15,"salary_max":25,"salary_currency":"VND","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":2,"exp_years_max":5,"language_req":["English"],"domain":"SaaS","summary":"Go backend role"}`, dedup.Usage{TotalTokens: 10, PromptTokens: m.promptTok, CompletionTokens: m.compTok, Requests: 1}, nil
	}
	r := m.responses[0]
	m.responses = m.responses[1:]
	return r, dedup.Usage{TotalTokens: 10, PromptTokens: m.promptTok, CompletionTokens: m.compTok, Requests: 1}, nil
}

func (m *mockLLM) Embed(ctx context.Context, model string, texts []string) ([][]float32, dedup.Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.embedCalls++
	if m.failEmbed {
		return nil, dedup.Usage{}, errors.New("embed boom")
	}
	if len(m.embedVecs) > 0 {
		v := m.embedVecs[0]
		m.embedVecs = m.embedVecs[1:]
		return [][]float32{v}, dedup.Usage{TotalTokens: 5, Requests: 1}, nil
	}
	return [][]float32{{0.1, 0.2, 0.3}}, dedup.Usage{TotalTokens: 5, Requests: 1}, nil
}

// ----- mock store -----

type mockStore struct {
	mu           sync.Mutex
	postings     map[int64]store.JobPosting
	claimCount   int
	extracted    map[int64]store.ExtractedMetrics
	failed       map[int64]int // id -> attempts
	dead         map[int64]bool
	canonicals   map[int64]store.CanonicalJob
	dedupResults map[int64]*int64 // posting id -> canonical id
	dedupStatus  map[int64]string
	decisions    map[[2]int64]store.DedupDecision
	tokensUsed   int64
	usageCalls   int
	mergeCalls   int
	candidates   []store.DedupCandidate
}

func newMockStore() *mockStore {
	return &mockStore{
		postings:     map[int64]store.JobPosting{},
		extracted:    map[int64]store.ExtractedMetrics{},
		failed:       map[int64]int{},
		dead:         map[int64]bool{},
		canonicals:   map[int64]store.CanonicalJob{},
		dedupResults: map[int64]*int64{},
		dedupStatus:  map[int64]string{},
		decisions:    map[[2]int64]store.DedupDecision{},
	}
}

func (m *mockStore) AddPosting(j store.JobPosting) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.postings[j.ID] = j
}

func (m *mockStore) ClaimPendingExtraction(ctx context.Context, limit int) ([]store.JobPosting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claimCount++
	var out []store.JobPosting
	for _, j := range m.postings {
		if j.ExtractionStatus == "pending" {
			out = append(out, j)
			j.ExtractionStatus = "processing"
			m.postings[j.ID] = j
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *mockStore) MarkExtracted(ctx context.Context, id int64, metrics store.ExtractedMetrics, version int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.extracted[id] = metrics
	if j, ok := m.postings[id]; ok {
		j.ExtractionStatus = "done"
		j.ExtractedAt = ptrTime(time.Now())
		m.postings[id] = j
	}
	return nil
}

func (m *mockStore) MarkExtractFailed(ctx context.Context, id int64, errMsg string, maxAttempts int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed[id]++
	if j, ok := m.postings[id]; ok {
		j.ExtractionError = &errMsg
		if m.failed[id] >= maxAttempts {
			j.ExtractionStatus = "dead"
			m.dead[id] = true
		} else {
			j.ExtractionStatus = "pending"
		}
		m.postings[id] = j
	}
	return nil
}

func (m *mockStore) FindDedupCandidates(ctx context.Context, title string, embedding []float32, companyNorm string, city *string, postedAt *time.Time, excludeSource string) ([]store.DedupCandidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.candidates, nil
}

func (m *mockStore) CreateCanonical(ctx context.Context, c store.CanonicalJob, embedding []float32) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := int64(len(m.canonicals) + 1)
	c.ID = id
	m.canonicals[id] = c
	return id, nil
}

func (m *mockStore) MergeIntoCanonical(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mergeCalls++
	return nil
}

func (m *mockStore) MarkDedupResult(ctx context.Context, postingID int64, canonicalID *int64, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dedupResults[postingID] = canonicalID
	if j, ok := m.postings[postingID]; ok {
		j.DedupStatus = status
		j.CanonicalJobID = canonicalID
		m.postings[postingID] = j
	}
	return nil
}

func (m *mockStore) GetDedupDecision(ctx context.Context, postingID, canonicalID int64) (*store.DedupDecision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.decisions[[2]int64{postingID, canonicalID}]
	if !ok {
		return nil, nil
	}
	return &d, nil
}

func (m *mockStore) SaveDedupDecision(ctx context.Context, d store.DedupDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.decisions[[2]int64{d.JobPostingID, d.CandidateCanonicalID}] = d
	return nil
}

func (m *mockStore) TokensUsedToday(ctx context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usageCalls++
	return m.tokensUsed, nil
}

func (m *mockStore) RecordLLMUsage(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokensUsed += promptTokens + completionTokens
	return nil
}

func (m *mockStore) statusOf(id int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j, ok := m.postings[id]; ok {
		return j.ExtractionStatus
	}
	return ""
}

func ptrTime(t time.Time) *time.Time { return &t }

// ----- tests -----

func TestPipelineBudgetStopsLLM(t *testing.T) {
	ms := newMockStore()
	ms.tokensUsed = 1000000 // at budget
	ll := &mockLLM{}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending"})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ll.chatCalls != 0 {
		t.Errorf("chatCalls = %d, want 0 (budget exceeded)", ll.chatCalls)
	}
	if ms.statusOf(1) != "pending" {
		t.Errorf("status = %q, want pending", ms.statusOf(1))
	}
}

func TestPipelineThreeFailuresDead(t *testing.T) {
	ms := newMockStore()
	ll := &mockLLM{failChat: true}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending"})

	// Run 3 times: each claim re-processes the pending item (status resets to pending on fail < 3).
	for i := 0; i < 3; i++ {
		if err := p.Run(context.Background()); err != nil {
			t.Fatalf("Run %d: %v", i, err)
		}
	}
	if ms.statusOf(1) != "dead" {
		t.Errorf("status = %q, want dead after 3 failures", ms.statusOf(1))
	}
}

func TestPipelineInvalidJSONFailed(t *testing.T) {
	ms := newMockStore()
	ll := &mockLLM{responses: []string{"not json"}}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "t", URL: "u", URLNorm: "u", ContentHash: "h", ExtractionStatus: "pending"})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.statusOf(1) != "pending" {
		t.Errorf("status = %q, want pending (retry after invalid json)", ms.statusOf(1))
	}
}

func TestPipelineSuccessPath(t *testing.T) {
	ms := newMockStore()
	ll := &mockLLM{
		responses: []string{`{"role":"dev","level":"Mid-level","skills":["Go"],"salary_min":15,"salary_max":25,"salary_currency":"VND","salary_period":"month","salary_negotiable":false,"city":"Ho Chi Minh","work_mode":"hybrid","exp_years_min":2,"exp_years_max":5,"language_req":["English"],"domain":"SaaS","summary":"Go backend"}`},
		embedVecs: [][]float32{{0.1, 0.2, 0.3}},
	}
	p := New(ms, ll, "extract-m", "embed-m", 1000000, 25500)
	ms.AddPosting(store.JobPosting{ID: 1, Source: "x", SourceJobID: "1", RawTitle: "Go Dev", URL: "u", URLNorm: "u", ContentHash: "h", LastSeenAt: time.Now(), ExtractionStatus: "pending"})

	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms.statusOf(1) != "done" {
		t.Errorf("status = %q, want done", ms.statusOf(1))
	}
	if _, ok := ms.extracted[1]; !ok {
		t.Error("expected extracted metrics stored")
	}
	if ll.chatCalls != 1 || ll.embedCalls != 1 {
		t.Errorf("chat=%d embed=%d, want 1/1", ll.chatCalls, ll.embedCalls)
	}
}

func TestTrimJSONFence(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain json", in: `{"a":1}`, want: `{"a":1}`},
		{name: "json fence", in: "```json\n{\"a\":1}\n```", want: `{"a":1}`},
		{name: "bare fence", in: "```\n{\"a\":1}\n```", want: `{"a":1}`},
		{name: "no fence", in: "  {\"a\":1}  ", want: `{"a":1}`},
		{name: "empty", in: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trimJSONFence(tc.in); got != tc.want {
				t.Errorf("trimJSONFence(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
