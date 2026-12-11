package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"job-market-listener/backend/internal/config"
	"job-market-listener/backend/internal/cv"
	"job-market-listener/backend/internal/store"
)

type testState struct {
	pingErr              error
	jobs                 []store.CanonicalJob
	jobsTotal            int64
	jobsErr              error
	lastJobFilter        store.JobFilter
	detail               store.CanonicalJob
	detailLinks          []store.SourceLink
	detailErr            error
	facets               store.Facets
	facetsErr            error
	summary              store.TrendBucket
	summaryErr           error
	skills               []store.SkillTrend
	skillsErr            error
	series               []store.TrendBucket
	seriesErr            error
	matches              []cv.CVMatchResult
	matchErr             error
	pipeline             store.PipelineStatus
	pipelineErr          error
	retryDeadN           int64
	retryDeadErr         error
	wakeCalls            int
	runs                 []store.CrawlRun
	runsErr              error
	triggerErr           error
	lastTriggerSources   []string
	sources              []store.SourceConfig
	sourcesErr           error
	setSourceErr         error
	lastSetSource        string
	lastSetSourceEnabled bool
}

func newTestApp(t *testing.T, adminToken string) (*App, *testState) {
	t.Helper()
	st := &testState{}
	app := &App{
		Cfg: &config.Config{AdminToken: adminToken, Port: 8080, LLMDailyTokenBudget: 500000},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ops: &appOps{
			ping: func(ctx context.Context) error { return st.pingErr },
			listJobs: func(ctx context.Context, f store.JobFilter) ([]store.CanonicalJob, int64, error) {
				st.lastJobFilter = f
				return st.jobs, st.jobsTotal, st.jobsErr
			},
			getJobDetail: func(ctx context.Context, id int64) (store.CanonicalJob, []store.SourceLink, error) {
				return st.detail, st.detailLinks, st.detailErr
			},
			getFacets: func(ctx context.Context) (store.Facets, error) {
				return st.facets, st.facetsErr
			},
			getTrendsSummary: func(ctx context.Context, period string) (store.TrendBucket, error) {
				return st.summary, st.summaryErr
			},
			getTopSkills: func(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
				return st.skills, st.skillsErr
			},
			getTrendsSeries: func(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
				return st.series, st.seriesErr
			},
			matchCV: func(ctx context.Context, text string, f store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error) {
				if st.matchErr != nil {
					return nil, st.matchErr
				}
				return st.matches, nil
			},
			getPipelineStatus: func(ctx context.Context, dailyBudget int64) (store.PipelineStatus, error) {
				return st.pipeline, st.pipelineErr
			},
			retryDead: func(ctx context.Context) (int64, error) {
				return st.retryDeadN, st.retryDeadErr
			},
			wakePipeline: func() {
				st.wakeCalls++
			},
			listCrawlRuns: func(ctx context.Context, limit int) ([]store.CrawlRun, error) {
				return st.runs, st.runsErr
			},
			triggerCrawlAsync: func(appCtx context.Context, sources []string) ([]string, error) {
				st.lastTriggerSources = sources
				if st.triggerErr != nil {
					return nil, st.triggerErr
				}
				return sources, nil
			},
			listSources: func(ctx context.Context) ([]store.SourceConfig, error) {
				return st.sources, st.sourcesErr
			},
			setSourceEnabled: func(ctx context.Context, source string, enabled bool) error {
				st.lastSetSource = source
				st.lastSetSourceEnabled = enabled
				return st.setSourceErr
			},
		},
	}
	return app, st
}

func (a *App) testServer() *httptest.Server {
	h, err := a.Server()
	if err != nil {
		panic(err)
	}
	return httptest.NewServer(h)
}

func decodeBody(t *testing.T, body io.Reader, v any) {
	t.Helper()
	if err := json.NewDecoder(body).Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestHealthzOK(t *testing.T) {
	app, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL + "/api/healthz")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var resp HealthResponse
	decodeBody(t, res.Body, &resp)
	if resp.Status != "ok" {
		t.Errorf("status = %q, want ok", resp.Status)
	}
}

