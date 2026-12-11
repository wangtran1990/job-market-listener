package store

import (
	"context"
	"os"
	"testing"
	"time"
)

func testDB(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("JML_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("JML_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// Isolate each test from leftover rows in the shared dev DB.
	if _, err := st.pool.Exec(ctx, "TRUNCATE job_postings, canonical_jobs RESTART IDENTITY CASCADE"); err != nil {
		st.Close()
		t.Fatalf("truncate: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

func TestTier1UpsertHashSkipAndReset(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	p := JobPosting{Source: "x", SourceJobID: "1", URL: "u", URLNorm: "u", ContentHash: "hashA", RawTitle: "t"}
	id, isNew, changed, err := st.UpsertPosting(ctx, p)
	if err != nil || !isNew || !changed || id <= 0 {
		t.Fatalf("first upsert: id=%d isNew=%v changed=%v err=%v", id, isNew, changed, err)
	}

	// Same content_hash -> skip (not changed), preserve metrics.
	id2, isNew2, changed2, err := st.UpsertPosting(ctx, p)
	if err != nil || changed2 || isNew2 || id2 != id {
		t.Fatalf("second upsert: id=%d isNew=%v changed=%v err=%v", id2, isNew2, changed2, err)
	}

	// Different hash -> reset pending.
	p.ContentHash = "hashB"
	_, isNew3, changed3, err := st.UpsertPosting(ctx, p)
	if err != nil || !changed3 || isNew3 {
		t.Fatalf("hash change upsert: isNew=%v changed=%v err=%v", isNew3, changed3, err)
	}
}

func TestSkipLockedAndRetryDead(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	// Seed a pending posting.
	_, _, _, err := st.UpsertPosting(ctx, JobPosting{Source: "s", SourceJobID: "sk1", URL: "u", URLNorm: "u", ContentHash: "h", RawTitle: "t"})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	got, err := st.ClaimPendingExtraction(ctx, 5)
	if err != nil || len(got) != 1 {
		t.Fatalf("claim: %d %v", len(got), err)
	}
	id := got[0].ID

	// Second claim should skip locked -> empty.
	got2, err := st.ClaimPendingExtraction(ctx, 5)
	if err != nil || len(got2) != 0 {
		t.Fatalf("second claim: %d %v", len(got2), err)
	}

	// Mark failed to dead, then retry.
	if err := st.MarkExtractFailed(ctx, id, "boom", 1); err != nil {
		t.Fatalf("mark failed: %v", err)
	}

	// Also seed a posting with extraction_status='done' and dedup_status='failed'.
	id2, _, _, err := st.UpsertPosting(ctx, JobPosting{Source: "s", SourceJobID: "sk2", URL: "u2", URLNorm: "u2", ContentHash: "h2", RawTitle: "t2"})
	if err != nil {
		t.Fatalf("seed 2: %v", err)
	}
	if err := st.MarkExtracted(ctx, id2, ExtractedMetrics{Skills: []string{"go"}}, 1); err != nil {
		t.Fatalf("mark extracted 2: %v", err)
	}
	if err := st.MarkDedupResult(ctx, id2, nil, "failed"); err != nil {
		t.Fatalf("mark dedup failed 2: %v", err)
	}

	n, err := st.RetryDead(ctx)
	if err != nil || n != 2 {
		t.Fatalf("retry dead: %d %v, want 2", n, err)
	}
}

func TestFindDedupCandidates(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	emb := vec1536(0.1, 0.2, 0.3)
	_, err := st.CreateCanonical(ctx, CanonicalJob{
		Title:             "Golang Developer",
		CompanyRaw:        "Công ty A",
		CompanyNorm:       "cong ty a",
		Skills:            []string{"go"},
		LanguageReq:       []string{"vi"},
		Sources:           []string{},
		PostedAt:          timePtr(time.Now()),
		ExtractionVersion: 1,
	}, emb)
	if err != nil {
		t.Fatalf("create canonical: %v", err)
	}

	cands, err := st.FindDedupCandidates(ctx, "Golang Dev", emb, "cong ty a", nil, nil, "")
	if err != nil {
		t.Fatalf("find candidates: %v", err)
	}
	if len(cands) == 0 {
		t.Fatal("expected candidates")
	}
}

func TestAdvisoryLock(t *testing.T) {
	st := testDB(t)
	ctx := context.Background()

	a, err := st.TryAdvisoryLock(ctx, 12345)
	if err != nil {
		t.Fatalf("try lock: %v", err)
	}
	if a == nil {
		t.Fatal("expected lock acquired")
	}

	// Second try on same key should fail (held).
	b, err := st.TryAdvisoryLock(ctx, 12345)
	if err != nil {
		t.Fatalf("try lock second: %v", err)
	}
	if b != nil {
		_ = b.Unlock(ctx)
		t.Fatal("expected second lock not acquired")
	}

	if err := a.Unlock(ctx); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	// Idempotent second unlock should also succeed.
	if err := a.Unlock(ctx); err != nil {
		t.Fatalf("second unlock: %v", err)
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// vec1536 builds a 1536-dim []float32 matching canonical_jobs.embedding vector(1536).
func vec1536(vals ...float32) []float32 {
	v := make([]float32, 1536)
	for i, x := range vals {
		if i < len(v) {
			v[i] = x
		}
	}
	return v
}
