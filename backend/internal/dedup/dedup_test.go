package dedup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"job-market-listener/backend/internal/llm"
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

func newFakeLLMServer(t *testing.T, reply string, gotModel *string, calls *int) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		*gotModel = req.Model
		*calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": reply}},
			},
			"usage": map[string]int64{
				"prompt_tokens":     12,
				"completion_tokens": 8,
				"total_tokens":      20,
			},
		})
	}))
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
			name:        "bogus verdict -> whitelisted to uncertain",
			response:    `{"verdict": "maybe_same", "confidence": 0.9, "reason": "huh"}`,
			wantVerdict: "uncertain",
			wantConf:    0.9,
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
			var gotModel string
			var calls int
			srv := newFakeLLMServer(t, tc.response, &gotModel, &calls)
			defer srv.Close()

			client := llm.New(srv.URL, "sk-test", 5*time.Second)
			dec, usage, err := RunTier3(
				context.Background(),
				"gpt-4.1-mini",
				Posting{ID: 1, Title: "Go Dev", Company: "C", City: "HCM", Body: "x"},
				CanonicalJob{ID: 2, Title: "Go Dev", Company: "C", City: "HCM", Summary: "y"},
				0.42, 0.81,
				client,
			)
			if err != nil {
				t.Fatalf("RunTier3 err: %v", err)
			}
			if gotModel != "gpt-4.1-mini" {
				t.Errorf("model sent = %q, want gpt-4.1-mini", gotModel)
			}
			if dec.Verdict != tc.wantVerdict {
				t.Errorf("verdict = %q, want %q", dec.Verdict, tc.wantVerdict)
			}
			if dec.Confidence != tc.wantConf {
				t.Errorf("conf = %f, want %f", dec.Confidence, tc.wantConf)
			}
			if tc.wantReason != "" && !strings.Contains(dec.Reason, tc.wantReason) {
				t.Errorf("reason = %q, want substring %q", dec.Reason, tc.wantReason)
			}
			if usage.PromptTokens != 12 || usage.CompletionTokens != 8 || usage.Requests != 1 {
				t.Errorf("usage = %+v", usage)
			}
			if calls != 1 {
				t.Errorf("llm calls = %d, want 1", calls)
			}
		})
	}
}

func ptrI64(v int64) *int64 { return &v }