func TestAdminAuth(t *testing.T) {
	app, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/crawl/runs")
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token status = %d, want 401", res.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/crawl/runs", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token status = %d, want 401", res.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/crawl/runs", nil)
	req.Header.Set("Authorization", "Bearer secret")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Errorf("correct token status = %d, want 200", res.StatusCode)
	}
}

func TestCrawlTriggerAsyncAccepted(t *testing.T) {
	app, st := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()
	body, _ := json.Marshal(CrawlTriggerRequest{Sources: []string{"vietnamworks"}})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/crawl/trigger", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret")
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("trigger status = %d, want 202", res.StatusCode)
	}
	var resp CrawlTriggerResponse
	decodeBody(t, res.Body, &resp)
	if !resp.Started || len(st.lastTriggerSources) != 1 || st.lastTriggerSources[0] != "vietnamworks" {
		t.Errorf("trigger resp=%+v sources=%v", resp, st.lastTriggerSources)
	}
}

func TestAPIUnknown404JSON(t *testing.T) {
	app, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/unknown")
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", res.StatusCode)
	}
	var resp ErrorResponse
	decodeBody(t, res.Body, &resp)
	if resp.Code != "not_found" {
		t.Errorf("code = %q, want not_found", resp.Code)
	}
}

func TestJobsDetailNoRawPayload(t *testing.T) {
	app, st := newTestApp(t, "secret")
	st.detail = store.CanonicalJob{ID: 7, Title: "Go Dev", CompanyRaw: "Acme", Skills: []string{"go"}}
	st.detailLinks = []store.SourceLink{{Source: "vietnamworks", URL: "https://example.com/job/7"}}
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/jobs/7")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	s := string(body)
	if strings.Contains(s, "raw_payload") || strings.Contains(s, "description") {
		t.Errorf("response must not contain raw JD fields: %s", s)
	}
	var resp JobDetailDTO
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.ID != 7 {
		t.Errorf("id = %d, want 7", resp.ID)
	}
	if len(resp.SourceLinks) != 1 || resp.SourceLinks[0].Source != "vietnamworks" {
		t.Errorf("source_links = %+v", resp.SourceLinks)
	}
}

func TestCVMatchRejectsLargeFile(t *testing.T) {
	app, st := newTestApp(t, "")
	st.matches = []cv.CVMatchResult{{Job: store.CVMatchCandidate{ID: 1, Title: "Go Dev"}}}
	srv := app.testServer()
	defer srv.Close()

	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.pdf")
	_, _ = io.Copy(fw, bytes.NewReader(make([]byte, 6<<20)))
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", res.StatusCode)
	}
}

func TestCVMatchRejectsBadMagic(t *testing.T) {
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.txt")
	_, _ = fw.Write([]byte("not a cv"))
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	var resp ErrorResponse
	decodeBody(t, res.Body, &resp)
	if resp.Code != "unsupported_file" {
		t.Errorf("code = %q, want unsupported_file", resp.Code)
	}
}

func TestCVMatchRejectsInvalidPostedWithin(t *testing.T) {
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.pdf")
	_, _ = fw.Write([]byte("%PDF-1.4 fake pdf"))
	_ = w.WriteField("filters", `{"posted_within": 5}`)
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	var resp ErrorResponse
	decodeBody(t, res.Body, &resp)
	if resp.Code != "invalid_posted_within" {
		t.Errorf("code = %q, want invalid_posted_within", resp.Code)
	}
}

func TestCVMatchOK(t *testing.T) {
	app, st := newTestApp(t, "")
	st.matches = []cv.CVMatchResult{{
		Job:           store.CVMatchCandidate{ID: 1, Title: "Go Dev", CompanyRaw: "Acme", Skills: []string{"go"}, VectorSim: 0.9},
		MatchScore:    85,
		MatchReasons:  []string{"skills match"},
		SkillGaps:     []string{"docker"},
		CVSuggestions: []string{"add docker"},
	}}
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.docx")
	_, _ = fw.Write(minimalDocx())
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var resp CVMatchResponse
	decodeBody(t, res.Body, &resp)
	if len(resp.Items) != 1 || resp.Items[0].MatchScore != 85 || len(resp.Items[0].SkillGaps) == 0 {
		t.Errorf("unexpected response: %+v", resp)
	}
}

