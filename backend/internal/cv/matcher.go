// Package cv implements CV parsing and matching (§5).
package cv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/prompts"
)

const (
	matchSemaphore = 4    // concurrent LLM_MODEL_MATCH calls
	preTopN        = 15   // pre-score shortlist
	finalTopN      = 10   // final returned results
	maxCVExcerpt   = 4000 // max runes of CV text included in match prompt
)

// CVMatchResult is a single CV-to-JD match.
type CVMatchResult struct {
	Job           store.CVMatchCandidate `json:"job"`
	MatchScore    int                    `json:"match_score"`
	MatchReasons  []string               `json:"match_reasons"`
	SkillGaps     []string               `json:"skill_gaps"`
	CVSuggestions []string               `json:"cv_suggestions"`
}

// Matcher performs CV-to-JD retrieval and LLM-assisted scoring using concrete store and LLM client.
type Matcher struct {
	store       *store.Store
	llm         *llm.Client
	embedClient *llm.Client

	// unexported test seams for offline unit tests without live Postgres
	matchCandidatesFn func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error)
	recordUsageFn     func(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error
}

// NewMatcher constructs a concrete CV Matcher.
func NewMatcher(st *store.Store, llmClient *llm.Client) *Matcher {
	return &Matcher{store: st, llm: llmClient}
}

// WithEmbedClient configures a dedicated LLM client for CV embedding requests.
// When nil, the primary chat LLM client is used.
func (m *Matcher) WithEmbedClient(c *llm.Client) *Matcher {
	if m != nil {
		m.embedClient = c
	}
	return m
}

func (m *Matcher) embedLLM() *llm.Client {
	if m.embedClient != nil {
		return m.embedClient
	}
	return m.llm
}

func (m *Matcher) matchCandidates(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
	if m.matchCandidatesFn != nil {
		return m.matchCandidatesFn(ctx, embedding, f, limit)
	}
	return m.store.MatchCandidates(ctx, embedding, f, limit)
}

func (m *Matcher) recordUsage(ctx context.Context, purpose, model string, u llm.Usage) {
	if u.Requests == 0 && u.PromptTokens == 0 && u.CompletionTokens == 0 {
		return
	}
	if m.recordUsageFn != nil {
		_ = m.recordUsageFn(ctx, purpose, model, u.PromptTokens, u.CompletionTokens)
		return
	}
	if m.store != nil {
		_ = m.store.RecordLLMUsage(ctx, purpose, model, u.PromptTokens, u.CompletionTokens)
	}
}

type cvProfile struct {
	Roles    []string `json:"roles"`
	Level    string   `json:"level"`
	Skills   []string `json:"skills"`
	YearsExp *float64 `json:"years_exp,omitempty"`
	Summary  string   `json:"summary,omitempty"`
}

