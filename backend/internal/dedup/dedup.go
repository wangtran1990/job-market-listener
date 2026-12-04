// Package dedup implements the 3-tier job deduplication logic (§4.2):
//
//	Tier 1: deterministic (source, source_job_id) upsert — done by crawler/store.
//	Tier 2: candidate blocking + deterministic auto-merge (this package).
//	Tier 3: LLM adjudication (this package, driven by pipeline).
package dedup

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/prompts"
)

const (
	// ActionAutoMerge merges deterministically without LLM.
	ActionAutoMerge = "auto_merge"
	// ActionTier3 leaves the pair to LLM adjudication.
	ActionTier3 = "tier3"
	// ActionCreateNew creates a fresh canonical job.
	ActionCreateNew = "create_new"

	autoMergeVecSim   = 0.95 // cosine threshold
	autoMergeTitleSim = 0.80 // title similarity threshold
	tier3MergeConf    = 0.70 // LLM confidence threshold to merge
)

// Posting is the minimal view of a crawled job posting needed by Tier 2/3.
type Posting struct {
	ID      int64
	Title   string
	Company string
	City    string
	Body    string
}

// CanonicalJob is the minimal view of a canonical job needed by Tier 2/3.
type CanonicalJob struct {
	ID      int64
	Title   string
	Company string
	City    string
	Summary string
}

// LLMClient is the subset of the LLM client used for Tier 3 adjudication.
type LLMClient interface {
	Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, Usage, error)
}

// Usage mirrors llm.Usage so dedup stays decoupled from the llm package.
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	Requests         int
}

// Decide applies Tier 2 deterministic rules over ranked candidates
// (store.FindDedupCandidates returns them already ordered by best score).
//
//   - No candidates        → create_new
//   - cos >= 0.95 && title_sim >= 0.80 → auto_merge into the best candidate
//   - otherwise            → tier3 (LLM adjudication)
func Decide(candidates []store.DedupCandidate) (action string, targetID *int64, reason string) {
	if len(candidates) == 0 {
		return ActionCreateNew, nil, "no dedup candidates"
	}

	SortCandidates(candidates)
	best := candidates[0]
	if best.VecSim >= autoMergeVecSim && best.TitleSim >= autoMergeTitleSim {
		id := best.CanonicalJobID
		return ActionAutoMerge, &id,
			fmt.Sprintf("auto-merge: title_sim=%.3f vec_sim=%.3f", best.TitleSim, best.VecSim)
	}
	return ActionTier3, nil,
		fmt.Sprintf("below auto-merge threshold: title_sim=%.3f vec_sim=%.3f", best.TitleSim, best.VecSim)
}

// RunTier3 asks the LLM to adjudicate a (posting, canonical) pair and returns
// the verdict, confidence, and reason. The caller (pipeline) is responsible for
// checking the dedup_decisions cache before invoking this and for saving the
// result afterwards.
func RunTier3(ctx context.Context, posting Posting, candidate CanonicalJob, titleSim, vecSim float64, llm LLMClient) (verdict string, confidence float64, reason string) {
	system, err := prompts.FS.ReadFile("dedup_adjudicate.txt")
	if err != nil {
		return "uncertain", 0, fmt.Sprintf("prompt load failed: %v", err)
	}
	user := fmt.Sprintf(
		"Job A (posting id=%d): title=%q company=%q city=%q body=%q\n"+
			"Job B (canonical id=%d): title=%q company=%q city=%q summary=%q\n"+
			"title_similarity: %.3f\nvector_similarity: %.3f\n",
		posting.ID, posting.Title, posting.Company, posting.City, posting.Body,
		candidate.ID, candidate.Title, candidate.Company, candidate.City, candidate.Summary,
		titleSim, vecSim,
	)
	content, _, err := llm.Chat(ctx, "extract", string(system), user, true)
	if err != nil {
		return "uncertain", 0, fmt.Sprintf("llm call failed: %v", err)
	}
	verdict, confidence, reason = parseAdjudicate(content)
	return verdict, confidence, reason
}

// parseAdjudicate extracts {verdict, confidence, reason} from the LLM JSON.
func parseAdjudicate(content string) (string, float64, string) {
	var s struct {
		Verdict    string  `json:"verdict"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	content = trimJSONFence(content)
	if err := json.Unmarshal([]byte(content), &s); err != nil {
		return "uncertain", 0, "unparseable adjudication: " + content
	}
	if s.Verdict == "" {
		s.Verdict = "uncertain"
	}
	if s.Confidence < 0 || s.Confidence > 1 {
		s.Confidence = 0
	}
	return s.Verdict, s.Confidence, s.Reason
}

// ShouldMerge reports whether a Tier 3 verdict warrants merging.
func ShouldMerge(verdict string, confidence float64) bool {
	return verdict == "duplicate" && confidence >= tier3MergeConf
}

// SortCandidates orders candidates by descending combined score so Decide picks
// the best one first. (store already orders them; this is a pure helper.)
func SortCandidates(cands []store.DedupCandidate) {
	sort.Slice(cands, func(i, j int) bool {
		si := cands[i].TitleSim
		if cands[i].VecSim > si {
			si = cands[i].VecSim
		}
		sj := cands[j].TitleSim
		if cands[j].VecSim > sj {
			sj = cands[j].VecSim
		}
		return si > sj
	})
}

func trimJSONFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
