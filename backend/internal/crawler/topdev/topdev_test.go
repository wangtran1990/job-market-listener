package topdev

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"job-market-listener/backend/internal/crawler"
)

func TestAdapterCrawlPrimaryAndPolymorphicJSON(t *testing.T) {
	var reqPaths []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqPaths = append(reqPaths, r.URL.Path)
		q := r.URL.Query()
		if q.Get("page_size") != "50" || q.Get("locale") != "vi_VN" || q.Get("ordering") != "jobs_new" {
			t.Errorf("unexpected query params: %s", r.URL.RawQuery)
		}
		if q.Get("fields[job]") == "" || q.Get("fields[company]") == "" {
			t.Errorf("missing fields[job] or fields[company]: %s", r.URL.RawQuery)
		}
		if r.Header.Get("Origin") != srv.URL || r.Header.Get("Referer") != srv.URL+"/jobs/search" {
			t.Errorf("unexpected Origin/Referer: %q / %q", r.Header.Get("Origin"), r.Header.Get("Referer"))
		}

		w.Header().Set("Content-Type", "application/json")
		switch q.Get("page") {
		case "1":
			// Deliberately mix Laravel/PHP polymorphic shapes: objects, [] for empty objects,
			// "*" hidden salary, int/bool is_negotiable, string/int IDs, foreign host SSRF.
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"id": 2148851,
						"title": "Senior Go Backend Engineer",
						"slug": "senior-go-backend-engineer-2148851",
						"detail_url": "` + srv.URL + `/detail-jobs/senior-go-backend-engineer-2148851",
						"company": {"display_name": "MBBANK", "website": "https://mbbank.com.vn"},
						"salary": {"is_negotiable": 0, "min": "*", "max": "*", "currency": "VND", "value": "30 - 50 triệu VND"},
						"addresses": {"address_region_array": ["Hà Nội", "Hồ Chí Minh"], "address_region_list": "Hà Nội"},
						"skills_arr": ["Go", "PostgreSQL", "Docker"],
						"job_levels_str": "Senior",
						"job_types_str": "Full-time",
						"contract_types_str": "Permanent",
						"experiences_str": "3+ years",
						"published": {"date": "25-12-2026", "since": "1 ngày trước"},
						"refreshed": [],
						"responsibilities_original": "<p>Design &amp; build Go microservices</p>",
						"requirements_original": "<ul><li>3+ years Go</li><li>PostgreSQL</li></ul>",
						"benefits_v2": [{"title": "Health", "value": "Premium insurance"}]
					},
					{
						"id": "2149002",
						"title": "DevOps Engineer",
						"slug": "devops-engineer",
						"detail_url": "",
						"job_url": "",
						"company": [],
						"salary": {"is_negotiable": 1, "min": "*", "max": "*", "value": "*"},
						"addresses": [],
						"skills_arr": [],
						"skills_str": "Kubernetes, Terraform",
						"published": [],
						"refreshed": {"date": "", "since": "3 giờ trước"},
						"content": "<p>Manage Kubernetes clusters</p>",
						"responsibilities_original": [],
						"requirements_original": null,
						"benefits_original": "<p>13th month salary</p>",
						"benefits_v2": []
					},
					{
						"id": 2149003,
						"title": "Off-host SSRF Job",
						"detail_url": "https://evil.example.com/detail-jobs/evil-2149003",
						"company": {"display_name": "Evil"}
					}
				],
				"meta": {"current_page": 1, "last_page": 2, "total": 4}
			}`))
		case "2":
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"id": 2148851,
						"title": "Senior Go Backend Engineer",
						"detail_url": "` + srv.URL + `/detail-jobs/senior-go-backend-engineer-2148851",
						"company": {"display_name": "MBBANK"}
					},
					{
						"id": 2149004,
						"title": "Frontend React Developer",
						"job_url": "` + srv.URL + `/detail-jobs/frontend-react-2149004",
						"company": "FPT Software",
						"salary": {"is_negotiable": true, "min": 1500, "max": 2500, "currency": "USD", "value": ""},
						"addresses": {"address_region_array": [], "address_region_list": "", "sort_addresses": [{"city": "Đà Nẵng"}]},
						"published": {"date": "2026-12-24"}
					}
				],
				"meta": {"current_page": 2, "last_page": 2, "total": 4}
			}`))
		default:
			t.Errorf("unexpected page %s beyond last_page=2", q.Get("page"))
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		}
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(5))
	a := New(f)
	a.apiBaseURL = srv.URL
	a.webBaseURL = srv.URL

	var got []crawler.RawJob
	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	})
	if err != nil {
		t.Fatalf("Crawl: %v", err)
	}
	if len(reqPaths) != 2 || reqPaths[0] != primarySearchPath || reqPaths[1] != primarySearchPath {
		t.Fatalf("reqPaths = %v, want 2 calls to %s", reqPaths, primarySearchPath)
	}
	if len(got) != 3 {
		t.Fatalf("emitted %d jobs, want 3 (foreign SSRF and duplicate skipped): %+v", len(got), got)
	}

	// Job 0: full fields + DD-MM-YYYY date (25-12-2026 00:00 ICT == 2026-12-24T17:00:00Z).
	j0 := got[0]
	if j0.Source != "topdev" || j0.SourceJobID != "2148851" || j0.CompanyRaw != "MBBANK" || j0.City != "Hà Nội" {
		t.Errorf("unexpected job[0]: %+v", j0)
	}
	if j0.PostedAt == nil || j0.PostedAt.Format("2006-01-02T15:04:05Z") != "2026-12-24T17:00:00Z" {
		t.Errorf("job[0].PostedAt = %v, want 2026-12-24T17:00:00Z (ICT midnight)", j0.PostedAt)
	}
	for _, want := range []string{"Senior", "Full-time", "3+ years", "30 - 50 triệu VND", "Go, PostgreSQL, Docker", "Design & build Go microservices", "3+ years Go", "Health: Premium insurance"} {
		if !strings.Contains(j0.Body, want) {
			t.Errorf("job[0].Body missing %q:\n%s", want, j0.Body)
		}
	}

	// Job 1: polymorphic [] arrays, slug URL fallback, Negotiable salary, relative Vietnamese since.
	j1 := got[1]
	if j1.SourceJobID != "2149002" || j1.URL != srv.URL+"/detail-jobs/devops-engineer-2149002" || j1.CompanyRaw != "" {
		t.Errorf("unexpected job[1]: %+v", j1)
	}
	if j1.PostedAt == nil || time.Since(*j1.PostedAt) < 2*time.Hour || time.Since(*j1.PostedAt) > 4*time.Hour {
		t.Errorf("job[1].PostedAt = %v, want ~3h ago", j1.PostedAt)
	}
	for _, want := range []string{"Salary: Negotiable", "Skills: Kubernetes, Terraform", "Manage Kubernetes clusters", "13th month salary"} {
		if !strings.Contains(j1.Body, want) {
			t.Errorf("job[1].Body missing %q:\n%s", want, j1.Body)
		}
	}

	// Job 2: job_url fallback, string company, numeric min/max salary, sort_addresses city, YYYY-MM-DD date.
	j2 := got[2]
	if j2.SourceJobID != "2149004" || j2.CompanyRaw != "FPT Software" || j2.City != "Đà Nẵng" {
		t.Errorf("unexpected job[2]: %+v", j2)
	}
	if !strings.Contains(j2.Body, "Salary: 1500 - 2500 USD") {
		t.Errorf("job[2].Body missing salary: %s", j2.Body)
	}
	if j2.PostedAt == nil || j2.PostedAt.Format("2006-01-02") != "2026-12-24" {
		t.Errorf("job[2].PostedAt = %v, want 2026-12-24", j2.PostedAt)
	}
}

