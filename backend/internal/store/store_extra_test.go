package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func sptr(s string) *string { return &s }

func tptr(t time.Time) *time.Time { return &t }

func int64ptr(v int64) *int64 { return &v }

// resetUsageAndRuns clears the tables testDB does not truncate.
func resetUsageAndRuns(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.pool.Exec(context.Background(), "TRUNCATE crawl_runs, llm_usage RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate extras: %v", err)
	}
}

func TestStorePingAndWithTx(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	if err := st.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}

	if err := st.WithTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO canonical_jobs (title, company_raw, company_norm) VALUES ('t','c','c')")
		return err
	}); err != nil {
		t.Fatalf("withtx commit: %v", err)
	}

	wantErr := errors.New("boom")
	if err := st.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO canonical_jobs (title, company_raw, company_norm) VALUES ('t2','c','c')"); err != nil {
			return err
		}
		return wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("withtx rollback err = %v, want %v", err, wantErr)
	}
	var n int
	if err := st.pool.QueryRow(ctx, "SELECT COUNT(*) FROM canonical_jobs WHERE title='t2'").Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("rollback leaked %d rows", n)
	}
}

func TestCrawlRunsAndSources(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()
	resetUsageAndRuns(t, st)

	id, err := st.StartCrawlRun(ctx, "itviec")
	if err != nil || id <= 0 {
		t.Fatalf("start: id=%d err=%v", id, err)
	}
	sum := "boom"
	if err := st.FinishCrawlRun(ctx, id, "partial", 10, 3, 2, 1, 4, &sum); err != nil {
		t.Fatalf("finish: %v", err)
	}

	runs, err := st.ListCrawlRuns(ctx, 0) // exercises default limit branch
	if err != nil || len(runs) == 0 {
		t.Fatalf("list runs: %d %v", len(runs), err)
	}
	found := false
	for _, r := range runs {
		if r.ID != id {
			continue
		}
		found = true
		if r.Status != "partial" || r.FetchedCount != 10 || r.NewCount != 3 || r.UpdatedCount != 2 || r.SkippedCount != 1 || r.FailedCount != 4 {
			t.Fatalf("run counters wrong: %+v", r)
		}
		if r.ErrorSummary == nil || *r.ErrorSummary != "boom" {
			t.Fatalf("error summary wrong: %v", r.ErrorSummary)
		}
		if r.FinishedAt == nil {
			t.Fatal("finished_at nil")
		}
	}
	if !found {
		t.Fatal("created run not in list")
	}

	id2, _ := st.StartCrawlRun(ctx, "topdev")
	if err := st.FinishCrawlRun(ctx, id2, "success", 0, 0, 0, 0, 0, nil); err != nil {
		t.Fatalf("finish nil summary: %v", err)
	}

	srcs, err := st.ListSources(ctx)
	if err != nil || len(srcs) < 3 {
		t.Fatalf("list sources: %d %v", len(srcs), err)
	}
	if err := st.SetSourceEnabled(ctx, "topdev", false); err != nil {
		t.Fatalf("set enabled: %v", err)
	}
	srcs, err = st.ListSources(ctx)
	if err != nil {
		t.Fatalf("list sources after toggle: %v", err)
	}
	for _, s := range srcs {
		if s.Source == "topdev" && s.Enabled {
			t.Fatal("topdev should be disabled")
		}
	}
	_ = st.SetSourceEnabled(ctx, "topdev", true)
}

func TestLLMUsageAndPipelineStatus(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()
	resetUsageAndRuns(t, st)

	if got, err := st.TokensUsedToday(ctx); err != nil || got != 0 {
		t.Fatalf("initial tokens: %d %v", got, err)
	}
	if err := st.RecordLLMUsage(ctx, "extract", "m", 10, 5); err != nil {
		t.Fatalf("record 1: %v", err)
	}
	if err := st.RecordLLMUsage(ctx, "extract", "m", 3, 2); err != nil { // upsert same bucket
		t.Fatalf("record 2: %v", err)
	}
	if err := st.RecordLLMUsage(ctx, "match", "m2", 1, 1); err != nil {
		t.Fatalf("record 3: %v", err)
	}
	if got, err := st.TokensUsedToday(ctx); err != nil || got != 22 {
		t.Fatalf("tokens: %d %v want 22", got, err)
	}
	pst, err := st.GetPipelineStatus(ctx, 1000)
	if err != nil {
		t.Fatalf("pipeline status: %v", err)
	}
	if pst.DailyTokensUsed != 22 || pst.DailyTokenBudget != 1000 {
		t.Fatalf("status tokens: used=%d budget=%d", pst.DailyTokensUsed, pst.DailyTokenBudget)
	}
	if len(pst.LLMUsage) != 2 {
		t.Fatalf("llm usage rows: %d", len(pst.LLMUsage))
	}
}

