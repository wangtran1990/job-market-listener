package api

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

func TestAdminDisabled503(t *testing.T) {
	app, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/crawl/runs")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.StatusCode)
	}
}

func TestHealthzDegraded(t *testing.T) {
	app, st := newTestApp(t, "")
	st.pingErr = errors.New("db down")
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/healthz")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.StatusCode)
	}
}

func TestJobsListFiltersMinSalaryAndFallback(t *testing.T) {
	app, st := newTestApp(t, "")
	st.jobs = []store.CanonicalJob{{ID: 1, Title: "Go Dev"}}
	st.jobsTotal = 1
	srv := app.testServer()
	defer srv.Close()

	// Primary query parameter: min_salary.
	res, _ := srv.Client().Get(srv.URL + "/api/jobs?q=go&city=Hanoi&role=backend&level=mid&work_mode=remote&source=itviec&skill=go&min_salary=30000000&posted_within=7&page=2&page_size=5&sort=salary_desc")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if st.lastJobFilter.SalaryMinVND == nil || *st.lastJobFilter.SalaryMinVND != 30000000 {
		t.Fatalf("min_salary not parsed: %v", st.lastJobFilter.SalaryMinVND)
	}
	var resp JobsListResponse
	decodeBody(t, res.Body, &resp)
	if resp.Page != 2 || resp.PageSize != 5 || resp.Total != 1 || len(resp.Items) != 1 {
		t.Fatalf("list resp = %+v", resp)
	}

	// Fallback query parameter: salary_min.
	res, _ = srv.Client().Get(srv.URL + "/api/jobs?salary_min=20000000")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("fallback status = %d", res.StatusCode)
	}
	if st.lastJobFilter.SalaryMinVND == nil || *st.lastJobFilter.SalaryMinVND != 20000000 {
		t.Fatalf("salary_min fallback not parsed: %v", st.lastJobFilter.SalaryMinVND)
	}

	st.jobsErr = errors.New("boom")
	res, _ = srv.Client().Get(srv.URL + "/api/jobs")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestJobDetailInvalidNotFoundError(t *testing.T) {
	app, st := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/jobs/abc")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d, want 400", res.StatusCode)
	}

	st.detailErr = pgx.ErrNoRows
	res, _ = srv.Client().Get(srv.URL + "/api/jobs/9")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("not found status = %d, want 404", res.StatusCode)
	}

	st.detailErr = errors.New("other failure")
	res, _ = srv.Client().Get(srv.URL + "/api/jobs/9")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("detail error status = %d, want 500", res.StatusCode)
	}
}

func TestFacetsHappyAndError(t *testing.T) {
	app, st := newTestApp(t, "")
	st.facets = store.Facets{Cities: []string{"Hanoi"}, Roles: []string{"backend"}}
	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/facets")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp FacetsResponse
	decodeBody(t, res.Body, &resp)
	if len(resp.Cities) != 1 || len(resp.Roles) != 1 {
		t.Fatalf("facets = %+v", resp)
	}

	st.facetsErr = errors.New("boom")
	res, _ = srv.Client().Get(srv.URL + "/api/facets")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestCrawlRunsLimitAndError(t *testing.T) {
	app, st := newTestApp(t, "secret")
	started := time.Now().UTC().Add(-42 * time.Second)
	finished := started.Add(14 * time.Second)
	st.runs = []store.CrawlRun{
		{ID: 1, Source: "itviec", Status: "success", StartedAt: started, FinishedAt: &finished},
		{ID: 2, Source: "topdev", Status: "running", StartedAt: time.Now().UTC().Add(-10 * time.Second)},
	}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/crawl/runs?limit=5", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var got []CrawlRunDTO
	decodeBody(t, res.Body, &got)
	if len(got) != 2 || got[0].DurationSeconds != 14 || got[1].DurationSeconds < 9 {
		t.Fatalf("unexpected crawl runs duration: %+v", got)
	}
	st.runsErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodGet, "/api/crawl/runs", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestCrawlTriggerBranches(t *testing.T) {
	app, st := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()

	// locked -> 409
	st.triggerErr = scheduler.ErrLocked
	res, _ := adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{"sources":["x"]}`))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("locked status = %d, want 409", res.StatusCode)
	}
	// generic error -> 500
	st.triggerErr = errors.New("crawl boom")
	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{"sources":["x"]}`))
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
	// bad JSON body -> sources nil -> 202 Accepted
	st.triggerErr = nil
	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte("not json"))
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("bad body status = %d, want 202", res.StatusCode)
	}
}

