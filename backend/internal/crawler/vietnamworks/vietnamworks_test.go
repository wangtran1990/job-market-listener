package vietnamworks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"job-market-listener/backend/internal/crawler"
)

func TestAdapterCrawlRequestPayloadAndPagination(t *testing.T) {
	var seenPages []int
	var rawBodies []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("Origin") != srv.URL || r.Header.Get("Referer") != srv.URL+"/" {
			t.Errorf("unexpected Origin/Referer: %q / %q", r.Header.Get("Origin"), r.Header.Get("Referer"))
		}
		raw, _ := io.ReadAll(r.Body)
		rawBodies = append(rawBodies, string(raw))

		var req searchRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seenPages = append(seenPages, req.Page)
		if req.HitsPerPage != 50 {
			t.Errorf("hitsPerPage = %d, want 50", req.HitsPerPage)
		}

		w.Header().Set("Content-Type", "application/json")
		switch req.Page {
		case 0:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"code": 200, "nbHits": 3, "nbPages": 2, "page": 0},
				"data": []map[string]any{
					{
						"jobId":            1001,
						"jobTitle":         "Senior Go Engineer",
						"jobUrl":           srv.URL + "/senior-go-engineer-1001-jv",
						"companyName":      "Công Ty Cổ Phần VNG",
						"isAnonymous":      false,
						"approvedOn":       "2026-12-20T09:30:00+07:00",
						"workingLocations": []map[string]string{{"cityName": "Ho Chi Minh", "cityNameVI": "Hồ Chí Minh"}},
						"jobLevel":         "Senior",
						"skills":           []map[string]string{{"skillName": "Golang"}, {"skillName": "PostgreSQL"}},
						"isSalaryVisible":  true,
						"prettySalary":     "2,500 - 3,500 USD",
						"jobDescription":   "<p>Build <b>distributed</b> services</p>",
						"jobRequirement":   "<ul><li>3+ years Go</li><li>SQL</li></ul>",
						"benefits":         []map[string]string{{"benefitName": "Bonus", "benefitValue": "13th month"}},
					},
					{
						"jobId":       1002,
						"jobTitle":    "Anonymous Role",
						"jobUrl":      srv.URL + "/anon-1002-jv",
						"companyName": "Hidden Co",
						"isAnonymous": true,
					},
					{
						"jobId":       1003,
						"jobTitle":    "Client Placeholder Role",
						"jobUrl":      srv.URL + "/client-1003-jv",
						"companyName": "Vietnamworks' Client",
						"isAnonymous": false,
					},
					{
						"jobId":       1004,
						"jobTitle":    "Empty Company Role",
						"jobUrl":      srv.URL + "/empty-1004-jv",
						"companyName": "   ",
						"isAnonymous": false,
					},
					{
						"jobId":       1005,
						"jobTitle":    "Foreign SSRF Job",
						"jobUrl":      "https://evil.example.com/steal-1005-jv",
						"companyName": "Evil Corp",
						"isAnonymous": false,
					},
				},
			})
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"code": 200, "nbHits": 3, "nbPages": 2, "page": 1},
				"data": []map[string]any{
					{
						"jobId":       1001, // duplicate from page 0 -> deduped
						"jobTitle":    "Senior Go Engineer",
						"jobUrl":      srv.URL + "/senior-go-engineer-1001-jv",
						"companyName": "Công Ty Cổ Phần VNG",
						"isAnonymous": false,
					},
					{
						"jobId":            1006,
						"jobTitle":         "Staff Backend Engineer",
						"jobUrl":           "",
						"alias":            "staff-backend-engineer",
						"companyName":      "FPT Software",
						"isAnonymous":      false,
						"onlineOn":         "2026-12-21",
						"workingLocations": []map[string]string{{"cityName": "", "cityNameVI": "Hà Nội"}},
						"isSalaryVisible":  true,
						"salaryMin":        3000,
						"salaryMax":        4500,
						"salaryCurrency":   "USD",
						"jobDescription":   "<p>Design cloud platforms</p>",
					},
				},
			})
		default:
			t.Errorf("unexpected request for page %d beyond nbPages=2", req.Page)
			_ = json.NewEncoder(w).Encode(map[string]any{"meta": map[string]any{"code": 200}, "data": []any{}})
		}
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(5))
	a := New(f)
	a.apiURL = srv.URL + "/search"
	a.webBaseURL = srv.URL

	var got []crawler.RawJob
	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	})
	if err != nil {
		t.Fatalf("Crawl: %v", err)
	}

	if len(seenPages) != 2 || seenPages[0] != 0 || seenPages[1] != 1 {
		t.Fatalf("seenPages = %v, want [0 1]", seenPages)
	}
	// Verify JSON payload includes empty [] slices (not null) and IT filter parentId=5.
	if !strings.Contains(rawBodies[0], `"ranges":[]`) || !strings.Contains(rawBodies[0], `"order":[]`) {
		t.Errorf("expected non-null empty ranges/order arrays in payload: %s", rawBodies[0])
	}
	if !strings.Contains(rawBodies[0], `"field":"jobFunction"`) || !strings.Contains(rawBodies[0], `\"parentId\":5`) {
		t.Errorf("expected IT jobFunction filter in payload: %s", rawBodies[0])
	}

	if len(got) != 2 {
		t.Fatalf("emitted %d jobs, want 2 (anonymous/client/empty/foreign/dup filtered)", len(got))
	}

	j0 := got[0]
	if j0.Source != "vietnamworks" || j0.SourceJobID != "1001" || j0.City != "Ho Chi Minh" || j0.CompanyRaw != "Công Ty Cổ Phần VNG" {
		t.Errorf("unexpected job[0]: %+v", j0)
	}
	if j0.PostedAt == nil || j0.PostedAt.Format("2006-01-02T15:04:05Z") != "2026-12-20T02:30:00Z" {
		t.Errorf("job[0].PostedAt = %v, want 2026-12-20T02:30:00Z", j0.PostedAt)
	}
	for _, want := range []string{"Senior", "2,500 - 3,500 USD", "Golang, PostgreSQL", "Build distributed services", "3+ years Go", "Bonus: 13th month"} {
		if !strings.Contains(j0.Body, want) {
			t.Errorf("job[0].Body missing %q:\n%s", want, j0.Body)
		}
	}

	j1 := got[1]
	if j1.SourceJobID != "1006" || j1.URL != srv.URL+"/staff-backend-engineer-1006-jv" || j1.City != "Hà Nội" {
		t.Errorf("unexpected job[1] (alias fallback & cityNameVI): %+v", j1)
	}
	if j1.PostedAt == nil || j1.PostedAt.Format("2006-01-02") != "2026-12-21" {
		t.Errorf("job[1].PostedAt = %v, want 2026-12-21", j1.PostedAt)
	}
	if !strings.Contains(j1.Body, "3000 - 4500 USD") {
		t.Errorf("job[1].Body missing formatted salary: %s", j1.Body)
	}
}

