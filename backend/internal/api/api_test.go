package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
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
