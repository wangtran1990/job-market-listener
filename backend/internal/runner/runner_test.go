package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"job-market-listener/backend/internal/crawler"
	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

type stubSource struct {
	name  string
	crawl func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error
}

func (s stubSource) Name() string { return s.name }
func (s stubSource) Crawl(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
	return s.crawl(ctx, emit)
}

type testLock struct {
	mu   sync.Mutex
	held bool
}

func (l *testLock) tryLock(ctx context.Context, key int64) (func(context.Context) error, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		return nil, false, nil
	}
	l.held = true
	return func(context.Context) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.held = false
		return nil
	}, true, nil
}

func (l *testLock) isHeld() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

func TestCrawlRunnerStartBeforeCrawlAndFinishDefer(t *testing.T) {
	lock := &testLock{}
	var mu sync.Mutex
	var events []string
	var nextRunID atomic.Int64
	var sawRunID int64
	var finishedStatus string
	var drainCalls int32

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.tryLockFn = lock.tryLock
	r.listSrcFn = func(ctx context.Context) ([]store.SourceConfig, error) {
		return []store.SourceConfig{
			{Source: "itviec", Enabled: true},
			{Source: "topdev", Enabled: false},
		}, nil
	}
	r.startRunFn = func(ctx context.Context, source string) (int64, error) {
		id := nextRunID.Add(1)
		mu.Lock()
		events = append(events, "start:"+source)
		mu.Unlock()
		return id, nil
	}
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		mu.Lock()
		events = append(events, "finish:"+status)
		finishedStatus = status
		mu.Unlock()
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) {
		mu.Lock()
		events = append(events, "upsert:"+p.Source)
		if p.LastCrawlRunID != nil {
			sawRunID = *p.LastCrawlRunID
		}
		mu.Unlock()
		return 10, true, true, nil
	}
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				_, err := emit(crawler.RawJob{Source: name, SourceJobID: "1", Title: "Go Dev", URL: "https://example.com/1", Body: "Go"})
				return err
			},
		}
	}
	r.drainFn = func(ctx context.Context) error {
		atomic.AddInt32(&drainCalls, 1)
		return nil
	}

	if err := r.Run(context.Background(), nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if lock.isHeld() {
		t.Error("lock must be released after Run")
	}
	if sawRunID != 1 {
		t.Errorf("LastCrawlRunID on upsert = %d, want 1", sawRunID)
	}
	if finishedStatus != "success" {
		t.Errorf("finishedStatus = %q, want success", finishedStatus)
	}
	if atomic.LoadInt32(&drainCalls) != 1 {
		t.Errorf("drainCalls = %d, want 1", drainCalls)
	}
	// Verify ordering: start -> upsert -> finish.
	wantOrder := []string{"start:itviec", "upsert:itviec", "finish:success"}
	if len(events) != len(wantOrder) {
		t.Fatalf("events = %v, want %v", events, wantOrder)
	}
	for i := range wantOrder {
		if events[i] != wantOrder[i] {
			t.Errorf("events[%d] = %q, want %q (all=%v)", i, events[i], wantOrder[i], events)
		}
	}
}

func TestCrawlRunnerTriggerAsyncConcurrencyAndLock(t *testing.T) {
	lock := &testLock{}
	started := make(chan struct{})
	release := make(chan struct{})

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 1, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) { return 1, true, true, nil }
	r.drainFn = func(ctx context.Context) error { return nil }
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				close(started)
				<-release
				return nil
			},
		}
	}

	// First async trigger succeeds immediately while crawl runs in background.
	srcs, err := r.TriggerAsync(context.Background(), []string{"itviec"})
	if err != nil {
		t.Fatalf("TriggerAsync 1: %v", err)
	}
	if len(srcs) != 1 || srcs[0] != "itviec" {
		t.Fatalf("srcs = %v", srcs)
	}

	<-started

	// Concurrent TriggerAsync calls while first is active must all get ErrLocked without race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.TriggerAsync(context.Background(), []string{"itviec"})
			if !errors.Is(err, scheduler.ErrLocked) {
				t.Errorf("concurrent TriggerAsync err = %v, want ErrLocked", err)
			}
		}()
	}
	wg.Wait()

	close(release)
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if lock.isHeld() {
		t.Error("lock still held after Close")
	}

	// TriggerAsync after Close must fail cleanly.
	if _, err := r.TriggerAsync(context.Background(), []string{"itviec"}); err == nil {
		t.Error("expected error after Close")
	}
}

func TestCrawlRunnerFinishRunOnCancel(t *testing.T) {
	lock := &testLock{}
	var finished atomic.Bool

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 7, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		if ctx.Err() != nil {
			t.Errorf("finishRun received cancelled ctx: %v", ctx.Err())
		}
		finished.Store(true)
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) { return 1, true, true, nil }
	r.drainFn = func(ctx context.Context) error { return nil }
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = r.Run(ctx, []string{"itviec"})

	if !finished.Load() {
		t.Fatal("FinishCrawlRun was not called when crawl context was cancelled")
	}
}