func TestPipelineStatusAndRetryError(t *testing.T) {
	app, st := newTestApp(t, "secret")
	st.pipeline = store.PipelineStatus{
		TotalPostings:      10,
		Pending:            1,
		Processing:         1,
		Done:               8,
		DedupPending:       2,
		DedupCompleted:     6,
		DedupLinked:        2,
		DedupFailed:        0,
		CanonicalJobsCount: 4,
		DailyTokensUsed:    10,
		DailyTokenBudget:   500,
		LLMUsage:           []store.LLMUsage{{Day: time.Now(), Purpose: "extract", Model: "m", PromptTokens: 3, CompletionTokens: 4, Requests: 1}},
	}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/pipeline/status", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp PipelineStatusResponse
	decodeBody(t, res.Body, &resp)
	if resp.Done != 8 || len(resp.LLMUsage) != 1 {
		t.Fatalf("pipeline resp = %+v", resp)
	}
	if resp.Progress.TotalPostings != 10 ||
		resp.Progress.CompletedPostings != 6 ||
		resp.Progress.RemainingPostings != 4 ||
		resp.Progress.DedupPending != 2 ||
		resp.Progress.DedupLinked != 2 ||
		resp.Progress.CanonicalJobsCount != 4 ||
		resp.Progress.ProgressPct != 60.0 ||
		resp.Progress.Stage != "idle" ||
		resp.Progress.CurrentItems == nil ||
		resp.Crawl.Stage != "idle" ||
		resp.Crawl.ActiveSources == nil {
		t.Fatalf("unexpected progress/crawl telemetry: progress=%+v crawl=%+v", resp.Progress, resp.Crawl)
	}

	st.pipelineErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodGet, "/api/pipeline/status", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("pipeline error status = %d, want 500", res.StatusCode)
	}

	st.retryDeadErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodPost, "/api/pipeline/retry-dead", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("retry error status = %d, want 500", res.StatusCode)
	}
}

