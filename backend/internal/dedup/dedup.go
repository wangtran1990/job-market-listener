// Package dedup implements the 3-tier job deduplication logic (§4.2):
//
//	Tier 1: deterministic (source, source_job_id) upsert — done by crawler/store.
//	Tier 2: candidate blocking + deterministic auto-merge (this package).
//	Tier 3: LLM adjudication (this package, driven by pipeline).
package dedup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"job-market-listener/backend/internal/llm"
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

// Decision holds the parsed Tier 3 LLM adjudication result.
type Decision struct {
	Verdict    string
	Confidence float64
	Reason     string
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
// the Decision, token Usage, and any transport/prompt error.
// The caller (pipeline) handles dedup_decisions caching, usage recording, and saving.
func RunTier3(
	ctx context.Context,
	model string,
	posting Posting,
	candidate CanonicalJob,
	titleSim, vecSim float64,
	client *llm.Client,
) (Decision, llm.Usage, error) {
	if client == nil {
		return Decision{Verdict: "uncertain", Reason: "nil llm client"}, llm.Usage{}, errors.New("dedup: llm client is required")
	}
	system, err := prompts.FS.ReadFile("dedup_adjudicate.txt")
	if err != nil {
		return Decision{Verdict: "uncertain", Reason: fmt.Sprintf("prompt load failed: %v", err)}, llm.Usage{}, fmt.Errorf("load dedup prompt: %w", err)
	}
	user := fmt.Sprintf(
		"Job A (posting id=%d): title=%q company=%q city=%q body=%q\n"+
			"Job B (canonical id=%d): title=%q company=%q city=%q summary=%q\n"+
			"title_similarity: %.3f\nvector_similarity: %.3f\n",
		posting.ID, posting.Title, posting.Company, posting.City, posting.Body,
		candidate.ID, candidate.Title, candidate.Company, candidate.City, candidate.Summary,
		titleSim, vecSim,
	)
	content, usage, err := client.Chat(ctx, model, string(system), user, true)
	if err != nil {
		return Decision{Verdict: "uncertain", Reason: fmt.Sprintf("llm call failed: %v", err)}, usage, fmt.Errorf("dedup llm call: %w", err)
	}
	return parseAdjudicate(content), usage, nil
}

// parseAdjudicate extracts {verdict, confidence, reason} from the LLM JSON
// and enforces the DB verdict CHECK whitelist ('duplicate', 'distinct', 'uncertain').
func parseAdjudicate(content string) Decision {
	var s struct {
		Verdict    string  `json:"verdict"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	cleaned := llm.TrimJSONFence(content)
	if err := json.Unmarshal([]byte(cleaned), &s); err != nil {
		return Decision{Verdict: "uncertain", Confidence: 0, Reason: "unparseable adjudication"}
	}
	verdict := strings.ToLower(strings.TrimSpace(s.Verdict))
	switch verdict {
	case "duplicate", "distinct", "uncertain":
	default:
		verdict = "uncertain"
	}
	conf := s.Confidence
	if conf < 0 || conf > 1 {
		conf = 0
	}
	return Decision{Verdict: verdict, Confidence: conf, Reason: s.Reason}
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
