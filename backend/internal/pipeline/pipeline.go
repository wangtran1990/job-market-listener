// Package pipeline runs the extraction/deduplication worker pool (§4.2).
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"job-market-listener/backend/internal/dedup"
	"job-market-listener/backend/internal/store"
	"job-market-listener/backend/prompts"
)

// maxAttempts is the maximum extraction attempts before a posting goes dead.
const maxAttempts = 3

// defaultBatch is how many postings are claimed per ClaimPendingExtraction round.
const defaultBatch = 20

// defaultWorkerN is the pipeline worker pool size.
const defaultWorkerN = 4

// LLMClient is the subset of the LLM client used by the pipeline.
type LLMClient interface {
	Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, dedup.Usage, error)
	Embed(ctx context.Context, model string, texts []string) ([][]float32, dedup.Usage, error)
}

// Store is the subset of the store used by the pipeline.
type Store interface {
	ClaimPendingExtraction(ctx context.Context, limit int) ([]store.JobPosting, error)
	MarkExtracted(ctx context.Context, id int64, metrics store.ExtractedMetrics, version int) error
	MarkExtractFailed(ctx context.Context, id int64, errMsg string, maxAttempts int) error
	FindDedupCandidates(ctx context.Context, title string, embedding []float32, companyNorm string, city *string, postedAt *time.Time, excludeSource string) ([]store.DedupCandidate, error)
	CreateCanonical(ctx context.Context, c store.CanonicalJob, embedding []float32) (int64, error)
	MergeIntoCanonical(ctx context.Context, canonicalID int64, source string, skills []string, lastSeen time.Time) error
	MarkDedupResult(ctx context.Context, postingID int64, canonicalID *int64, status string) error
	GetDedupDecision(ctx context.Context, postingID, canonicalID int64) (*store.DedupDecision, error)
	SaveDedupDecision(ctx context.Context, d store.DedupDecision) error
	TokensUsedToday(ctx context.Context) (int64, error)
	RecordLLMUsage(ctx context.Context, purpose, model string, promptTokens, completionTokens int64) error
}

// Pipeline drives extract → validate → embed → dedup for pending postings.
type Pipeline struct {
	store        Store
	llm          LLMClient
	extractModel string
	embedModel   string
	dailyBudget  int64
	usdToVND     int64
	workerN      int
	version      int
	logger       *slog.Logger
}

// New builds a Pipeline. A nil logger defaults to slog.Default.
func New(store Store, llm LLMClient, extractModel, embedModel string, dailyBudget, usdToVND int64) *Pipeline {
	if store == nil || llm == nil {
		panic("pipeline: store and llm are required")
	}
	workerN := defaultWorkerN
	if workerN < 1 {
		workerN = 1
	}
	return &Pipeline{
		store:        store,
		llm:          llm,
		extractModel: extractModel,
		embedModel:   embedModel,
		dailyBudget:  dailyBudget,
		usdToVND:     usdToVND,
		workerN:      workerN,
		version:      1,
		logger:       slog.Default(),
	}
}

// WithLogger sets a custom logger.
func (p *Pipeline) WithLogger(l *slog.Logger) *Pipeline {
	p.logger = l
	return p
}

// Run processes all pending extractions in batches until none remain or ctx is
// cancelled. Worker pool size is N (default 4). Per-item errors are isolated.
func (p *Pipeline) Run(ctx context.Context) error {
	sem := make(chan struct{}, p.workerN)
	var wg sync.WaitGroup

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Budget check before claiming any new extractions for this round.
		used, err := p.store.TokensUsedToday(ctx)
		if err != nil {
			return fmt.Errorf("tokens used today: %w", err)
		}
		if used >= p.dailyBudget {
			p.logger.Warn("daily LLM budget exceeded; stopping extraction for the day",
				"used", used, "budget", p.dailyBudget)
			break
		}
		batch, err := p.store.ClaimPendingExtraction(ctx, defaultBatch)
		if err != nil {
			return fmt.Errorf("claim pending extraction: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		for _, posting := range batch {
			wg.Add(1)
			go func(j store.JobPosting) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if err := p.processItem(ctx, j); err != nil {
					p.logger.Error("process item failed", "posting_id", j.ID, "error", err)
				}
			}(posting)
		}
	}

	wg.Wait()
	return ctx.Err()
}