func TestExtractionLifecycle(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	id, _, _, err := st.UpsertPosting(ctx, JobPosting{Source: "s", SourceJobID: "e1", URL: "u", URLNorm: "u", ContentHash: "h1", RawTitle: "t"})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := st.MarkExtracted(ctx, id, ExtractedMetrics{Role: sptr("backend"), Skills: []string{"go"}}, 2); err != nil {
		t.Fatalf("mark extracted: %v", err)
	}
	pst, err := st.GetPipelineStatus(ctx, 0)
	if err != nil || pst.Done < 1 {
		t.Fatalf("status done: %+v %v", pst, err)
	}

	cid, err := st.CreateCanonical(ctx, CanonicalJob{
		Title: "T", CompanyRaw: "C", CompanyNorm: "c",
		Skills: []string{}, Sources: []string{}, LanguageReq: []string{},
		PostedAt: tptr(time.Now()), ExtractionVersion: 1,
	}, vec1536(0.1))
	if err != nil {
		t.Fatalf("create canonical: %v", err)
	}
	if err := st.MarkDedupResult(ctx, id, &cid, "linked"); err != nil {
		t.Fatalf("mark dedup: %v", err)
	}
	got, err := st.ClaimPendingExtraction(ctx, 0) // limit<1 -> returns none, exercises scan
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("claim(0) returned %d postings, want 0", len(got))
	}

	if err := st.MarkExtractFailed(ctx, id, "boom", 1); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	if n, err := st.ResetForReprocess(ctx, nil); err != nil || n < 1 {
		t.Fatalf("reset nil: %d %v", n, err)
	}
	if err := st.MarkExtractFailed(ctx, id, "boom2", 1); err != nil {
		t.Fatalf("mark failed2: %v", err)
	}
	since := time.Now().Add(-time.Hour)
	if n, err := st.ResetForReprocess(ctx, &since); err != nil || n < 1 {
		t.Fatalf("reset since: %d %v", n, err)
	}
}

func TestDedupDecisionCache(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	pid, _, _, err := st.UpsertPosting(ctx, JobPosting{Source: "s", SourceJobID: "d1", URL: "u", URLNorm: "u", ContentHash: "h", RawTitle: "t"})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	cid, err := st.CreateCanonical(ctx, CanonicalJob{
		Title: "Go Dev", CompanyRaw: "C", CompanyNorm: "c",
		Skills: []string{}, Sources: []string{}, LanguageReq: []string{},
		PostedAt: tptr(time.Now()), ExtractionVersion: 1,
	}, vec1536(0.1))
	if err != nil {
		t.Fatalf("create canonical: %v", err)
	}

	if got, err := st.GetDedupDecision(ctx, pid, cid); err != nil || got != nil {
		t.Fatalf("expected cache miss (nil, nil), got (%+v, %v)", got, err)
	}
	vec := float32(0.75)
	d := DedupDecision{
		JobPostingID: pid, CandidateCanonicalID: cid, TitleSimilarity: 0.9,
		VectorSimilarity: &vec, Verdict: "duplicate", Confidence: 0.8, Model: "m", CreatedAt: time.Now(),
	}
	if err := st.SaveDedupDecision(ctx, d); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := st.GetDedupDecision(ctx, pid, cid)
	if err != nil {
		t.Fatalf("cache hit: %v", err)
	}
	if got.Verdict != "duplicate" || got.Model != "m" {
		t.Fatalf("got %+v", got)
	}
	d.Verdict = "distinct"
	if err := st.SaveDedupDecision(ctx, d); err != nil {
		t.Fatalf("re-save: %v", err)
	}
	got, err = st.GetDedupDecision(ctx, pid, cid)
	if err != nil {
		t.Fatalf("cache hit after update: %v", err)
	}
	if got.Verdict != "distinct" {
		t.Fatalf("upsert verdict = %s", got.Verdict)
	}
}