func TestAdapterFallbackEndpointOn404And403(t *testing.T) {
	for _, failStatus := range []int{http.StatusNotFound, http.StatusForbidden} {
		t.Run(http.StatusText(failStatus), func(t *testing.T) {
			var paths []string
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path+"?page="+r.URL.Query().Get("page"))
				if r.URL.Path == primarySearchPath {
					w.WriteHeader(failStatus)
					_, _ = w.Write([]byte(`{"message":"not available"}`))
					return
				}
				if r.URL.Path == fallbackSearchPath {
					switch r.URL.Query().Get("page") {
					case "1":
						_, _ = w.Write([]byte(`{"data":[{"id":10,"title":"Go Dev","detail_url":"` + srv.URL + `/detail-jobs/go-10","company":{"display_name":"VNG"}}],"meta":{"last_page":2}}`))
					case "2":
						_, _ = w.Write([]byte(`{"data":[{"id":11,"title":"Rust Dev","detail_url":"` + srv.URL + `/detail-jobs/rust-11","company":{"display_name":"FPT"}}],"meta":{"last_page":2}}`))
					}
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(5))
			a := New(f)
			a.apiBaseURL = srv.URL
			a.webBaseURL = srv.URL

			var got []crawler.RawJob
			if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
				got = append(got, rj)
				return false, nil
			}); err != nil {
				t.Fatalf("Crawl: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("got %d jobs, want 2", len(got))
			}
			wantPaths := []string{
				primarySearchPath + "?page=1",
				fallbackSearchPath + "?page=1",
				fallbackSearchPath + "?page=2",
			}
			if strings.Join(paths, ",") != strings.Join(wantPaths, ",") {
				t.Fatalf("paths = %v, want %v", paths, wantPaths)
			}
		})
	}
}