// processItem handles one posting: extract → validate → embed → dedup.
func (p *Pipeline) processItem(ctx context.Context, j store.JobPosting) error {
	// --- Extract (LLM_MODEL_EXTRACT) ---
	system, err := readPrompt("extract_jd.txt")
	if err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("prompt load: %v", err))
	}
	content, usage, err := p.llm.Chat(ctx, p.extractModel, system, j.RawTitle+"\n\n"+postingBody(j), true)
	if err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("extract llm: %v", err))
	}
	if err := p.store.RecordLLMUsage(ctx, "extract", p.extractModel, usage.PromptTokens, usage.CompletionTokens); err != nil {
		return fmt.Errorf("record extract usage: %w", err)
	}

	var metrics store.ExtractedMetrics
	if err := json.Unmarshal([]byte(trimJSONFence(content)), &metrics); err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("invalid extract JSON: %v", err))
	}

	// --- Validate ---
	if err := validateMetricsPtr(&metrics); err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("validation: %v", err))
	}

	// Salary normalization → VND monthly.
	minVND, maxVND, err := ToMonthlyVND(float64Ptr(metrics.SalaryMin), float64Ptr(metrics.SalaryMax),
		strPtrDeref(metrics.SalaryCurrency), "month", p.usdToVND)
	if err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("salary normalize: %v", err))
	}
	metrics.SalaryMinVND = minVND
	metrics.SalaryMaxVND = maxVND

	// Budget check before the embed LLM call.
	used, err := p.store.TokensUsedToday(ctx)
	if err != nil {
		return fmt.Errorf("tokens used today: %w", err)
	}
	if used >= p.dailyBudget {
		p.logger.Warn("daily LLM budget exceeded before embed; leaving extraction pending",
			"posting_id", j.ID)
		return nil
	}

	// --- Embed (EMBEDDING_MODEL) ---
	vecText := strings.Join([]string{
		j.RawTitle,
		strPtrDeref(metrics.Role), strPtrDeref(metrics.Level),
		strings.Join(metrics.Skills, " "), strPtrDeref(metrics.Summary),
	}, " ")
	vecs, usage, err := p.llm.Embed(ctx, p.embedModel, []string{vecText})
	if err != nil {
		return p.fail(ctx, j.ID, fmt.Sprintf("embed llm: %v", err))
	}
	if err := p.store.RecordLLMUsage(ctx, "embed", p.embedModel, usage.PromptTokens, usage.CompletionTokens); err != nil {
		return fmt.Errorf("record embed usage: %w", err)
	}
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return p.fail(ctx, j.ID, "empty embedding")
	}

	// --- Mark extracted ---
	if err := p.store.MarkExtracted(ctx, j.ID, metrics, p.version); err != nil {
		return fmt.Errorf("mark extracted: %w", err)
	}
	j.ExtractedMetrics = &metrics

	// --- Dedup (Tier 2 + Tier 3) ---
	return p.dedupItem(ctx, j, orEmpty(j.CompanyNorm), j.City, j.PostedAt, vecs[0], metrics.Skills)
}

