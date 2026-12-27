package ashby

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

func TestAdapterCrawlFiltersSecondaryLocationsAndEscapesSpaceSlug(t *testing.T) {
	recent1 := time.Now().UTC().AddDate(0, 0, -4).Format(time.RFC3339)
	recent2 := time.Now().UTC().AddDate(0, 0, -2).Format(time.RFC3339)

	var sawEscapedPath bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/posting-api/job-board/Infinite%20Lambda" {
			sawEscapedPath = true
			if r.URL.Query().Get("includeCompensation") != "true" {
				t.Errorf("expected includeCompensation=true, got %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{
				"jobs": [
					{
						"id": "uuid-1",
						"title": "Senior Data Engineer",
						"department": "Data Engineering",
						"team": "Platform",
						"location": "London, UK",
						"secondaryLocations": [{"location": "Ho Chi Minh City, Vietnam"}],
						"isRemote": true,
						"workplaceType": "Remote",
						"isListed": true,
						"publishedAt": "` + recent1 + `",
						"jobUrl": "https://evil.example.com/override",
						"descriptionPlain": "Build modern dbt and Snowflake pipelines",
						"compensation": {"compensationTierSummary": "$3,000 - $4,500 USD"}
					},
					{
						"id": "uuid-2",
						"title": "Unlisted Engineer",
						"department": "Engineering",
						"location": "Hanoi, Vietnam",
						"isListed": false,
						"publishedAt": "` + recent1 + `",
						"descriptionPlain": "Should be skipped"
					},
					{
						"id": "uuid-3",
						"title": "Platform SRE",
						"department": "Infrastructure",
						"location": "Hanoi, Vietnam",
						"publishedAt": "` + recent2 + `",
						"jobUrl": "` + srv.URL + `/Infinite%20Lambda/uuid-3",
						"descriptionHtml": "<p>Operate <b>Kubernetes</b> clusters</p>"
					},
					{
						"id": "uuid-4",
						"title": "Marketing Specialist",
						"department": "Marketing",
						"location": "Ho Chi Minh City, Vietnam",
						"publishedAt": "` + recent2 + `",
						"descriptionPlain": "Non-IT"
					},
					{
						"id": "uuid-5",
						"title": "Stale Backend Engineer",
						"department": "Engineering",
						"location": "Ho Chi Minh City, Vietnam",
						"publishedAt": "2022-05-01T00:00:00Z",
						"descriptionPlain": "Old posting >180d"
					}
				]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f).WithBoards([]string{"missing-board", "Infinite Lambda"}).WithLogger(logger)
	a.apiBaseURL = srv.URL
	a.webBaseURL = srv.URL

	var got []crawler.RawJob
	if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	}); err != nil {
		t.Fatalf("Crawl: %v", err)
	}
	if !sawEscapedPath {
		t.Fatal("expected path-escaped board slug /posting-api/job-board/Infinite%20Lambda")
	}
	if len(got) != 2 {
		t.Fatalf("got %d jobs, want 2 (unlisted and non-IT filtered): %+v", len(got), got)
	}

	j0 := got[0]
	if j0.Source != "ashby" || j0.SourceJobID != "Infinite Lambda:uuid-1" || j0.City != "Ho Chi Minh" || j0.CompanyRaw != "Infinite Lambda" {
		t.Errorf("unexpected job[0]: %+v", j0)
	}
	// Off-host jobUrl must fall back to canonical webBaseURL/<slug>/<id>.
	if j0.URL != srv.URL+"/Infinite%20Lambda/uuid-1" {
		t.Errorf("job[0].URL = %q, want canonical fallback on webBaseURL", j0.URL)
	}
	for _, want := range []string{"Workplace: Remote", "Department: Data Engineering / Platform", "Compensation: $3,000 - $4,500 USD", "Build modern dbt and Snowflake pipelines"} {
		if !strings.Contains(j0.Body, want) {
			t.Errorf("job[0].Body missing %q:\n%s", want, j0.Body)
		}
	}

	j1 := got[1]
	if j1.SourceJobID != "Infinite Lambda:uuid-3" || j1.City != "Hanoi" || !strings.Contains(j1.Body, "Operate Kubernetes clusters") {
		t.Errorf("unexpected job[1]: %+v", j1)
	}
	if !strings.Contains(logBuf.String(), "ats board crawled") {
		t.Errorf("expected INFO summary log, got:\n%s", logBuf.String())
	}
}