func TestCrawlRunnerSnapshotTelemetry(t *testing.T) {
	lock := &testLock{}
	crawlStarted := make(chan struct{}, 2)
	releaseCrawl := make(chan struct{})
	drainStarted := make(chan struct{})
	releaseDrain := make(chan struct{})

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 1, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) { return 1, true, true, nil }
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				crawlStarted <- struct{}{}
				<-releaseCrawl
				return nil
			},
		}
	}
	r.drainFn = func(ctx context.Context) error {
		close(drainStarted)
		<-releaseDrain
		return nil
	}

	initSnap := r.Snapshot()
	if initSnap.Active || initSnap.Stage != "idle" || initSnap.ActiveSources == nil {
		t.Fatalf("unexpected initial snapshot: %+v", initSnap)
	}

	if _, err := r.TriggerAsync(context.Background(), []string{"vietnamworks", "itviec"}); err != nil {
		t.Fatalf("TriggerAsync: %v", err)
	}

	<-crawlStarted
	<-crawlStarted

	// Wait briefly for both sources to be registered in activeSources.
	var crawlSnap CrawlSnapshot
	for i := 0; i < 50; i++ {
		crawlSnap = r.Snapshot()
		if crawlSnap.Active && len(crawlSnap.ActiveSources) == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !crawlSnap.Active || crawlSnap.Stage != "crawling" || crawlSnap.TotalSources != 2 ||
		len(crawlSnap.ActiveSources) != 2 || crawlSnap.ActiveSources[0] != "itviec" || crawlSnap.ActiveSources[1] != "vietnamworks" {
		t.Fatalf("unexpected crawling snapshot: %+v", crawlSnap)
	}

	close(releaseCrawl)
	<-drainStarted

	drainSnap := r.Snapshot()
	if !drainSnap.Active || drainSnap.Stage != "draining_pipeline" || drainSnap.CompletedSources != 2 || len(drainSnap.ActiveSources) != 0 {
		t.Fatalf("unexpected draining snapshot: %+v", drainSnap)
	}

	close(releaseDrain)
	r.Wait()

	finalSnap := r.Snapshot()
	if finalSnap.Active || finalSnap.Stage != "idle" || finalSnap.LastFinishedAt == nil || finalSnap.CompletedSources != 2 {
		t.Fatalf("unexpected final snapshot: %+v", finalSnap)
	}
}

func TestCrawlRunnerZeroJobsMarkedPartialAndWarned(t *testing.T) {
	lock := &testLock{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var gotStatus string
	var gotSummary *string

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, logger)
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 11, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		gotStatus = status
		gotSummary = errSummary
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) { return 1, true, true, nil }
	r.drainFn = func(ctx context.Context) error { return nil }
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				return nil
			},
		}
	}

	if err := r.Run(context.Background(), []string{"topdev"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotStatus != "partial" {
		t.Fatalf("status = %q, want partial", gotStatus)
	}
	if gotSummary == nil || *gotSummary != zeroJobsErrorSummary {
		t.Fatalf("error_summary = %v, want %q", gotSummary, zeroJobsErrorSummary)
	}
	out := logBuf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "source crawl returned 0 jobs") {
		t.Errorf("expected WARN log for 0 jobs, got:\n%s", out)
	}
	if !strings.Contains(out, "source crawl complete") || !strings.Contains(out, "error=") {
		t.Errorf("expected error attribute in source crawl complete log, got:\n%s", out)
	}
}