func TestSPAFallback(t *testing.T) {
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/jobs")
	if res.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), "html") {
		t.Errorf("expected html fallback, got: %s", body)
	}
}

func TestTrendsSummaryWithWorkModeRatios(t *testing.T) {
	app, st := newTestApp(t, "")
	st.summary = store.TrendBucket{
		Period:       time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		JobCount:     100,
		PrevJobCount: ptrI64Local(80),
		RemoteRatio:  25.5,
		HybridRatio:  34.5,
		OnsiteRatio:  40.0,
	}
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/trends/summary?period=week")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp TrendsSummaryResponse
	decodeBody(t, res.Body, &resp)
	if resp.CurrentJobs != 100 || resp.PrevJobs != 80 {
		t.Errorf("jobs = %d/%d", resp.CurrentJobs, resp.PrevJobs)
	}
	if resp.PctChange == nil || *resp.PctChange != 25 {
		t.Errorf("pct_change = %v, want 25", resp.PctChange)
	}
	if resp.RemoteRatio != 25.5 || resp.HybridRatio != 34.5 || resp.OnsiteRatio != 40.0 {
		t.Errorf("ratios = %v/%v/%v", resp.RemoteRatio, resp.HybridRatio, resp.OnsiteRatio)
	}
}

func TestRetryDeadWakesPipeline(t *testing.T) {
	app, st := newTestApp(t, "secret")
	st.retryDeadN = 3
	srv := app.testServer()
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/pipeline/retry-dead", nil)
	req.Header.Set("Authorization", "Bearer secret")
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp map[string]any
	decodeBody(t, res.Body, &resp)
	if resp["retried"] != float64(3) {
		t.Errorf("retried = %v", resp["retried"])
	}
	if st.wakeCalls != 1 {
		t.Errorf("wakeCalls = %d, want 1", st.wakeCalls)
	}
}

func ptrI64Local(v int64) *int64 { return &v }

func minimalDocx() []byte {
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>Nguyen Van A, Go developer with 5 years of experience building backend systems and distributed services.</w:t></w:r></w:p>
  </w:body>
</w:document>`
	f, err := zw.Create("word/document.xml")
	if err != nil {
		panic(err)
	}
	if _, err := f.Write([]byte(docXML)); err != nil {
		panic(err)
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func TestSPARootAndSecurityHeaders(t *testing.T) {
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	// Root GET / must return 200 OK with HTML and security headers (no Cache-Control: no-store).
	res, err := srv.Client().Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("get /: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(body), "<html") && !strings.Contains(string(body), "html") {
		t.Errorf("GET / body does not look like HTML: %s", body)
	}
	for hdr, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Permissions-Policy":     "camera=(), microphone=(), geolocation=()",
	} {
		if got := res.Header.Get(hdr); got != want {
			t.Errorf("header %s = %q, want %q", hdr, got, want)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("unexpected CSP: %q", csp)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "" {
		t.Errorf("SPA / Cache-Control = %q, want empty", cc)
	}

	// API endpoint must carry Cache-Control: no-store as well as security headers.
	apiRes, err := srv.Client().Get(srv.URL + "/api/healthz")
	if err != nil {
		t.Fatalf("get /api/healthz: %v", err)
	}
	defer apiRes.Body.Close()
	if got := apiRes.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("API Cache-Control = %q, want no-store", got)
	}
	if got := apiRes.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("API X-Frame-Options = %q, want DENY", got)
	}
}

func TestCSRFOriginMiddleware(t *testing.T) {
	app, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()

	// Cross-site Sec-Fetch-Site -> 403 JSON.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/crawl/trigger", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do cross-site: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site status = %d, want 403", res.StatusCode)
	}

	// Foreign Origin -> 403 JSON.
	req, _ = http.NewRequest(http.MethodPatch, srv.URL+"/api/sources", strings.NewReader(`{"source":"itviec","enabled":true}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", "https://evil.example")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do foreign origin: %v", err)
	}
	var errResp ErrorResponse
	decodeBody(t, res.Body, &errResp)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || errResp.Code != "csrf_rejected" {
		t.Errorf("foreign origin status=%d code=%q, want 403 csrf_rejected", res.StatusCode, errResp.Code)
	}

	// Same-origin Origin + Sec-Fetch-Site: same-origin -> 202 Accepted.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/crawl/trigger", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do same-origin: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Errorf("same-origin status = %d, want 202", res.StatusCode)
	}

	// Non-browser client without Origin / Sec-Fetch-Site -> 202 Accepted.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/crawl/trigger", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	res, err = srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do non-browser: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Errorf("non-browser status = %d, want 202", res.StatusCode)
	}
}

