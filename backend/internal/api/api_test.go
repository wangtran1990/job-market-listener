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

type mockStore struct {
	pingErr              error
	jobs                 []store.CanonicalJob
	jobsTotal            int64
	jobsErr              error
	detail               store.CanonicalJob
	detailLinks          []store.SourceLink
	detailErr            error
	findErr              bool
	facets               store.Facets
	facetsErr            error
	summary              store.TrendBucket
	summaryErr           error
	skills               []store.SkillTrend
	skillsErr            error
	series               []store.TrendBucket
	seriesErr            error
	cands                []store.CVMatchCandidate
	candsErr             error
	pipeline             store.PipelineStatus
	pipelineErr          error
	retryDeadN           int64
	retryDeadErr         error
	runs                 []store.CrawlRun
	runsErr              error
	sources              []store.SourceConfig
	sourcesErr           error
	setSourceErr         error
	lastSetSource        string
	lastSetSourceEnabled bool
	startRunErr          error
	finishRunErr         error
	pingCalled           bool
}

func (m *mockStore) Ping(ctx context.Context) error { m.pingCalled = true; return m.pingErr }
func (m *mockStore) ListJobs(ctx context.Context, f store.JobFilter) ([]store.CanonicalJob, int64, error) {
	return m.jobs, m.jobsTotal, m.jobsErr
}
func (m *mockStore) GetJobDetail(ctx context.Context, id int64) (store.CanonicalJob, []store.SourceLink, error) {
	return m.detail, m.detailLinks, m.detailErr
}
func (m *mockStore) GetFacets(ctx context.Context) (store.Facets, error) {
	return m.facets, m.facetsErr
}
func (m *mockStore) GetTrendsSummary(ctx context.Context, period string) (store.TrendBucket, error) {
	return m.summary, m.summaryErr
}
func (m *mockStore) GetTopSkills(ctx context.Context, period string, limit int, role, level string) ([]store.SkillTrend, error) {
	return m.skills, m.skillsErr
}
func (m *mockStore) GetTrendsSeries(ctx context.Context, period string, from time.Time) ([]store.TrendBucket, error) {
	return m.series, m.seriesErr
}
func (m *mockStore) MatchCandidates(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
	return m.cands, m.candsErr
}
func (m *mockStore) GetPipelineStatus(ctx context.Context, dailyBudget int64) (store.PipelineStatus, error) {
	return m.pipeline, m.pipelineErr
}
func (m *mockStore) RetryDead(ctx context.Context) (int64, error) {
	return m.retryDeadN, m.retryDeadErr
}
func (m *mockStore) ListCrawlRuns(ctx context.Context, limit int) ([]store.CrawlRun, error) {
	return m.runs, m.runsErr
}
func (m *mockStore) ListSources(ctx context.Context) ([]store.SourceConfig, error) {
	return m.sources, m.sourcesErr
}
func (m *mockStore) SetSourceEnabled(ctx context.Context, source string, enabled bool) error {
	m.lastSetSource = source
	m.lastSetSourceEnabled = enabled
	return m.setSourceErr
}
func (m *mockStore) StartCrawlRun(ctx context.Context, source string) (int64, error) {
	return 1, m.startRunErr
}
func (m *mockStore) FinishCrawlRun(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errorSummary *string) error {
	return m.finishRunErr
}

type mockCVMatcher struct {
	matches []cvMatchResultStub
	err     error
}
type cvMatchResultStub struct {
	job         store.CVMatchCandidate
	score       int
	reasons     []string
	gaps        []string
	suggestions []string
}

func (m *mockCVMatcher) MatchCV(ctx context.Context, text string, filter store.CVMatchFilter, matchModel, embedModel, extractModel string) ([]cv.CVMatchResult, error) {
	if m.err != nil {
		return nil, m.err
	}
	out := make([]cv.CVMatchResult, len(m.matches))
	for i, s := range m.matches {
		out[i] = cv.CVMatchResult{
			Job:           s.job,
			MatchScore:    s.score,
			MatchReasons:  s.reasons,
			SkillGaps:     s.gaps,
			CVSuggestions: s.suggestions,
		}
	}
	return out, nil
}

type mockPipeline struct {
	err error
}