// MatchCV matches a CV against jobs:
//  1. Parallel CV extract (LLM_MODEL_EXTRACT) + CV embed (EMBEDDING_MODEL) with sibling cancellation.
//  2. store.MatchCandidates → Top 30 (hnsw iterative_scan + ef_search=100).
//  3. Pre-score (Jaccard skills + cosine) → Top 15.
//  4. LLM_MODEL_MATCH with semaphore 4 over Top 15 → match_score/reasons/gaps/suggestions.
//  5. Blended final score = 0.7*llm + 0.3*pre (scaled 0..100), sorted desc, Top 10.
func (m *Matcher) MatchCV(ctx context.Context, cvText string, f store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]CVMatchResult, error) {
	if m == nil || m.llm == nil || (m.store == nil && m.matchCandidatesFn == nil) {
		return nil, errors.New("cv: llm and store are required")
	}

	// --- 1. Parallel extract + embed with derived cancel context ---
	prepCtx, prepCancel := context.WithCancel(ctx)
	defer prepCancel()

	var (
		profile    cvProfile
		extractErr error
		cvVec      []float32
		embedErr   error
		prepWG     sync.WaitGroup
	)

	prepWG.Add(2)
	go func() {
		defer prepWG.Done()
		system, err := prompts.FS.ReadFile("extract_cv.txt")
		if err != nil {
			extractErr = err
			prepCancel()
			return
		}
		content, usage, err := m.llm.Chat(prepCtx, extractModel, string(system), cvText, true)
		m.recordUsage(ctx, "cv_extract", extractModel, usage)
		if err != nil {
			extractErr = err
			prepCancel()
			return
		}
		profile = parseCVProfile(content)
	}()

	go func() {
		defer prepWG.Done()
		vecs, usage, err := m.embedLLM().Embed(prepCtx, embedModel, []string{cvText})
		m.recordUsage(ctx, "cv_embed", embedModel, usage)
		if err != nil {
			embedErr = err
			prepCancel()
			return
		}
		if len(vecs) == 0 || len(vecs[0]) == 0 {
			embedErr = errors.New("empty cv embedding")
			prepCancel()
			return
		}
		cvVec = vecs[0]
	}()

	prepWG.Wait()
	if extractErr != nil {
		return nil, fmt.Errorf("cv extract: %w", extractErr)
	}
	if embedErr != nil {
		return nil, fmt.Errorf("cv embed: %w", embedErr)
	}

	// --- 2. Candidate retrieval: Top 30 ---
	cands, err := m.matchCandidates(ctx, cvVec, f, 30)
	if err != nil {
		return nil, fmt.Errorf("match candidates: %w", err)
	}
	if len(cands) == 0 {
		return nil, nil
	}

	// --- 3. Pre-score → Top 15 ---
	cvSkillSet := setOf(profile.Skills)
	type scoredItem struct {
		c   store.CVMatchCandidate
		pre float64
	}
	scored := make([]scoredItem, 0, len(cands))
	for _, c := range cands {
		jacc := jaccard(cvSkillSet, setOf(c.Skills))
		pre := clamp01(0.6*jacc + 0.4*clamp01(float64(c.VectorSim)))
		scored = append(scored, scoredItem{c: c, pre: pre})
	}
	sort.Slice(scored, func(i, j int) bool { return scored[i].pre > scored[j].pre })
	if len(scored) > preTopN {
		scored = scored[:preTopN]
	}

	// --- 4. LLM_MODEL_MATCH with semaphore 4 over Top 15 ---
	cvExcerpt := truncateRunes(cvText, maxCVExcerpt)
	sem := make(chan struct{}, matchSemaphore)
	var wg sync.WaitGroup
	results := make([]CVMatchResult, len(scored))
	var succeeded int32
	var errMu sync.Mutex
	var lastMatchErr error

	for i, s := range scored {
		wg.Add(1)
		go func(idx int, item scoredItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errMu.Lock()
				lastMatchErr = ctx.Err()
				errMu.Unlock()
				return
			}
			score, reasons, gaps, suggestions, usage, err := m.llmMatch(ctx, matchModel, profile, cvExcerpt, item.c)
			m.recordUsage(ctx, "cv_match", matchModel, usage)
			if err != nil {
				errMu.Lock()
				lastMatchErr = err
				errMu.Unlock()
				results[idx] = CVMatchResult{
					Job:       item.c,
					SkillGaps: deterministicGaps(cvSkillSet, setOf(item.c.Skills)),
				}
				return
			}
			atomic.AddInt32(&succeeded, 1)
			results[idx] = CVMatchResult{
				Job:           item.c,
				MatchScore:    score,
				MatchReasons:  reasons,
				SkillGaps:     union(deterministicGaps(cvSkillSet, setOf(item.c.Skills)), gaps),
				CVSuggestions: suggestions,
			}
		}(i, s)
	}
	wg.Wait()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(scored) > 0 && atomic.LoadInt32(&succeeded) == 0 {
		return nil, fmt.Errorf("all cv match llm calls failed: %w", lastMatchErr)
	}

	// --- 5. Blended final score = 0.7*llm + 0.3*pre → Top 10 (consistent 0..100 MatchScore) ---
	type finalItem struct {
		res   CVMatchResult
		final float64
	}
	final := make([]finalItem, 0, len(results))
	for i := range results {
		pre := scored[i].pre
		blended := clamp01(0.7*float64(results[i].MatchScore)/100.0 + 0.3*pre)
		res := results[i]
		res.MatchScore = int(math.Round(blended * 100))
		final = append(final, finalItem{res: res, final: blended})
	}
	sort.Slice(final, func(i, j int) bool {
		if final[i].final != final[j].final {
			return final[i].final > final[j].final
		}
		return final[i].res.Job.ID < final[j].res.Job.ID
	})
	if len(final) > finalTopN {
		final = final[:finalTopN]
	}
	out := make([]CVMatchResult, len(final))
	for i, fi := range final {
		out[i] = fi.res
	}
	return out, nil
}

func (m *Matcher) llmMatch(ctx context.Context, matchModel string, profile cvProfile, cvExcerpt string, c store.CVMatchCandidate) (int, []string, []string, []string, llm.Usage, error) {
	system, err := prompts.FS.ReadFile("match_cv_jd.txt")
	if err != nil {
		return 0, nil, nil, nil, llm.Usage{}, fmt.Errorf("load match prompt: %w", err)
	}
	user := fmt.Sprintf(
		"CV profile:\nroles=%s\nlevel=%s\nskills=%s\n\nCV excerpt:\n%s\n\nJob:\ntitle=%s\ncompany=%s\ncity=%s\nrole=%s\nlevel=%s\nwork_mode=%s\nskills=%s\n",
		strings.Join(profile.Roles, ", "),
		profile.Level,
		strings.Join(profile.Skills, ", "),
		cvExcerpt,
		c.Title,
		c.CompanyRaw,
		orEmpty(c.City),
		orEmpty(c.Role),
		orEmpty(c.Level),
		orEmpty(c.WorkMode),
		strings.Join(c.Skills, ", "),
	)
	content, usage, err := m.llm.Chat(ctx, matchModel, string(system), user, true)
	if err != nil {
		return 0, nil, nil, nil, usage, err
	}
	score, reasons, gaps, suggestions, err := parseMatch(content)
	return score, reasons, gaps, suggestions, usage, err
}

func parseMatch(content string) (int, []string, []string, []string, error) {
	var s struct {
		MatchScore    int      `json:"match_score"`
		MatchReasons  []string `json:"match_reasons"`
		SkillGaps     []string `json:"skill_gaps"`
		CVSuggestions []string `json:"cv_suggestions"`
	}
	cleaned := llm.TrimJSONFence(content)
	if err := json.Unmarshal([]byte(cleaned), &s); err != nil {
		return 0, nil, nil, nil, fmt.Errorf("parse match json: %w", err)
	}
	if s.MatchScore < 0 {
		s.MatchScore = 0
	}
	if s.MatchScore > 100 {
		s.MatchScore = 100
	}
	return s.MatchScore, s.MatchReasons, s.SkillGaps, s.CVSuggestions, nil
}

func parseCVProfile(content string) cvProfile {
	var p cvProfile
	cleaned := llm.TrimJSONFence(content)
	if err := json.Unmarshal([]byte(cleaned), &p); err != nil {
		return cvProfile{}
	}
	return p
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit])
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
	unionSize := len(a) + len(b) - inter
	if unionSize == 0 {
		return 0
	}
	return float64(inter) / float64(unionSize)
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

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