func TestAdminDisabledLogsOnceAndReturnsJSON(t *testing.T) {
	var logBuf bytes.Buffer
	app, _ := newTestApp(t, "")
	app.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	srv := app.testServer()
	defer srv.Close()

	warnings := strings.Count(logBuf.String(), "admin endpoints disabled (503 fail-closed)")
	if warnings != 1 {
		t.Fatalf("expected disabled warning logged exactly once, got %d in %q", warnings, logBuf.String())
	}

	res, err := srv.Client().Get(srv.URL + "/api/crawl/runs")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var errResp ErrorResponse
	decodeBody(t, res.Body, &errResp)
	if errResp.Code != "admin_disabled" {
		t.Errorf("code = %q, want admin_disabled", errResp.Code)
	}

	// Direct ADMINTokenMiddleware call with nil logger must not panic.
	h := ADMINTokenMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), "", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/crawl/runs", nil))
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("nil-logger status = %d, want 503", rr.Code)
	}
}

func TestCVMatchRateLimitAndConcurrencyCap(t *testing.T) {
	// Rate limit: burst 3, 4th rapid request returns 429 JSON.
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	sendCV := func() int {
		buf := &bytes.Buffer{}
		w := multipart.NewWriter(buf)
		fw, _ := w.CreateFormFile("cv", "cv.docx")
		_, _ = fw.Write(minimalDocx())
		w.Close()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("post cv: %v", err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	for i := 0; i < 3; i++ {
		if code := sendCV(); code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i+1, code)
		}
	}
	if code := sendCV(); code != http.StatusTooManyRequests {
		t.Fatalf("4th rapid request status = %d, want 429", code)
	}

	// Concurrency cap: 2 active, 3rd concurrent request gets 429.
	app2, _ := newTestApp(t, "")
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	app2.ops.matchCV = func(ctx context.Context, text string, f store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error) {
		started <- struct{}{}
		<-release
		return nil, nil
	}
	srv2 := app2.testServer()
	defer srv2.Close()

	doReq := func() int {
		buf := &bytes.Buffer{}
		w := multipart.NewWriter(buf)
		fw, _ := w.CreateFormFile("cv", "cv.docx")
		_, _ = fw.Write(minimalDocx())
		w.Close()
		req, _ := http.NewRequest(http.MethodPost, srv2.URL+"/api/cv/match", buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res, err := srv2.Client().Do(req)
		if err != nil {
			t.Fatalf("post cv: %v", err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := doReq(); code != http.StatusOK {
				t.Errorf("concurrent worker status = %d, want 200", code)
			}
		}()
	}
	<-started
	<-started
	if code := doReq(); code != http.StatusTooManyRequests {
		t.Errorf("3rd concurrent cv match status = %d, want 429", code)
	}
	close(release)
	wg.Wait()
}

func TestErrorSanitizationAndSourceLinkSchemeFilter(t *testing.T) {
	const leakMarker = "INTERNAL_SECRET_DB_DSN_LEAK"
	app, st := newTestApp(t, "secret")
	st.pingErr = errors.New(leakMarker)
	st.jobsErr = errors.New(leakMarker)
	st.detailErr = errors.New(leakMarker)
	st.facetsErr = errors.New(leakMarker)
	st.summaryErr = errors.New(leakMarker)
	st.skillsErr = errors.New(leakMarker)
	st.seriesErr = errors.New(leakMarker)
	st.runsErr = errors.New(leakMarker)
	st.triggerErr = errors.New(leakMarker)
	st.pipelineErr = errors.New(leakMarker)
	st.retryDeadErr = errors.New(leakMarker)
	st.sourcesErr = errors.New(leakMarker)
	st.setSourceErr = errors.New(leakMarker)
	st.matchErr = errors.New(leakMarker)

	srv := app.testServer()
	defer srv.Close()

	checks := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/healthz", ""},
		{http.MethodGet, "/api/jobs", ""},
		{http.MethodGet, "/api/jobs/1", ""},
		{http.MethodGet, "/api/facets", ""},
		{http.MethodGet, "/api/trends/summary", ""},
		{http.MethodGet, "/api/trends/skills", ""},
		{http.MethodGet, "/api/trends/series", ""},
		{http.MethodGet, "/api/crawl/runs", ""},
		{http.MethodPost, "/api/crawl/trigger", `{}`},
		{http.MethodGet, "/api/pipeline/status", ""},
		{http.MethodPost, "/api/pipeline/retry-dead", ""},
		{http.MethodGet, "/api/sources", ""},
		{http.MethodPatch, "/api/sources", `{"source":"itviec","enabled":true}`},
	}
	for _, tc := range checks {
		var rdr io.Reader
		if tc.body != "" {
			rdr = strings.NewReader(tc.body)
		}
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, rdr)
		req.Header.Set("Authorization", "Bearer secret")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if strings.Contains(string(raw), leakMarker) {
			t.Errorf("%s %s leaked internal error: %s", tc.method, tc.path, raw)
		}
	}

	// Also verify CV match internal error doesn't leak.
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.docx")
	_, _ = fw.Write(minimalDocx())
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("post cv: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(string(raw), leakMarker) {
		t.Errorf("POST /api/cv/match leaked internal error: %s", raw)
	}

	// Verify sourceLinksDTO strips unsafe schemes (javascript:, file:, etc.).
	links := sourceLinksDTO([]store.SourceLink{
		{Source: "good1", URL: "https://itviec.com/job/1"},
		{Source: "good2", URL: "http://topdev.vn/job/2"},
		{Source: "xss", URL: "javascript:alert(1)"},
		{Source: "lfi", URL: "file:///etc/passwd"},
		{Source: "data", URL: "data:text/html,<script>alert(1)</script>"},
	})
	if len(links) != 2 || links[0].Source != "good1" || links[1].Source != "good2" {
		t.Errorf("sourceLinksDTO failed to filter unsafe schemes: %+v", links)
	}
}

