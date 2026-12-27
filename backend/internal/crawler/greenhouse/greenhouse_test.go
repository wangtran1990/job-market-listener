package greenhouse

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"job-market-listener/backend/internal/crawler"
)

func TestAdapterCrawlFiltersDoubleUnescapesAndIsolatesErrors(t *testing.T) {
	recentDay := time.Now().UTC().AddDate(0, 0, -5).Truncate(time.Second)
	recentPub := recentDay.Format(time.RFC3339)
	recentUpd := time.Now().UTC().AddDate(0, 0, -4).Truncate(time.Second).Format(time.RFC3339)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/boards/axon/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("content") != "true" {
			t.Errorf("expected content=true query param, got %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{
			"jobs": [
				{
					"id": 5001,
					"title": "Senior Backend Engineer (Go)",
					"company_name": "Axon",
					"first_published": "` + recentPub + `",
					"updated_at": "` + recentUpd + `",
					"location": {"name": "Ho Chi Minh City, Vietnam"},
					"departments": [{"name": "Software Engineering"}],
					"content": "&amp;lt;p&amp;gt;Build &amp;amp; scale Go services&amp;lt;/p&amp;gt;&amp;lt;ul&amp;gt;&amp;lt;li&amp;gt;PostgreSQL&amp;lt;/li&amp;gt;&amp;lt;/ul&amp;gt;"
				},
				{
					"id": 5002,
					"title": "Senior Backend Engineer",
					"first_published": "` + recentPub + `",
					"location": {"name": "Seattle, WA, USA"},
					"departments": [{"name": "Engineering"}],
					"content": "<p>US role</p>"
				},
				{
					"id": 5003,
					"title": "Technical Recruiter",
					"first_published": "` + recentPub + `",
					"location": {"name": "Ho Chi Minh City, Vietnam"},
					"departments": [{"name": "Engineering"}],
					"content": "<p>Recruiting</p>"
				},
				{
					"id": 5004,
					"title": "Stale Legacy Backend Engineer",
					"first_published": "2021-01-10T08:00:00Z",
					"location": {"name": "Ho Chi Minh City, Vietnam"},
					"departments": [{"name": "Engineering"}],
					"content": "<p>Old zombie posting</p>"
				}
			]
		}`))
	})
	mux.HandleFunc("/v1/boards/broken/jobs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f).WithBoards([]string{"broken", "axon"}).WithLogger(logger)
	a.apiBaseURL = srv.URL
	a.webBaseURL = srv.URL

	var got []crawler.RawJob
	if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	}); err != nil {
		t.Fatalf("Crawl should succeed when at least one board succeeds: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d jobs, want 1 (VN + IT + recent only): %+v", len(got), got)
	}

	j := got[0]
	if j.Source != "greenhouse" || j.SourceJobID != "axon:5001" || j.City != "Ho Chi Minh" || j.CompanyRaw != "Axon" {
		t.Errorf("unexpected job: %+v", j)
	}
	if j.URL != srv.URL+"/axon/jobs/5001" {
		t.Errorf("URL = %q, want %s/axon/jobs/5001", j.URL, srv.URL)
	}
	if j.PostedAt == nil || !j.PostedAt.Equal(recentDay) {
		t.Errorf("PostedAt = %v, want %v", j.PostedAt, recentDay)
	}
	if !strings.Contains(j.Body, "Build & scale Go services") || !strings.Contains(j.Body, "PostgreSQL") || strings.Contains(j.Body, "&lt;") {
		t.Errorf("double HTML unescape / StripHTML failed: %q", j.Body)
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "greenhouse board crawl failed") || !strings.Contains(logs, "ats board crawled") {
		t.Errorf("expected WARN + INFO summary logs, got:\n%s", logs)
	}
}

func TestAdapterAllBoardsFailReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f).WithBoards([]string{"bad1", "bad2"}).WithLogger(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	a.apiBaseURL = srv.URL
	a.webBaseURL = srv.URL

	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) { return false, nil })
	if err == nil || !strings.Contains(err.Error(), "all 2 boards failed") {
		t.Fatalf("err = %v, want all boards failed error", err)
	}
}