func TestCrawlRunnerLogsErrorOnFailure(t *testing.T) {
	lock := &testLock{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var gotStatus string
	var gotSummary *string

	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, logger)
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 12, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		gotStatus = status
		gotSummary = errSummary
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) { return 1, true, true, nil }
	r.drainFn = func(ctx context.Context) error { return nil }
	r.buildSrcFn = func(name string, f *crawler.Fetcher) crawler.Source {
		return stubSource{
			name: name,
			crawl: func(ctx context.Context, emit func(crawler.RawJob) (bool, error)) error {
				return errors.New("fetch https://itviec.com/it-jobs?page=1: HTTP 403")
			},
		}
	}

	if err := r.Run(context.Background(), []string{"itviec"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gotStatus != "failed" {
		t.Fatalf("status = %q, want failed", gotStatus)
	}
	if gotSummary == nil || !strings.Contains(*gotSummary, "HTTP 403") {
		t.Fatalf("error_summary = %v, want HTTP 403", gotSummary)
	}
	out := logBuf.String()
	if !strings.Contains(out, "source crawl complete") || !strings.Contains(out, "HTTP 403") {
		t.Errorf("expected error detail in source crawl complete log, got:\n%s", out)
	}
}

func TestCrawlRunnerBuildsATSAdapters(t *testing.T) {
	r := New(nil, crawler.NewFetcher(crawler.WithDelays(0, 0)), nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithBoardConfig(BoardConfig{
			Greenhouse:      []string{"axon"},
			SmartRecruiters: []string{"Grab"},
			Ashby:           []string{"doit"},
		})
	for _, src := range []string{"vietnamworks", "topdev", "itviec", "greenhouse", "smartrecruiters", "ashby"} {
		a := r.buildAdapter(src, r.fetcher.CloneForSource())
		if a == nil || a.Name() != src {
			t.Errorf("buildAdapter(%q) = %v, want non-nil adapter with Name()=%q", src, a, src)
		}
	}
	if a := r.buildAdapter("unknown", r.fetcher.CloneForSource()); a != nil {
		t.Errorf("buildAdapter(unknown) = %v, want nil", a)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCrawlRunnerSmartRecruitersSkipKnownAndTouch(t *testing.T) {
	lock := &testLock{}
	knownDay := time.Now().UTC().AddDate(0, 0, -5).Truncate(time.Second)
	newDay := time.Now().UTC().AddDate(0, 0, -1).Truncate(time.Second)

	var detailCalls int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/companies/Grab/postings":
				body := `{
					"totalFound": 2,
					"offset": 0,
					"limit": 100,
					"content": [
						{
							"id": "known-1",
							"name": "Senior Go Engineer",
							"ref": "https://api.smartrecruiters.com/v1/companies/Grab/postings/known-1",
							"releasedDate": "` + knownDay.Format(time.RFC3339) + `",
							"location": {"city": "Ho Chi Minh", "country": "vn"},
							"company": {"name": "Grab"},
							"department": {"label": "Engineering"}
						},
						{
							"id": "new-2",
							"name": "Staff Backend Engineer",
							"ref": "https://api.smartrecruiters.com/v1/companies/Grab/postings/new-2",
							"releasedDate": "` + newDay.Format(time.RFC3339) + `",
							"location": {"city": "Ho Chi Minh", "country": "vn"},
							"company": {"name": "Grab"},
							"department": {"label": "Engineering"}
						}
					]
				}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case "/v1/companies/Grab/postings/new-2":
				atomic.AddInt32(&detailCalls, 1)
				body := `{"jobAd":{"sections":{"jobDescription":{"text":"<p>Build Go systems</p>"}}}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			default:
				t.Errorf("unexpected HTTP request to %s (known-1 detail must be skipped!)", req.URL.String())
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		}),
	}

	var (
		gotStatus     string
		gotFetched    int
		gotNew        int
		gotSkipped    int
		touchedSource string
		touchedRunID  int64
		touchedJobIDs []string
	)
	f := crawler.NewFetcher(crawler.WithClient(client), crawler.WithDelays(0, 0))
	r := New(nil, f, nil, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithBoardConfig(BoardConfig{SmartRecruiters: []string{"Grab"}})
	r.tryLockFn = lock.tryLock
	r.startRunFn = func(ctx context.Context, source string) (int64, error) { return 55, nil }
	r.finishRunFn = func(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errSummary *string) error {
		gotStatus = status
		gotFetched = fetched
		gotNew = new_
		gotSkipped = skipped
		return nil
	}
	r.upsertFn = func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) {
		return 1, true, true, nil
	}
	r.drainFn = func(ctx context.Context) error { return nil }
	r.listKnownTSFn = func(ctx context.Context, source string) (map[string]time.Time, error) {
		return map[string]time.Time{
			"Grab:known-1": knownDay,
		}, nil
	}
	r.touchLastFn = func(ctx context.Context, source string, runID int64, sourceJobIDs []string) (int64, error) {
		touchedSource = source
		touchedRunID = runID
		touchedJobIDs = append([]string(nil), sourceJobIDs...)
		return int64(len(sourceJobIDs)), nil
	}

	if err := r.Run(context.Background(), []string{"smartrecruiters"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if atomic.LoadInt32(&detailCalls) != 1 {
		t.Errorf("detailCalls = %d, want 1 (only new-2 fetched)", detailCalls)
	}
	if touchedSource != "smartrecruiters" || touchedRunID != 55 || !slices.Equal(touchedJobIDs, []string{"Grab:known-1"}) {
		t.Errorf("touchLastSeen = (%q, %d, %v), want (smartrecruiters, 55, [Grab:known-1])", touchedSource, touchedRunID, touchedJobIDs)
	}
	if gotStatus != "success" || gotFetched != 2 || gotNew != 1 || gotSkipped != 1 {
		t.Errorf("finishRun = status=%q fetched=%d new=%d skipped=%d, want success/2/1/1", gotStatus, gotFetched, gotNew, gotSkipped)
	}
}