func TestQueryParameterClamping(t *testing.T) {
	app, st := newTestApp(t, "secret")
	var gotSkillsLimit, gotRunsLimit int
	app.ops.getTopSkills = func(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
		gotSkillsLimit = limit
		return nil, nil
	}
	app.ops.listCrawlRuns = func(ctx context.Context, limit int) ([]store.CrawlRun, error) {
		gotRunsLimit = limit
		return nil, nil
	}

	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/jobs?page=999999&page_size=500")
	res.Body.Close()
	if st.lastJobFilter.Page != 1000 || st.lastJobFilter.PageSize != 100 {
		t.Errorf("jobs clamp got page=%d page_size=%d, want 1000/100", st.lastJobFilter.Page, st.lastJobFilter.PageSize)
	}

	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills?limit=999")
	res.Body.Close()
	if gotSkillsLimit != 100 {
		t.Errorf("skills limit = %d, want 100", gotSkillsLimit)
	}

	res, _ = adminReq(t, srv, http.MethodGet, "/api/crawl/runs?limit=999", nil)
	res.Body.Close()
	if gotRunsLimit != 200 {
		t.Errorf("crawl runs limit = %d, want 200", gotRunsLimit)
	}
}

func TestNonNullJSONSlicesAndFixes(t *testing.T) {
	app, st := newTestApp(t, "secret")
	st.jobs = []store.CanonicalJob{{ID: 1, Title: "Go Dev"}}
	st.jobsTotal = 1
	st.detail = store.CanonicalJob{ID: 1, Title: "Go Dev"}
	st.sources = []store.SourceConfig{
		{Source: "vietnamworks", Enabled: true},
		{Source: "topdev", Enabled: false},
		{Source: "itviec", Enabled: true},
	}
	st.matches = []cv.CVMatchResult{{
		Job: store.CVMatchCandidate{
			ID:               1,
			Title:            "Go Dev",
			Sources:          []string{"itviec"},
			SalaryNegotiable: true,
			LastSeenAt:       time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		},
	}}

	var gotSeriesFrom []time.Time
	app.ops.getTrendsSeries = func(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
		gotSeriesFrom = append(gotSeriesFrom, from)
		return nil, nil
	}

	srv := app.testServer()
	defer srv.Close()

	// Helper to assert no ":null" on array fields.
	assertNoNullArray := func(raw string, fields ...string) {
		t.Helper()
		for _, f := range fields {
			if strings.Contains(raw, `"`+f+`":null`) {
				t.Errorf("JSON field %q serialized as null in %s", f, raw)
			}
		}
	}

	// /api/jobs
	res, _ := srv.Client().Get(srv.URL + "/api/jobs")
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "items", "skills", "sources")

	// /api/jobs/1
	res, _ = srv.Client().Get(srv.URL + "/api/jobs/1")
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "skills", "sources", "language_req", "source_links")

	// /api/facets
	res, _ = srv.Client().Get(srv.URL + "/api/facets")
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "cities", "roles", "levels", "sources", "work_modes", "skills")

	// /api/trends/skills & /api/trends/series (empty)
	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills")
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "items")

	for _, period := range []string{"week", "month", "year"} {
		res, _ = srv.Client().Get(srv.URL + "/api/trends/series?period=" + period)
		raw, _ = io.ReadAll(res.Body)
		res.Body.Close()
		assertNoNullArray(string(raw), "points")
	}
	if len(gotSeriesFrom) != 3 {
		t.Fatalf("gotSeriesFrom len = %d, want 3", len(gotSeriesFrom))
	}
	now := time.Now()
	if days := now.Sub(gotSeriesFrom[0]).Hours() / 24; days < 83 || days > 85 {
		t.Errorf("week default window = %.1f days, want ~84", days)
	}
	if days := now.Sub(gotSeriesFrom[1]).Hours() / 24; days < 175 || days > 190 {
		t.Errorf("month default window = %.1f days, want ~180 (6 months)", days)
	}
	if days := now.Sub(gotSeriesFrom[2]).Hours() / 24; days < 1090 || days > 1100 {
		t.Errorf("year default window = %.1f days, want ~1095 (3 years)", days)
	}

	// /api/cv/match non-null slices + propagated candidate fields
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.docx")
	_, _ = fw.Write(minimalDocx())
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ = srv.Client().Do(req)
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "items", "match_reasons", "skill_gaps", "cv_suggestions", "source_links", "skills", "sources")
	var cvResp CVMatchResponse
	if err := json.Unmarshal(raw, &cvResp); err != nil {
		t.Fatalf("decode cvResp: %v", err)
	}
	if len(cvResp.Items) != 1 || !cvResp.Items[0].Job.SalaryNegotiable || len(cvResp.Items[0].Job.Sources) != 1 || cvResp.Items[0].Job.Sources[0] != "itviec" || cvResp.Items[0].Job.LastSeenAt.IsZero() {
		t.Errorf("cv job summary missing propagated fields: %+v", cvResp.Items)
	}

	// Admin ops non-null slices + CrawlTrigger empty sources resolves enabled sources
	res, _ = adminReq(t, srv, http.MethodGet, "/api/crawl/runs", nil)
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("empty crawl runs = %s, want []", raw)
	}

	res, _ = adminReq(t, srv, http.MethodGet, "/api/pipeline/status", nil)
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "llm_usage")

	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{}`))
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	var trig CrawlTriggerResponse
	if err := json.Unmarshal(raw, &trig); err != nil {
		t.Fatalf("decode trig: %v", err)
	}
	if len(trig.Sources) != 2 || trig.Sources[0] != "vietnamworks" || trig.Sources[1] != "itviec" {
		t.Errorf("empty trigger sources = %v, want [vietnamworks itviec]", trig.Sources)
	}

	st.sources = nil
	res, _ = adminReq(t, srv, http.MethodGet, "/api/sources", nil)
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("empty sources = %s, want []", raw)
	}

	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{}`))
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	assertNoNullArray(string(raw), "sources")

	// /favicon.ico missing in dist -> 204 No Content
	res, _ = srv.Client().Get(srv.URL + "/favicon.ico")
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Errorf("/favicon.ico status = %d, want 204", res.StatusCode)
	}
}