func TestAdapterEarlyStopKnownAndDuplicatePage(t *testing.T) {
	t.Run("stops on all known page", func(t *testing.T) {
		var calls int
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_, _ = w.Write([]byte(`{"data":[{"id":1,"title":"Go","detail_url":"` + srv.URL + `/detail-jobs/go-1","company":{"display_name":"A"}}],"meta":{"last_page":10}}`))
		}))
		defer srv.Close()

		f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
		a := New(f)
		a.apiBaseURL = srv.URL
		a.webBaseURL = srv.URL

		if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) { return true, nil }); err != nil {
			t.Fatalf("Crawl: %v", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})

	t.Run("stops on duplicate page", func(t *testing.T) {
		var calls int
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_, _ = w.Write([]byte(`{"data":[{"id":1,"title":"Go","detail_url":"` + srv.URL + `/detail-jobs/go-1","company":{"display_name":"A"}}],"meta":{"last_page":10}}`))
		}))
		defer srv.Close()

		f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
		a := New(f)
		a.apiBaseURL = srv.URL
		a.webBaseURL = srv.URL

		var count int
		if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
			count++
			return false, nil
		}); err != nil {
			t.Fatalf("Crawl: %v", err)
		}
		if count != 1 || calls != 2 {
			t.Fatalf("count=%d calls=%d, want 1/2", count, calls)
		}
	})
}

func TestParseRelativeSinceVietnamese(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"15 phút trước", 15 * time.Minute},
		{"2 giờ trước", 2 * time.Hour},
		{"3 ngày trước", 72 * time.Hour},
		{"2 tuần trước", 14 * 24 * time.Hour},
		{"1 tháng trước", 30 * 24 * time.Hour},
		{"hôm qua", 24 * time.Hour},
	}
	for _, tc := range tests {
		got := parseRelativeSince(tc.in, now)
		if got == nil {
			t.Fatalf("parseRelativeSince(%q) = nil", tc.in)
		}
		if diff := now.Sub(*got); diff != tc.want {
			t.Errorf("parseRelativeSince(%q) diff = %v, want %v", tc.in, diff, tc.want)
		}
	}
}
