package topcv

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
	jobs, hasNext, err := parseList(list, "https://www.topcv.vn")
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
	if j.SourceJobID != "tcv-7" {
		t.Errorf("source_job_id = %q, want %q", j.SourceJobID, "tcv-7")
	}
	if j.Title != "Go Lead" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "Gumi Corporation" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Da Nang" {
		t.Errorf("city = %q", j.City)
	}
	if j.URL != "https://www.topcv.vn/tim-viec-lam/go-lead-7" {
		t.Errorf("url = %q", j.URL)
	}
	if j.PostedAt == nil || j.PostedAt.Format("2006-01-02") != "2026-12-05" {
		t.Errorf("posted_at = %v", j.PostedAt)
	}

	j2 := jobs[1]
	if j2.SourceJobID != "tcv-8" {
		t.Errorf("source_job_id = %q, want %q", j2.SourceJobID, "tcv-8")
	}
	if j2.CompanyRaw != "Công ty TNHH VNG" {
		t.Errorf("company_raw = %q", j2.CompanyRaw)
	}
}

func TestAdapterParseDetail(t *testing.T) {
	detail := readFixture(t, "detail.html")
	j, err := parseDetail(detail)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if j.Title != "Go Lead" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "Gumi Corporation" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Da Nang" {
		t.Errorf("city = %q", j.City)
	}
	if j.PostedAt == nil || j.PostedAt.Format("2006-01-02") != "2026-12-05" {
		t.Errorf("posted_at = %v", j.PostedAt)
	}
	if j.Body != "Lead the backend team." {
		t.Errorf("body = %q", j.Body)
	}
}

func TestAdapterMalformedNoPanic(t *testing.T) {
	jobs, hasNext, err := parseList("<html>garbage</html>", "https://www.topcv.vn")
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

func TestAdapterCrawl(t *testing.T) {
	list := readFixture(t, "list.html")
	empty := readFixture(t, "empty.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RequestURI(), "page=2") {
			w.Write([]byte(empty))
			return
		}
		w.Write([]byte(list))
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0))
	a := New(f)
	a.baseURL = srv.URL

	var got []crawler.RawJob
	err := a.Crawl(context.Background(), func(rj crawler.RawJob) (bool, error) {
		got = append(got, rj)
		return false, nil
	})
	if err != nil {
		t.Fatalf("Crawl: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d jobs, want 2", len(got))
	}
}

func TestAdapterBadDateLeavesPostedAtNil(t *testing.T) {
	html := `<div class="job" data-job-id="1"><h2 class="title"><a href="/job/1">Go Dev</a></h2><div class="company">Co</div><div class="location">HCM</div><time class="date" datetime="not-a-date">bad</time></div>`
	jobs, _, err := parseList(html, "https://www.topcv.vn")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("got %d jobs, want 1", len(jobs))
	}
	if jobs[0].PostedAt != nil {
		t.Fatalf("expected nil PostedAt on invalid date, got %v", jobs[0].PostedAt)
	}
}
