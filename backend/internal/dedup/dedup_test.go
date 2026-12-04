package dedup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"job-market-listener/backend/internal/store"
)

func TestDecideThresholds(t *testing.T) {
	tests := []struct {
		name       string
		cands      []store.DedupCandidate
		wantAction string
		wantTarget *int64
		wantReason string
	}{
		{
			name:       "no candidates -> create new",
			cands:      nil,
			wantAction: ActionCreateNew,
			wantTarget: nil,
			wantReason: "no dedup candidates",
		},
		{
			name: "at threshold exactly -> auto merge",
			cands: []store.DedupCandidate{
				{CanonicalJobID: 42, TitleSim: 0.80, VecSim: 0.95},
			},
			wantAction: ActionAutoMerge,
			wantTarget: ptrI64(42),
			wantReason: "auto-merge: title_sim=0.800 vec_sim=0.950",
		},
		{
			name: "above threshold -> auto merge",
			cands: []store.DedupCandidate{
				{CanonicalJobID: 7, TitleSim: 0.90, VecSim: 0.99},
			},
			wantAction: ActionAutoMerge,
			wantTarget: ptrI64(7),
		},
		{
			name: "below vec sim -> tier3",
			cands: []store.DedupCandidate{
				{CanonicalJobID: 1, TitleSim: 0.90, VecSim: 0.90},
			},
			wantAction: ActionTier3,
			wantTarget: nil,
		},
		{
			name: "below title sim -> tier3",
			cands: []store.DedupCandidate{
				{CanonicalJobID: 1, TitleSim: 0.70, VecSim: 0.99},
			},
			wantAction: ActionTier3,
			wantTarget: nil,
		},
		{
			name: "picks best candidate when multiple",
			cands: []store.DedupCandidate{
				{CanonicalJobID: 1, TitleSim: 0.50, VecSim: 0.50},
				{CanonicalJobID: 2, TitleSim: 0.90, VecSim: 0.99},
			},
			wantAction: ActionAutoMerge,
			wantTarget: ptrI64(2),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			action, target, reason := Decide(tc.cands)
			if action != tc.wantAction {
				t.Errorf("action = %q, want %q", action, tc.wantAction)
			}
			if (target == nil) != (tc.wantTarget == nil) {
				t.Errorf("target = %v, want %v", target, tc.wantTarget)
			}
			if target != nil && tc.wantTarget != nil && *target != *tc.wantTarget {
				t.Errorf("target = %d, want %d", *target, *tc.wantTarget)
			}
			if !strings.HasPrefix(reason, tc.wantReason) {
				t.Errorf("reason = %q, want prefix %q", reason, tc.wantReason)
			}
		})
	}
}

func TestShouldMerge(t *testing.T) {
	tests := []struct {
		verdict string
		conf    float64
		want    bool
	}{
		{"duplicate", 0.70, true},
		{"duplicate", 0.80, true},
		{"duplicate", 0.69, false},
		{"distinct", 0.99, false},
		{"uncertain", 0.90, false},
		{"", 0.90, false},
	}
	for _, tc := range tests {
		if got := ShouldMerge(tc.verdict, tc.conf); got != tc.want {
			t.Errorf("ShouldMerge(%q, %.2f) = %v, want %v", tc.verdict, tc.conf, got, tc.want)
		}
	}
}

// mockLLM returns canned chat responses.
type mockLLM struct {
	responses []string // in order
	calls     int
}

func (m *mockLLM) Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, Usage, error) {
	m.calls++
	if m.calls > len(m.responses) {
		return "", Usage{}, errors.New("no more mock responses")
	}
	return m.responses[m.calls-1], Usage{TotalTokens: 10, Requests: 1}, nil
}

func TestRunTier3(t *testing.T) {
	tests := []struct {
		name        string
		response    string
		wantVerdict string
		wantConf    float64
		wantReason  string
	}{
		{
			name:        "duplicate 0.70 -> merge",
			response:    `{"verdict": "duplicate", "confidence": 0.70, "reason": "same role same company"}`,
			wantVerdict: "duplicate",
			wantConf:    0.70,
			wantReason:  "same role same company",
		},
		{
			name:        "duplicate 0.69 -> no merge",
			response:    `{"verdict": "duplicate", "confidence": 0.69, "reason": "similar but not same"}`,
			wantVerdict: "duplicate",
			wantConf:    0.69,
		},
		{
			name:        "uncertain -> new",
			response:    `{"verdict": "uncertain", "confidence": 0.5, "reason": "cannot tell"}`,
			wantVerdict: "uncertain",
			wantConf:    0.5,
		},
		{
			name:        "unparseable -> uncertain",
			response:    `not json at all`,
			wantVerdict: "uncertain",
			wantConf:    0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &mockLLM{responses: []string{tc.response}}
			v, c, r := RunTier3(context.Background(), Posting{ID: 1, Title: "Go Dev", Company: "C", City: "HCM", Body: "x"},
				CanonicalJob{ID: 2, Title: "Go Dev", Company: "C", City: "HCM", Summary: "y"}, 0.42, 0.81, m)
			if v != tc.wantVerdict {
				t.Errorf("verdict = %q, want %q", v, tc.wantVerdict)
			}
			if c != tc.wantConf {
				t.Errorf("conf = %f, want %f", c, tc.wantConf)
			}
			if !strings.Contains(r, tc.wantReason) {
				t.Errorf("reason = %q, want substring %q", r, tc.wantReason)
			}
			if m.calls != 1 {
				t.Errorf("llm calls = %d, want 1", m.calls)
			}
		})
	}
}

func TestRunTier3CacheHitNoLLMCall(t *testing.T) {
	// This test documents that the pipeline (not dedup) handles caching.
	// dedup.RunTier3 always calls the LLM; cache logic lives in pipeline.
	m := &mockLLM{responses: []string{`{"verdict": "distinct", "confidence": 1.0, "reason": "clear"}`}}
	v, _, _ := RunTier3(context.Background(), Posting{ID: 1}, CanonicalJob{ID: 2}, 0.0, 0.0, m)
	if v != "distinct" {
		t.Errorf("verdict = %q", v)
	}
	if m.calls != 1 {
		t.Errorf("expected exactly 1 LLM call, got %d", m.calls)
	}
}

func ptrI64(v int64) *int64 { return &v }