func (m *mockPipeline) Run(ctx context.Context) error { return m.err }

type mockCrawlRunner struct {
	err error
}

func (m *mockCrawlRunner) Run(ctx context.Context, sources []string) error { return m.err }

func newTestApp(t *testing.T, adminToken string) (*App, *mockStore, *mockCVMatcher, *mockPipeline, *mockCrawlRunner) {
	t.Helper()
	ms := &mockStore{}
	mcv := &mockCVMatcher{}
	mp := &mockPipeline{}
	mc := &mockCrawlRunner{}
	app := &App{
		Store:       ms,
		Pipeline:    mp,
		CrawlRunner: mc,
		CVMatcher:   mcv,
		Cfg:         &config.Config{AdminToken: adminToken, Port: 8080, LLMDailyTokenBudget: 500000},
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return app, ms, mcv, mp, mc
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
	app, _, _, _, _ := newTestApp(t, "secret")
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
	app, _, _, _, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()

	// No token → 401.
	res, _ := srv.Client().Get(srv.URL + "/api/crawl/runs")
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token status = %d, want 401", res.StatusCode)
	}
	// Wrong token → 401.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/crawl/runs", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token status = %d, want 401", res.StatusCode)
	}
	// Correct token → 200 (store mock returns empty).
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/crawl/runs", nil)
	req.Header.Set("Authorization", "Bearer secret")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Errorf("correct token status = %d, want 200", res.StatusCode)
	}
}

func TestCrawlTriggerAuth(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()
	body, _ := json.Marshal(CrawlTriggerRequest{Sources: []string{"vietnamworks"}})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/crawl/trigger", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret")
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Errorf("trigger status = %d, want 200", res.StatusCode)
	}
}

func TestAPIUnknown404JSON(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "secret")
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
	app, ms, _, _, _ := newTestApp(t, "secret")
	ms.detail = store.CanonicalJob{ID: 7, Title: "Go Dev", CompanyRaw: "Acme", Skills: []string{"go"}}
	ms.detailLinks = []store.SourceLink{{Source: "vietnamworks", URL: "https://example.com/job/7"}}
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
	app, _, mcv, _, _ := newTestApp(t, "")
	mcv.matches = []cvMatchResultStub{{job: store.CVMatchCandidate{ID: 1, Title: "Go Dev"}}}
	srv := app.testServer()
	defer srv.Close()

	// Build multipart body > 5 MB.
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.pdf")
	io.Copy(fw, bytes.NewReader(make([]byte, 6<<20))) // 6 MB
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", res.StatusCode)
	}
}

func TestCVMatchRejectsBadMagic(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.txt")
	fw.Write([]byte("not a cv"))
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
	app, _, _, _, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.pdf")
	fw.Write([]byte("%PDF-1.4 fake pdf"))
	w.WriteField("filters", `{"posted_within": 5}`)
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
	app, _, mcv, _, _ := newTestApp(t, "")
	mcv.matches = []cvMatchResultStub{{
		job:   store.CVMatchCandidate{ID: 1, Title: "Go Dev", CompanyRaw: "Acme", Skills: []string{"go"}, VectorSim: 0.9},
		score: 85, reasons: []string{"skills match"}, gaps: []string{"docker"}, suggestions: []string{"add docker"},
	}}
	srv := app.testServer()
	defer srv.Close()
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.pdf")
	fw.Write(minimalDocx())
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var resp CVMatchResponse
	decodeBody(t, res.Body, &resp)
	if len(resp.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(resp.Items))
	}
	if resp.Items[0].MatchScore != 85 {
		t.Errorf("score = %d, want 85", resp.Items[0].MatchScore)
	}
	if len(resp.Items[0].SkillGaps) == 0 {
		t.Errorf("expected skill gaps")
	}
}

func TestSPAFallback(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "")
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

func TestTrendsSummary(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	ms.summary = store.TrendBucket{JobCount: 100, PrevJobCount: ptrI64Local(80)}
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
}

func TestRetryDead(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "secret")
	ms.retryDeadN = 3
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
}

func ptrI64Local(v int64) *int64 { return &v }

// minimalDocx builds a tiny in-memory DOCX (zip) whose magic bytes are "PK"
// and which parseDOCX can extract text from without external tools.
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
