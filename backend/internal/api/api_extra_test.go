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

	"job-market-listener/backend/internal/scheduler"
	"job-market-listener/backend/internal/store"
)

func TestAdminDisabled503(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "") // empty ADMIN_TOKEN -> fail closed
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/crawl/runs")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.StatusCode)
	}
}

func TestHealthzDegraded(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	ms.pingErr = errors.New("db down")
	srv := app.testServer()
	defer srv.Close()
	res, _ := srv.Client().Get(srv.URL + "/api/healthz")
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", res.StatusCode)
	}
}

func TestJobsListFiltersAndError(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	ms.jobs = []store.CanonicalJob{{ID: 1, Title: "Go Dev"}}
	ms.jobsTotal = 1
	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/jobs?q=go&city=Hanoi&role=backend&level=mid&work_mode=remote&source=itviec&skill=go&salary_min=1000&posted_within=7&page=2&page_size=5&sort=salary_desc")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp JobsListResponse
	decodeBody(t, res.Body, &resp)
	if resp.Page != 2 || resp.PageSize != 5 || resp.Total != 1 || len(resp.Items) != 1 {
		t.Fatalf("list resp = %+v", resp)
	}

	ms.jobsErr = errors.New("boom")
	res, _ = srv.Client().Get(srv.URL + "/api/jobs")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestJobDetailInvalidNotFoundError(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	res, _ := srv.Client().Get(srv.URL + "/api/jobs/abc")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d, want 400", res.StatusCode)
	}

	ms.detailErr = errors.New("no rows in result set")
	res, _ = srv.Client().Get(srv.URL + "/api/jobs/9")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("not found status = %d, want 404", res.StatusCode)
	}

	ms.detailErr = errors.New("other failure")
	res, _ = srv.Client().Get(srv.URL + "/api/jobs/9")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("detail error status = %d, want 500", res.StatusCode)
	}
}

func TestFacetsHappyAndError(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	ms.facets = store.Facets{Cities: []string{"Hanoi"}, Roles: []string{"backend"}}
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

	ms.facetsErr = errors.New("boom")
	res, _ = srv.Client().Get(srv.URL + "/api/facets")
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestCrawlRunsLimitAndError(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "secret")
	ms.runs = []store.CrawlRun{{ID: 1, Source: "itviec", Status: "success"}}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/crawl/runs?limit=5", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	ms.runsErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodGet, "/api/crawl/runs", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
}

