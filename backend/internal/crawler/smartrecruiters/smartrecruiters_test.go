package smartrecruiters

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

func TestAdapterCrawlSkipsKnownDetailAndBlocksOffHostRef(t *testing.T) {
	recentNew := time.Now().UTC().AddDate(0, 0, -2).Format(time.RFC3339)
	recentKnown := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339)

	var detailCalls []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/companies/Grab/postings":
			if r.URL.Query().Get("country") != "vn" {
				t.Errorf("expected country=vn query param, got %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{
				"totalFound": 5,
				"offset": 0,
				"limit": 100,
				"content": [
					{
						"id": "job-new-1",
						"name": "Senior Backend Engineer (Go)",
						"ref": "` + srv.URL + `/v1/companies/Grab/postings/job-new-1",
						"releasedDate": "` + recentNew + `",
						"location": {"city": "Ho Chi Minh", "country": "vn", "hybrid": true},
						"company": {"name": "Grab"},
						"department": {"label": "Engineering"},
						"experienceLevel": {"label": "Mid-Senior level"}
					},
					{
						"id": "job-known-2",
						"name": "Staff Data Engineer",
						"ref": "` + srv.URL + `/v1/companies/Grab/postings/job-known-2",
						"releasedDate": "` + recentKnown + `",
						"location": {"city": "Ho Chi Minh", "country": "vn"},
						"company": {"name": "Grab"},
						"department": {"label": "Data"}
					},
					{
						"id": "job-nonit-3",
						"name": "GrabFood Driver Partner",
						"ref": "` + srv.URL + `/v1/companies/Grab/postings/job-nonit-3",
						"releasedDate": "` + recentNew + `",
						"location": {"city": "Ho Chi Minh", "country": "vn"},
						"company": {"name": "Grab"},
						"department": {"label": "Operations"}
					},
					{
						"id": "job-ssrf-4",
						"name": "Cloud Security Engineer",
						"ref": "https://evil.example.com/v1/steal",
						"releasedDate": "` + recentNew + `",
						"location": {"city": "Hanoi", "country": "vn"},
						"company": {"name": "Grab"},
						"department": {"label": "Security"}
					},
					{
						"id": "job-zombie-5",
						"name": "Senior Java Engineer",
						"ref": "` + srv.URL + `/v1/companies/Grab/postings/job-zombie-5",
						"releasedDate": "2019-06-15T10:00:00Z",
						"location": {"city": "Ho Chi Minh", "country": "vn"},
						"company": {"name": "Grab"},
						"department": {"label": "Engineering"}
					}
				]
			}`))
		case strings.HasPrefix(r.URL.Path, "/v1/companies/Grab/postings/"):
			detailCalls = append(detailCalls, r.URL.Path)
			_, _ = w.Write([]byte(`{
				"location": {"city": "Ho Chi Minh", "country": "vn", "hybrid": true},
				"jobAd": {
					"sections": {
						"jobDescription": {"text": "<p>Build high-scale Go services</p>"},
						"qualifications": {"text": "<ul><li>4+ years Go</li><li>Kafka</li></ul>"},
						"additionalInformation": {"text": "<p>Flexible hybrid work</p>"}
					}
				}
			}`))
		case r.URL.Path == "/v1/companies/BrokenCo/postings":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	var skippedIDs []string

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f).
		WithBoards([]string{"BrokenCo", "Grab"}).
		WithLogger(logger).
		WithSkipKnown(func(sourceJobID string, releasedAt *time.Time) bool {
			if sourceJobID == "Grab:job-known-2" {
				skippedIDs = append(skippedIDs, sourceJobID)
				return true
			}
			return false
		})
	a.apiBaseURL = srv.URL
	a.webBaseURL = srv.URL

	var got []crawler.RawJob
	if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	}); err != nil {
		t.Fatalf("Crawl: %v", err)
	}

	if len(detailCalls) != 1 || detailCalls[0] != "/v1/companies/Grab/postings/job-new-1" {
		t.Fatalf("detailCalls = %v, want only job-new-1 (known/non-IT/SSRF/zombie skipped before detail fetch)", detailCalls)
	}
	if len(skippedIDs) != 1 || skippedIDs[0] != "Grab:job-known-2" {
		t.Fatalf("skippedIDs = %v, want [Grab:job-known-2]", skippedIDs)
	}
	if len(got) != 1 {
		t.Fatalf("got %d jobs, want 1", len(got))
	}
	j := got[0]
	if j.Source != "smartrecruiters" || j.SourceJobID != "Grab:job-new-1" || j.CompanyRaw != "Grab" || j.City != "Ho Chi Minh" {
		t.Errorf("unexpected job: %+v", j)
	}
	if j.URL != srv.URL+"/Grab/job-new-1" {
		t.Errorf("URL = %q", j.URL)
	}
	for _, want := range []string{"Workplace: Hybrid", "Level: Mid-Senior level", "Build high-scale Go services", "4+ years Go", "Flexible hybrid work"} {
		if !strings.Contains(j.Body, want) {
			t.Errorf("Body missing %q:\n%s", want, j.Body)
		}
	}
	if !strings.Contains(logBuf.String(), "ats board crawled") {
		t.Errorf("expected INFO board summary log, got:\n%s", logBuf.String())
	}
}