func TestCanonicalCRUDAndQueries(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	now := time.Now()
	posted := now.Add(-48 * time.Hour)
	e := vec1536(0.1, 0.2, 0.3)

	mk := func(title, company, role, level, city, wm string, salMin, salMax int64, skills, sources []string) int64 {
		id, err := st.CreateCanonical(ctx, CanonicalJob{
			Title: title, CompanyRaw: company, CompanyNorm: company,
			Role: sptr(role), Level: sptr(level), City: sptr(city), WorkMode: sptr(wm),
			Skills: skills, Sources: sources, LanguageReq: []string{"vi"},
			SalaryMinVND: &salMin, SalaryMaxVND: &salMax,
			PostedAt: &posted, ExtractionVersion: 1,
		}, e)
		if err != nil {
			t.Fatalf("create %s: %v", title, err)
		}
		return id
	}

	id1 := mk("Senior Go Developer", "TechCorp", "backend", "senior", "Hanoi", "onsite", 20_000_000, 30_000_000, []string{"go", "sql"}, []string{"itviec"})
	mk("Frontend React Dev", "WebCo", "frontend", "mid", "HCMC", "remote", 15_000_000, 25_000_000, []string{"react"}, []string{"vietnamworks"})
	mk("Data Engineer", "DataCo", "data", "junior", "Hanoi", "hybrid", 10_000_000, 18_000_000, []string{"python", "sql"}, []string{"topdev"})

	det, links, err := st.GetJobDetail(ctx, id1)
	if err != nil || det.Title != "Senior Go Developer" {
		t.Fatalf("detail: %+v %v", det, err)
	}
	if len(links) != 0 {
		t.Fatalf("expected no links, got %d", len(links))
	}

	_, _, _, err = st.UpsertPosting(ctx, JobPosting{
		Source: "itviec", SourceJobID: "j1", URL: "http://itviec.com/j1", URLNorm: "u1",
		ContentHash: "hh", RawTitle: "t",
	})
	if err != nil {
		t.Fatalf("link upsert: %v", err)
	}
	if _, err := st.pool.Exec(ctx, "UPDATE job_postings SET canonical_job_id = $1 WHERE source = 'itviec' AND source_job_id = 'j1'", id1); err != nil {
		t.Fatalf("link update: %v", err)
	}
	_, links, err = st.GetJobDetail(ctx, id1)
	if err != nil || len(links) != 1 || links[0].Source != "itviec" {
		t.Fatalf("links after: %+v %v", links, err)
	}

	if err := st.MergeIntoCanonical(ctx, id1, "topdev", []string{"docker"}, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("merge: %v", err)
	}
	det, _, err = st.GetJobDetail(ctx, id1)
	if err != nil {
		t.Fatalf("detail after merge: %v", err)
	}
	if len(det.Sources) != 2 || len(det.Skills) != 3 {
		t.Fatalf("merge arrays: sources=%v skills=%v", det.Sources, det.Skills)
	}

	jobs, total, err := st.ListJobs(ctx, JobFilter{})
	if err != nil || total < 3 || len(jobs) < 3 {
		t.Fatalf("list all: n=%d total=%d %v", len(jobs), total, err)
	}
	cases := []JobFilter{
		{Query: "go"},
		{Role: "backend"},
		{Level: "mid"},
		{City: "Hanoi"},
		{WorkMode: "remote"},
		{Source: "vietnamworks"},
		{Skill: "sql"},
		{SalaryMinVND: int64ptr(25_000_000)},
		{PostedWithinDays: 7},
		{Sort: "posted_at_desc"},
		{Sort: "salary_desc"},
		{Page: 1, PageSize: 1},
		{Page: 2, PageSize: 1},
	}
	for i, f := range cases {
		if _, _, err := st.ListJobs(ctx, f); err != nil {
			t.Fatalf("list case %d %+v: %v", i, f, err)
		}
	}

	facets, err := st.GetFacets(ctx)
	if err != nil {
		t.Fatalf("facets: %v", err)
	}
	if len(facets.Cities) == 0 || len(facets.Roles) == 0 || len(facets.Skills) == 0 || len(facets.Sources) < 3 {
		t.Fatalf("facets incomplete: %+v", facets)
	}

	cands, err := st.MatchCandidates(ctx, e, CVMatchFilter{}, 10)
	if err != nil {
		t.Fatalf("match candidates: %v", err)
	}
	if len(cands) == 0 || cands[0].SourceLinks == nil {
		t.Fatalf("expected candidates with links: %+v", cands)
	}
	fCity, fWM, fRole, fLevel, fSrc := "Hanoi", "onsite", "backend", "senior", "itviec"
	if _, err := st.MatchCandidates(ctx, e, CVMatchFilter{City: &fCity, WorkMode: &fWM, Role: &fRole, Level: &fLevel, Source: &fSrc, MinSalary: int64ptr(1), PostedWithin: 30}, 0); err != nil {
		t.Fatalf("match filtered: %v", err)
	}
}