func (p *Pipeline) dedupItem(ctx context.Context, j store.JobPosting, companyNorm string, city *string, postedAt *time.Time, embedding []float32, skills []string) error {
	candidates, err := p.store.FindDedupCandidates(ctx, j.RawTitle, embedding, companyNorm, city, postedAt, j.Source)
	if err != nil {
		return fmt.Errorf("find dedup candidates: %w", err)
	}

	action, targetID, reason := dedup.Decide(candidates)
	p.logger.Info("dedup decide", "posting_id", j.ID, "action", action, "target", targetID, "reason", reason)

	switch action {
	case dedup.ActionCreateNew:
		canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
		if err != nil {
			return fmt.Errorf("create canonical: %w", err)
		}
		targetID = &canonicalID
		if err := p.store.MarkDedupResult(ctx, j.ID, targetID, "canonical_created"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
	case dedup.ActionAutoMerge:
		if err := p.store.MergeIntoCanonical(ctx, *targetID, j.Source, skills, j.LastSeenAt); err != nil {
			return fmt.Errorf("merge canonical: %w", err)
		}
		if err := p.store.MarkDedupResult(ctx, j.ID, targetID, "linked"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
	case dedup.ActionTier3:
		return p.tier3(ctx, j, candidates, embedding, skills)
	}
	return nil
}

func (p *Pipeline) tier3(ctx context.Context, j store.JobPosting, candidates []store.DedupCandidate, embedding []float32, skills []string) error {
	if len(candidates) == 0 {
		canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
		if err != nil {
			return fmt.Errorf("create canonical: %w", err)
		}
		if err := p.store.MarkDedupResult(ctx, j.ID, &canonicalID, "canonical_created"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
		return nil
	}

	dedup.SortCandidates(candidates)
	cand := candidates[0]

	// Cache lookup first.
	cached, err := p.store.GetDedupDecision(ctx, j.ID, cand.CanonicalJobID)
	var verdict string
	var confidence float64
	var reason string
	if err == nil && cached != nil {
		verdict = cached.Verdict
		confidence = float64(cached.Confidence)
		reason = orEmpty(cached.Reason)
		p.logger.Info("tier3 cache hit", "posting_id", j.ID, "verdict", verdict)
	} else {
		dp := dedup.Posting{
			ID:      j.ID,
			Title:   j.RawTitle,
			Company: orEmpty(j.CompanyRaw),
			City:    orEmpty(j.City),
			Body:    string(j.RawPayload),
		}
		dc := dedup.CanonicalJob{
			ID:      cand.CanonicalJobID,
			Title:   cand.Title,
			Company: cand.CompanyRaw,
			City:    "",
			Summary: orEmpty(cand.Summary),
		}
		verdict, confidence, reason = dedup.RunTier3(ctx, dp, dc, float64(cand.TitleSim), float64(cand.VecSim), p.llm)
		if err := p.store.SaveDedupDecision(ctx, store.DedupDecision{
			JobPostingID:         j.ID,
			CandidateCanonicalID: cand.CanonicalJobID,
			TitleSimilarity:      cand.TitleSim,
			VectorSimilarity:     &cand.VecSim,
			Verdict:              verdict,
			Confidence:           float32(confidence),
			Model:                p.extractModel,
			Reason:               &reason,
		}); err != nil {
			return fmt.Errorf("save dedup decision: %w", err)
		}
	}

	if dedup.ShouldMerge(verdict, confidence) {
		if err := p.store.MergeIntoCanonical(ctx, cand.CanonicalJobID, j.Source, skills, j.LastSeenAt); err != nil {
			return fmt.Errorf("merge canonical: %w", err)
		}
		if err := p.store.MarkDedupResult(ctx, j.ID, &cand.CanonicalJobID, "linked"); err != nil {
			return fmt.Errorf("mark dedup result: %w", err)
		}
		return nil
	}

	// Not a duplicate → create new canonical.
	canonicalID, err := p.createCanonical(ctx, j, embedding, skills)
	if err != nil {
		return fmt.Errorf("create canonical: %w", err)
	}
	if err := p.store.MarkDedupResult(ctx, j.ID, &canonicalID, "canonical_created"); err != nil {
		return fmt.Errorf("mark dedup result: %w", err)
	}
	return nil
}

func (p *Pipeline) createCanonical(ctx context.Context, j store.JobPosting, embedding []float32, skills []string) (int64, error) {
	m := j.ExtractedMetrics
	c := store.CanonicalJob{
		Title:             j.RawTitle,
		CompanyRaw:        orEmpty(j.CompanyRaw),
		CompanyNorm:       orEmpty(j.CompanyNorm),
		Role:              m.Role,
		Level:             m.Level,
		Skills:            skills,
		SalaryMin:         m.SalaryMin,
		SalaryMax:         m.SalaryMax,
		SalaryCurrency:    m.SalaryCurrency,
		SalaryNegotiable:  m.SalaryNegotiable,
		SalaryMinVND:      m.SalaryMinVND,
		SalaryMaxVND:      m.SalaryMaxVND,
		City:              m.City,
		District:          m.District,
		WorkMode:          m.WorkMode,
		ExpYearsMin:       m.ExpYearsMin,
		ExpYearsMax:       m.ExpYearsMax,
		LanguageReq:       m.LanguageReq,
		Domain:            m.Domain,
		Summary:           m.Summary,
		Sources:           []string{j.Source},
		PostedAt:          j.PostedAt,
		ExtractionVersion: p.version,
	}
	return p.store.CreateCanonical(ctx, c, embedding)
}

func (p *Pipeline) fail(ctx context.Context, id int64, msg string) error {
	if err := p.store.MarkExtractFailed(ctx, id, msg, maxAttempts); err != nil {
		return fmt.Errorf("mark extract failed: %w", err)
	}
	return nil
}

func postingBody(j store.JobPosting) string {
	if len(j.RawPayload) > 0 {
		return string(j.RawPayload)
	}
	return j.RawTitle
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func strPtrDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func float64Ptr(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

// trimJSONFence strips leading ```json / ``` fences and trailing ``` from an
// LLM JSON response so it can be unmarshalled safely. Pure helper.
func trimJSONFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

var _ = time.Second

func readPrompt(name string) (string, error) {
	b, err := prompts.FS.ReadFile(name)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func validateMetricsPtr(m *store.ExtractedMetrics) error {
	mm := map[string]any{}
	if m.WorkMode != nil {
		mm["work_mode"] = *m.WorkMode
	}
	if m.SalaryCurrency != nil {
		mm["salary_currency"] = *m.SalaryCurrency
	}
	if m.SalaryMin != nil {
		mm["salary_min"] = *m.SalaryMin
	}
	if m.SalaryMax != nil {
		mm["salary_max"] = *m.SalaryMax
	}
	return ValidateMetrics(mm)
}