func TestAdapterCrawlEarlyStopKnownAndDuplicatePage(t *testing.T) {
	t.Run("stops on all known page", func(t *testing.T) {
		var calls int
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"code": 200, "nbPages": 10},
				"data": []map[string]any{
					{"jobId": 1, "jobTitle": "Go Dev", "jobUrl": srv.URL + "/go-1-jv", "companyName": "VNG"},
				},
			})
		}))
		defer srv.Close()

		f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
		a := New(f)
		a.apiURL = srv.URL
		a.webBaseURL = srv.URL

		if err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) { return true, nil }); err != nil {
			t.Fatalf("Crawl: %v", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1 (early stop when all known)", calls)
		}
	})

	t.Run("stops on duplicate page", func(t *testing.T) {
		var calls int
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"code": 200, "nbPages": 10},
				"data": []map[string]any{
					{"jobId": 1, "jobTitle": "Go Dev", "jobUrl": srv.URL + "/go-1-jv", "companyName": "VNG"},
				},
			})
		}))
		defer srv.Close()

		f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
		a := New(f)
		a.apiURL = srv.URL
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

func TestAdapterMetaCodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta": map[string]any{"code": 422, "message": "invalid filter"},
			"data": []any{},
		})
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f)
	a.apiURL = srv.URL
	a.webBaseURL = srv.URL

	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) { return false, nil })
	if err == nil || !strings.Contains(err.Error(), "code=422") {
		t.Fatalf("err = %v, want meta code=422 error", err)
	}
}