func TestCrawlTriggerBranches(t *testing.T) {
	app, _, _, _, mc := newTestApp(t, "secret")
	srv := app.testServer()
	defer srv.Close()

	// locked -> 409
	mc.err = scheduler.ErrLocked
	res, _ := adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{"sources":["x"]}`))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("locked status = %d, want 409", res.StatusCode)
	}
	// generic error -> 500
	mc.err = errors.New("crawl boom")
	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte(`{"sources":["x"]}`))
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error status = %d, want 500", res.StatusCode)
	}
	// bad JSON body -> sources nil -> 200
	mc.err = nil
	res, _ = adminReq(t, srv, http.MethodPost, "/api/crawl/trigger", []byte("not json"))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("bad body status = %d, want 200", res.StatusCode)
	}
}

func TestPipelineStatusAndRetryError(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "secret")
	ms.pipeline = store.PipelineStatus{
		Pending: 1, Done: 2, DailyTokensUsed: 10, DailyTokenBudget: 500,
		LLMUsage: []store.LLMUsage{{Day: time.Now(), Purpose: "extract", Model: "m", PromptTokens: 3, CompletionTokens: 4, Requests: 1}},
	}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/pipeline/status", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var resp PipelineStatusResponse
	decodeBody(t, res.Body, &resp)
	if resp.Done != 2 || len(resp.LLMUsage) != 1 {
		t.Fatalf("pipeline resp = %+v", resp)
	}

	ms.pipelineErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodGet, "/api/pipeline/status", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("pipeline error status = %d, want 500", res.StatusCode)
	}

	ms.retryDeadErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodPost, "/api/pipeline/retry-dead", nil)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("retry error status = %d, want 500", res.StatusCode)
	}
}

func TestSourcesListAndPatch(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "secret")
	ms.sources = []store.SourceConfig{{Source: "itviec", Enabled: true}}
	srv := app.testServer()
	defer srv.Close()

	res, _ := adminReq(t, srv, http.MethodGet, "/api/sources", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", res.StatusCode)
	}
	ms.sourcesErr = errors.New("boom")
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
	// set error
	ms.setSourceErr = errors.New("boom")
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"source":"itviec","enabled":false}`))
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("patch error status = %d, want 500", res.StatusCode)
	}
	// ok
	ms.setSourceErr = nil
	res, _ = adminReq(t, srv, http.MethodPatch, "/api/sources", []byte(`{"source":"itviec","enabled":false}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d, want 200", res.StatusCode)
	}
	if ms.lastSetSource != "itviec" || ms.lastSetSourceEnabled {
		t.Fatalf("set source = %q enabled=%v", ms.lastSetSource, ms.lastSetSourceEnabled)
	}
}

func TestTrendsBranches(t *testing.T) {
	app, ms, _, _, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	// summary default period + nil prev => pct nil
	ms.summary = store.TrendBucket{JobCount: 5}
	res, _ := srv.Client().Get(srv.URL + "/api/trends/summary")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("summary status = %d", res.StatusCode)
	}
	var sum TrendsSummaryResponse
	decodeBody(t, res.Body, &sum)
	if sum.Period != "" && sum.PctChange != nil {
		t.Fatalf("expected nil pct_change, got %v", sum.PctChange)
	}
	ms.summaryErr = errors.New("bad period")
	res, _ = srv.Client().Get(srv.URL + "/api/trends/summary?period=xx")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("summary error status = %d, want 400", res.StatusCode)
	}

	// skills happy + error
	pc := 12.5
	ms.skills = []store.SkillTrend{{Skill: "go", CurrentCount: 9, PrevCount: 8, PctChange: &pc}}
	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills?period=month&limit=5&role=backend&level=senior")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("skills status = %d", res.StatusCode)
	}
	var sk TrendsSkillsResponse
	decodeBody(t, res.Body, &sk)
	if len(sk.Items) != 1 || sk.Items[0].Skill != "go" {
		t.Fatalf("skills = %+v", sk)
	}
	ms.skillsErr = errors.New("bad period")
	res, _ = srv.Client().Get(srv.URL + "/api/trends/skills")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("skills error status = %d, want 400", res.StatusCode)
	}

	// series happy (custom from) + error
	avg := int64(1000)
	ms.series = []store.TrendBucket{{JobCount: 3, AvgSalaryVND: &avg}}
	res, _ = srv.Client().Get(srv.URL + "/api/trends/series?period=week&from=2026-01-01")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("series status = %d", res.StatusCode)
	}
	var series TrendsSeriesResponse
	decodeBody(t, res.Body, &series)
	if len(series.Points) != 1 {
		t.Fatalf("series = %+v", series)
	}
	ms.seriesErr = errors.New("bad period")
	res, _ = srv.Client().Get(srv.URL + "/api/trends/series")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("series error status = %d, want 400", res.StatusCode)
	}
}

func TestCVMatchMissingFileAndBranches(t *testing.T) {
	app, _, mcv, _, _ := newTestApp(t, "")
	srv := app.testServer()
	defer srv.Close()

	// Missing cv file -> 400.
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	w.WriteField("filters", `{}`)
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

	// Invalid multipart -> 400 bad_request.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", strings.NewReader("plain"))
	req.Header.Set("Content-Type", "text/plain")
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad multipart status = %d, want 400", res.StatusCode)
	}

	// Matcher error -> 500.
	mcv.err = errors.New("match boom")
	buf = &bytes.Buffer{}
	w = multipart.NewWriter(buf)
	fw, _ := w.CreateFormFile("cv", "cv.docx")
	fw.Write(minimalDocx())
	w.Close()
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/cv/match", buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, _ = srv.Client().Do(req)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("matcher error status = %d, want 500", res.StatusCode)
	}
}

func TestRecoverMiddleware(t *testing.T) {
	app, _, _, _, _ := newTestApp(t, "")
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