func TestSourcesListAndPatchNotFound(t *testing.T) {
	app, st := newTestApp(t, "secret")
	st.sources = []store.SourceConfig{{Source: "itviec", Enabled: true}}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/sources", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", res.StatusCode)
	}
	st.sourcesErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodGet, "/api/sources", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("list error status = %d, want 500", res.StatusCode)
	}

	// bad body
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte("not json"))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch bad body status = %d, want 400", res.StatusCode)
	}
	// missing source
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"enabled":true}`))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch missing source status = %d, want 400", res.StatusCode)
	}
	// unknown source -> 404 Not Found
	st.setSourceErr = pgx.ErrNoRows
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"source":"unknown","enabled":false}`))
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("patch unknown source status = %d, want 404", res.StatusCode)
	}
	// DB error -> 500
	st.setSourceErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"source":"itviec","enabled":false}`))
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("patch error status = %d, want 500", res.StatusCode)
	}
	// ok
	st.setSourceErr = nil
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"source":"itviec","enabled":false}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d, want 200", res.StatusCode)
	}
	if st.lastSetSource != "itviec" || st.lastSetSourceEnabled {
		t.Fatalf("set source = %q enabled=%v", st.lastSetSource, st.lastSetSourceEnabled)
	}
}

func TestTrendsBranchesAndEmptyDB(t *testing.T) {
	app, st := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	// Empty DB -> 200 OK with requested period ("week" default) and zero counters.
	st.summary = store.TrendBucket{}
	res, _ := srv.Client().Get(srv.URL + "/api/trends/summary")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("empty summary status = %d, want 200", res.StatusCode)
	}
	var sum TrendsSummaryResponse
	decodeBody(t, res.Body, &sum)
	if sum.Period != "week" || sum.CurrentJobs != 0 || sum.PctChange != nil {
		t.Fatalf("empty summary resp = %+v", sum)
	}

	// Explicit period on empty DB echoes requested period.
	res, _ = srv.Client().Get(srv.URL + "/api/trends/summary?period=month")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("empty month summary status = %d, want 200", res.StatusCode)
	}
	decodeBody(t, res.Body, &sum)
	if sum.Period != "month" {
		t.Fatalf("empty month summary period = %q, want month", sum.Period)
	}

	// ErrInvalidPeriod -> 400 Bad Request.
	st.summaryErr = store.ErrInvalidPeriod
	res, _ = srv.Client().Get(srv.URL + "/api/trends/summary?period=xx")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid period status = %d, want 400", res.StatusCode)
	}

	// Non-period DB error -> 500 Internal Server Error.
	st.summaryErr = errors.New("connection refused")
	res, _ = srv.Client().Get(srv.URL + "/api/trends/summary?period=week")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("db error status = %d, want 500", res.StatusCode)
	}

	// skills happy + invalid period 400
	pc := 12.5
	st.skills = []store.SkillTrend{{Skill: "go", CurrentCount: 9, PrevCount: 8, PctChange: &pc}}
	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills?period=month&limit=5&role=backend&level=senior")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("skills status = %d", res.StatusCode)
	}
	var sk TrendsSkillsResponse
	decodeBody(t, res.Body, &sk)
	if len(sk.Items) != 1 || sk.Items[0].Skill != "go" {
		t.Fatalf("skills = %+v", sk)
	}
	st.skillsErr = store.ErrInvalidPeriod
	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("skills error status = %d, want 400", res.StatusCode)
	}

	// series happy + invalid period 400
	avg := int64(1000)
	st.series = []store.TrendBucket{{JobCount: 3, AvgSalaryVND: &avg}}
	res, _ = srv.Client().Get(srv.URL + "/api/trends/series?period=week&from=2026-01-01")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("series status = %d", res.StatusCode)
	}
	var series TrendsSeriesResponse
	decodeBody(t, res.Body, &series)
	if len(series.Points) != 1 {
		t.Fatalf("series = %+v", series)
	}
	st.seriesErr = store.ErrInvalidPeriod
	res, _ = srv.Client().Get(srv.URL + "/api/trends/series")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("series error status = %d, want 400", res.StatusCode)
	}
}

func TestCVMatchMissingFileAndBranches(t *testing.T) {
	app, st := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	_ = w.WriteField("filters", `{}`)
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ := srv.Client().Do(req)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing file status = %d, want 400", res.StatusCode)
	}
	var resp ErrorResponse
	decodeBody(t, res.Body, &resp)
	if resp.Code != "missing_file" {
		t.Fatalf("code = %q, want missing_file", resp.Code)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", strings.NewReader("plain"))
	req.Header.Set("Content-Type", "text/plain")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad multipart status = %d, want 400", res.StatusCode)
	}

	st.matchErr = errors.New("match boom")
	buf = &bytes.Buffer{}
	w = multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.docx")
	_, _ = fw.Write(minimalDocx())
	w.Close()
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("matcher error status = %d, want 500", res.StatusCode)
	}
}

func TestCrawlTriggerNilRunnerReturns503(t *testing.T) {
	app := &App{}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/crawl/trigger", strings.NewReader(`{}`))
	app.handleCrawlTrigger(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}
}

func TestCVMatchDisabledReturns503(t *testing.T) {
	app := &App{}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/cv/match", nil)
	app.handleCVMatch(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}
	var resp ErrorResponse
	decodeBody(t, rr.Body, &resp)
	if resp.Code != "feature_disabled" {
		t.Fatalf("code = %q, want feature_disabled", resp.Code)
	}
}

func TestHealthzFeatures(t *testing.T) {
	app, _ := newTestApp(t, "")
	app.ops.matchCV = nil
	app.ops.triggerCrawlAsync = nil
	srv := app.testServer()
	defer srv.Close()

	res, err := srv.Client().Get(srv.URL + "/api/healthz")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var resp HealthResponse
	decodeBody(t, res.Body, &resp)
	if resp.Features.CVMatch || resp.Features.InProcessCrawl {
		t.Fatalf("features = %+v, want both false", resp.Features)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	app, _ := newTestApp(t, "")
	h := app.recoverMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("recover status = %d, want 500", rr.Code)
	}
}

func adminReq(t *testing.T, srv *httptest.Server, method, path string, body []byte) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, srv.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer secret")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	return res, nil
}
