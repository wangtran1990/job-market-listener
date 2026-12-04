package topdev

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
	jobs, hasNext, err := parseList(list, "https://topdev.vn")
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
	if j.SourceJobID != "td-100" {
		t.Errorf("source_job_id = %q, want %q", j.SourceJobID, "td-100")
	}
	if j.Title != "Backend Developer" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "TechCorp JSC" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Ho Chi Minh" {
		t.Errorf("city = %q", j.City)
	}
	if j.URL != "https://topdev.vn/vieclam-lam-viec/backend-dev-100" {
		t.Errorf("url = %q", j.URL)
	}
	if j.PostedAt == nil || j.PostedAt.Format("2006-01-02") != "2026-12-03" {
		t.Errorf("posted_at = %v", j.PostedAt)
	}

	j2 := jobs[1]
	if j2.SourceJobID != "td-101" {
		t.Errorf("source_job_id = %q, want %q", j2.SourceJobID, "td-101")
	}
	if j2.CompanyRaw != "Công ty Cổ Phần Abc" {
		t.Errorf("company_raw = %q", j2.CompanyRaw)
	}
}

func TestAdapterParseDetail(t *testing.T) {
	detail := readFixture(t, "detail.html")
	j, err := parseDetail(detail)
	if err != nil {
		t.Fatalf("parseDetail: %v", err)
	}
	if j.Title != "Backend Developer" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "TechCorp JSC" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Ho Chi Minh" {
		t.Errorf("city = %q", j.City)
	}
	if j.PostedAt == nil || j.PostedAt.Format("2006-01-02") != "2026-12-03" {
		t.Errorf("posted_at = %v", j.PostedAt)
	}
	if j.Body != "Design and build REST APIs in Go." {
		t.Errorf("body = %q", j.Body)
	}
}

func TestAdapterMalformedNoPanic(t *testing.T) {
	jobs, hasNext, err := parseList("<html>garbage</html>", "https://topdev.vn")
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