// TestCanonicalNullEmbedding is a regression test for scanning a NULL vector
// column into CanonicalJob.Embedding (previously failed via the pgx-pgvector codec).
func TestCanonicalNullEmbedding(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	var id int64
	if err := st.pool.QueryRow(ctx, `
INSERT INTO canonical_jobs (title, company_raw, company_norm)
VALUES ('Null Emb', 'C', 'c') RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("insert null-embedding canonical: %v", err)
	}

	det, _, err := st.GetJobDetail(ctx, id)
	if err != nil {
		t.Fatalf("GetJobDetail(null embedding): %v", err)
	}
	if det.Embedding != nil {
		t.Fatalf("embedding = %v, want nil", det.Embedding)
	}

	jobs, _, err := st.ListJobs(ctx, JobFilter{})
	if err != nil {
		t.Fatalf("ListJobs(null embedding): %v", err)
	}
	found := false
	for _, j := range jobs {
		if j.ID != id {
			continue
		}
		found = true
		if j.Embedding != nil {
			t.Fatalf("listed embedding = %v, want nil", j.Embedding)
		}
	}
	if !found {
		t.Fatalf("null-embedding job id=%d not found in ListJobs", id)
	}
}

func TestTrends(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()
	now := time.Now()
	posted := now.Add(-24 * time.Hour)

	mk := func(skills []string) {
		if _, err := st.CreateCanonical(ctx, CanonicalJob{
			Title: "T", CompanyRaw: "C", CompanyNorm: "c",
			Skills: skills, Sources: []string{}, LanguageReq: []string{},
			SalaryMinVND: int64ptr(10_000_000), SalaryMaxVND: int64ptr(20_000_000),
			PostedAt: &posted, ExtractionVersion: 1,
		}, vec1536(0.1)); err != nil {
			t.Fatalf("mk: %v", err)
		}
	}
	mk([]string{"go", "sql"})
	mk([]string{"go"})

	if _, err := st.GetTrendsSummary(ctx, "bogus"); err == nil {
		t.Fatal("expected invalid period error")
	}
	if _, err := st.GetTrendsSummary(ctx, "month"); err != nil {
		t.Fatalf("summary: %v", err)
	}
	if _, err := st.GetTopSkills(ctx, "bogus", 0, "", ""); err == nil {
		t.Fatal("expected invalid period error")
	}
	if _, err := st.GetTopSkills(ctx, "month", 0, "backend", "senior"); err != nil {
		t.Fatalf("top skills: %v", err)
	}
	if _, err := st.GetTrendsSeries(ctx, "bogus", now); err == nil {
		t.Fatal("expected invalid period error")
	}
	if _, err := st.GetTrendsSeries(ctx, "month", now.Add(-48*time.Hour)); err != nil {
		t.Fatalf("series: %v", err)
	}
}
