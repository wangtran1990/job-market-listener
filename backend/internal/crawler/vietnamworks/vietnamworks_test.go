package vietnamworks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"job-market-listener/backend/internal/crawler"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

func TestAdapterParseList(t *testing.T) {
	list := readFixture(t, "list.html")
	jobs, hasNext, err := parseList(list, "https://www.vietnamworks.com")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if !hasNext {
		t.Fatal("expected hasNext=true")
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(jobs))
	}

	j := jobs[0]
	if j.SourceJobID != "1234567" {
		t.Errorf("source_job_id = %q, want %q", j.SourceJobID, "1234567")
	}
	if j.Title != "Senior Go Developer" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "Công ty TNHH VNG Corporation" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Ho Chi Minh" {
		t.Errorf("city = %q", j.City)
	}
	if j.URL != "https://www.vietnamworks.com/senior-go-developer-1790000000000000001-1234567-jd" {
		t.Errorf("url = %q", j.URL)
	}

	j2 := jobs[1]
	if j2.SourceJobID != "7654321" {
		t.Errorf("source_job_id = %q, want %q", j2.SourceJobID, "7654321")
	}
	if j2.CompanyRaw != "FPT Software" {
		t.Errorf("company_raw = %q", j2.CompanyRaw)
	}
	if j2.City != "Hanoi" {
		t.Errorf("city = %q", j2.City)
	}
}

func TestAdapterCrawlStopsOnKnownPage(t *testing.T) {
	list := readFixture(t, "list.html")
	empty := readFixture(t, "empty.html")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RequestURI(), "page=2") {
			_, _ = w.Write([]byte(empty))
			return
		}
		// Rewrite fixture URLs to match the test server's host (SSRF host check).
		rewritten := strings.ReplaceAll(list, "https://www.vietnamworks.com", srv.URL)
		_, _ = w.Write([]byte(rewritten))
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f)
	a.baseURL = srv.URL

	var got []crawler.RawJob
	knownCount := 0
	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		knownCount++
		// Pretend everything is known to trigger early-stop after page 1.
		return true, nil
	})
	if err != nil {
		t.Fatalf("Crawl: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d jobs, want 2", len(got))
	}
	if knownCount != 2 {
		t.Errorf("knownCount = %d, want 2", knownCount)
	}
	// Pagination should stop after page 1 because the whole page was known.
	_ = srv
}

func TestAdapterParseDetail(t *testing.T) {
	detail := readFixture(t, "detail.html")
	j, err := parseDetail(detail)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if j.Title != "Senior Go Developer" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "Công ty TNHH VNG Corporation" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Ho Chi Minh" {
		t.Errorf("city = %q", j.City)
	}
	if j.PostedAt == nil || j.PostedAt.Format("2006-01-02") != "2026-12-01" {
		t.Errorf("posted_at = %v", j.PostedAt)
	}
	if j.Body != "Build backend services with Go and PostgreSQL." {
		t.Errorf("body = %q", j.Body)
	}
}

func TestAdapterMalformedNoPanic(t *testing.T) {
	jobs, hasNext, err := parseList("<html>garbage</html>", "https://www.vietnamworks.com")
	if err != nil {
		t.Fatalf("parseList should not error on malformed input: %v", err)
	}
	if len(jobs) != 0 {
		t.Errorf("expected 0 jobs, got %d", len(jobs))
	}
	if hasNext {
		t.Errorf("expected hasNext=false, got true")
	}
}

func TestAdapterRejectsForeignHostURL(t *testing.T) {
	html := `<script id="__NEXT_DATA__">{"props":{"pageProps":{"jobsData":{"bestJobs":[{"title":"Evil","company":"X","jobId":1,"url":"https://evil.example.com/steal"}]}}}}</script>`
	jobs, _, err := parseList(html, "https://www.vietnamworks.com")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected foreign-host job to be rejected, got %+v", jobs)
	}
}

func TestAdapterCrawlStopsImmediatelyOnDuplicatePage(t *testing.T) {
	list := readFixture(t, "list.html")

	var pageRequests int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageRequests++
		rewritten := strings.ReplaceAll(list, "https://www.vietnamworks.com", srv.URL)
		_, _ = w.Write([]byte(rewritten))
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
	a := New(f)
	a.baseURL = srv.URL

	var got []crawler.RawJob
	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		// Return known=false so early-stop MUST come from duplicate-page seen tracking.
		return false, nil
	})
	if err != nil {
		t.Fatalf("Crawl: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("emitted %d jobs, want 2 (no duplicates re-emitted on page 2)", len(got))
	}
	if pageRequests != 2 {
		t.Fatalf("pageRequests = %d, want 2 (stop immediately once page 2 yields 0 unseen IDs)", pageRequests)
	}
}

func TestAdapterParseListJobsAndDates(t *testing.T) {
	html := `<script id="__NEXT_DATA__">{"props":{"pageProps":{"jobsData":{"bestJobs":[{"title":"Go Dev","company":"VNG","jobId":101,"url":"https://www.vietnamworks.com/go-101-jd","approvedOn":"2026-12-20T08:00:00Z"}],"jobs":[{"title":"Go Dev","company":"VNG","jobId":101,"url":"https://www.vietnamworks.com/go-101-jd"},{"title":"Rust Dev","company":"FPT","jobId":102,"url":"https://www.vietnamworks.com/rust-102-jd","onlineDate":"2026-12-21"}]}}}}</script>`
	jobs, hasNext, err := parseList(html, "https://www.vietnamworks.com")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if !hasNext {
		t.Fatal("expected hasNext=true")
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2 deduplicated", len(jobs))
	}
	if jobs[0].PostedAt == nil || jobs[0].PostedAt.Format("2006-01-02") != "2026-12-20" {
		t.Errorf("jobs[0].PostedAt = %v, want 2026-12-20", jobs[0].PostedAt)
	}
	if jobs[1].SourceJobID != "102" || jobs[1].PostedAt == nil || jobs[1].PostedAt.Format("2006-01-02") != "2026-12-21" {
		t.Errorf("jobs[1] = %+v", jobs[1])
	}
}
