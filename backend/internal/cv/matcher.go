// Package cv implements CV parsing and matching (§5).
package cv

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/prompts"
)

// LLMClient is the subset of the LLM client used for CV matching.
type LLMClient interface {
	Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, Usage, error)
	Embed(ctx context.Context, model string, texts []string) ([][]float32, Usage, error)
}

// Usage mirrors llm.Usage so cv stays decoupled from the llm package.
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	Requests         int
}

// Store is the subset of store used for candidate retrieval.
type Store interface {
	MatchCandidates(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error)
}

const (
	matchSemaphore = 4  // concurrent LLM_MODEL_MATCH calls
	preTopN        = 15 // pre-score shortlist
	finalTopN      = 10 // final returned results
)

// CVMatchResult is a single CV-to-JD match.
type CVMatchResult struct {
	Job           store.CVMatchCandidate `json:"job"`
	MatchScore    int                    `json:"match_score"`
	MatchReasons  []string               `json:"match_reasons"`
	SkillGaps     []string               `json:"skill_gaps"`
	CVSuggestions []string               `json:"cv_suggestions"`
}

// MatchCV matches a CV against jobs:
//  1. Parallel CV extract (LLM_MODEL_EXTRACT) + CV embed (EMBEDDING_MODEL).
//  2. store.MatchCandidates → Top 30 (hnsw iterative_scan + ef_search=100).
//  3. Pre-score (Jaccard skills + cosine) → Top 15.
//  4. LLM_MODEL_MATCH with semaphore 4 over Top 15 → match_score/reasons/gaps/suggestions.
//  5. Final score = 0.7*llm + 0.3*pre, sorted desc, Top 10.
func MatchCV(ctx context.Context, cvText string, f store.CVMatchFilter, matchModel, embedModel, extractModel string, llm LLMClient, st Store) ([]CVMatchResult, error) {
	if llm == nil || st == nil {
		return nil, fmt.Errorf("cv: llm and store are required")
	}

	type extractOut struct {
		skills []string
		err    error
	}
	type embedOut struct {
		vecs [][]float32
		err  error
	}
	extractCh := make(chan extractOut, 1)
	embedCh := make(chan embedOut, 1)

	go func() {
		system, err := prompts.FS.ReadFile("extract_cv.txt")
		if err != nil {
			extractCh <- extractOut{err: err}
			return
		}
		content, _, err := llm.Chat(ctx, extractModel, string(system), cvText, true)
		if err != nil {
			extractCh <- extractOut{err: err}
			return
		}
		skills, _, _ := parseCVProfile(content)
		extractCh <- extractOut{skills: skills}
	}()
	go func() {
		vecs, _, err := llm.Embed(ctx, embedModel, []string{cvText})
		embedCh <- embedOut{vecs: vecs, err: err}
	}()

	var cvSkills []string
	var cvVec []float32
	select {
	case eo := <-extractCh:
		if eo.err != nil {
			return nil, fmt.Errorf("cv extract: %w", eo.err)
		}
		cvSkills = eo.skills
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case eo := <-embedCh:
		if eo.err != nil {
			return nil, fmt.Errorf("cv embed: %w", eo.err)
		}
		if len(eo.vecs) == 0 {
			return nil, fmt.Errorf("empty cv embedding")
		}
		cvVec = eo.vecs[0]
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// --- 2. Candidate retrieval: Top 30 ---
	cands, err := st.MatchCandidates(ctx, cvVec, f, 30)
	if err != nil {
		return nil, fmt.Errorf("match candidates: %w", err)
	}
	if len(cands) == 0 {
		return nil, nil
	}

	// --- 3. Pre-score → Top 15 ---
	cvSkillSet := setOf(cvSkills)
	type scoredItem struct {
		c   store.CVMatchCandidate
		pre float64
	}
	scored := make([]scoredItem, 0, len(cands))
	for _, c := range cands {
		jacc := jaccard(cvSkillSet, setOf(c.Skills))
		pre := 0.6*jacc + 0.4*float64(c.VectorSim)
		scored = append(scored, scoredItem{c: c, pre: pre})
	}
	sort.Slice(scored, func(i, j int) bool { return scored[i].pre > scored[j].pre })
	if len(scored) > preTopN {
		scored = scored[:preTopN]
	}

	// --- 4. LLM_MODEL_MATCH with semaphore 4 over Top 15 ---
	sem := make(chan struct{}, matchSemaphore)
	var wg sync.WaitGroup
	results := make([]CVMatchResult, len(scored))
	for i, s := range scored {
		wg.Add(1)
		go func(idx int, c store.CVMatchCandidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			score, reasons, gaps, suggestions := llmMatch(ctx, matchModel, cvText, cvSkills, c, llm)
			results[idx] = CVMatchResult{
				Job:           c,
				MatchScore:    score,
				MatchReasons:  reasons,
				SkillGaps:     union(deterministicGaps(cvSkillSet, setOf(c.Skills)), gaps),
				CVSuggestions: suggestions,
			}
		}(i, s.c)
	}
	wg.Wait()

	// --- 5. Final score = 0.7*llm + 0.3*pre → Top 10 ---
	type finalItem struct {
		res   CVMatchResult
		final float64
	}
	preByID := map[int64]float64{}
	for _, s := range scored {
		preByID[s.c.ID] = s.pre
	}
	final := make([]finalItem, 0, len(results))
	for i := range results {
		pre := preByID[results[i].Job.ID]
		fs := 0.7*float64(results[i].MatchScore)/100.0 + 0.3*pre
		final = append(final, finalItem{res: results[i], final: fs})
	}
	sort.Slice(final, func(i, j int) bool { return final[i].final > final[j].final })
	if len(final) > finalTopN {
		final = final[:finalTopN]
	}
	out := make([]CVMatchResult, len(final))
	for i, fi := range final {
		out[i] = fi.res
	}
	return out, nil
}

func llmMatch(ctx context.Context, matchModel, cvText string, cvSkills []string, c store.CVMatchCandidate, llm LLMClient) (int, []string, []string, []string) {
	system, err := prompts.FS.ReadFile("match_cv_jd.txt")
	if err != nil {
		return 0, nil, nil, nil
	}
	user := fmt.Sprintf(
		"CV profile:\nskills=%v\n\nJob:\ntitle=%s\ncompany=%s\ncity=%s\nskills=%v\n",
		strings.Join(cvSkills, ", "), c.Title, c.CompanyRaw, orEmpty(c.City), strings.Join(c.Skills, ", "),
	)
	content, _, err := llm.Chat(ctx, matchModel, string(system), user, true)
	if err != nil {
		return 0, nil, nil, nil
	}
	return parseMatch(content)
}

func parseMatch(content string) (int, []string, []string, []string) {
	var s struct {
		MatchScore    int      `json:"match_score"`
		MatchReasons  []string `json:"match_reasons"`
		SkillGaps     []string `json:"skill_gaps"`
		CVSuggestions []string `json:"cv_suggestions"`
	}
	content = trimJSONFence(content)
	if err := json.Unmarshal([]byte(content), &s); err != nil {
		return 0, nil, nil, nil
	}
	if s.MatchScore < 0 {
		s.MatchScore = 0
	}
	if s.MatchScore > 100 {
		s.MatchScore = 100
	}
	return s.MatchScore, s.MatchReasons, s.SkillGaps, s.CVSuggestions
}

func setOf(ss []string) map[string]struct{} {
	m := map[string]struct{}{}
	for _, s := range ss {
		if s != "" {
			m[strings.ToLower(s)] = struct{}{}
		}
	}
	return m
}

func jaccard(a, b map[string]struct{}) float64 {
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func deterministicGaps(cvSkills, jobSkills map[string]struct{}) []string {
	var gaps []string
	for k := range jobSkills {
		if _, ok := cvSkills[k]; !ok {
			gaps = append(gaps, k)
		}
	}
	sort.Strings(gaps)
	return gaps
}

func union(a, b []string) []string {
	set := map[string]struct{}{}
	for _, s := range a {
		set[s] = struct{}{}
	}
	for _, s := range b {
		set[s] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func parseCVProfile(content string) (skills []string, level, role string) {
	var p struct {
		Roles  []string `json:"roles"`
		Level  string   `json:"level"`
		Skills []string `json:"skills"`
	}
	content = trimJSONFence(content)
	if err := json.Unmarshal([]byte(content), &p); err != nil {
		return nil, "", ""
	}
	return p.Skills, p.Level, strings.Join(p.Roles, ", ")
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func trimJSONFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
