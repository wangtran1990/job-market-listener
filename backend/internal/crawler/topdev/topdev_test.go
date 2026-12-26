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
	if j.SourceJobID != "2148851" {
		t.Errorf("source_job_id = %q, want %q", j.SourceJobID, "2148851")
	}
	if j.Title != "Agentic Engineer (Python/Go/C/C++ Backend & AI Agents) - Khối Công nghệ thông tin (2026TD450887)" {
		t.Errorf("title = %q", j.Title)
	}
	if j.CompanyRaw != "MBBANK" {
		t.Errorf("company_raw = %q", j.CompanyRaw)
	}
	if j.City != "Hà Nội" {
		t.Errorf("city = %q", j.City)
	}
	if j.URL != "https://topdev.vn/viec-lam/agentic-engineer-python-go-c-c-backend-ai-agents-khoi-cong-nghe-thong-tin-2026td450887-mbbank-2148851" {
		t.Errorf("url = %q", j.URL)
	}

	j2 := jobs[1]
	if j2.SourceJobID != "2149001" {
		t.Errorf("source_job_id = %q, want %q", j2.SourceJobID, "2149001")
	}
	if j2.Title != "Senior Go Backend & Cloud" {
		t.Errorf("title = %q", j2.Title)
	}
	if j2.CompanyRaw != "FPT Software" {
		t.Errorf("company_raw = %q", j2.CompanyRaw)
	}
	if j2.City != "Hồ Chí Minh" {
		t.Errorf("city = %q", j2.City)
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
	var reqURIs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqURIs = append(reqURIs, r.URL.RequestURI())
		if strings.Contains(r.URL.RequestURI(), "page=2") {
			_, _ = w.Write([]byte(empty))
			return
		}
		_, _ = w.Write([]byte(list))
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
	if len(reqURIs) == 0 || reqURIs[0] != "/viec-lam/tim-kiem?page=1" {
		t.Fatalf("reqURIs = %v, want first=/viec-lam/tim-kiem?page=1 (no keyword=go filter)", reqURIs)
	}
}

func TestAdapterCrawlStopsOnDuplicatePage(t *testing.T) {
	list := readFixture(t, "list.html")
	var pageRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pageRequests++
		_, _ = w.Write([]byte(list))
	}))
	defer srv.Close()

	f := crawler.NewFetcher(crawler.WithClient(srv.Client()), crawler.WithDelays(0, 0), crawler.WithMaxListPages(10))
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
	if pageRequests != 2 {
		t.Fatalf("pageRequests = %d, want 2 (early stop on repeated page)", pageRequests)
	}
}

func TestAdapterParseListNextDataFallback(t *testing.T) {
	htmlDoc := `<!doctype html><html><body>
<script id="__NEXT_DATA__" type="application/json">{
  "props": {
    "pageProps": {
      "initialData": {
        "data": [
          {
            "id": 3001001,
            "title": "Platform Engineer (Kubernetes/Go)",
            "detail_url": "/viec-lam/platform-engineer-3001001?src=search",
            "company": {"display_name": "TechCorp VN"},
            "addresses": {"address_region_list": ["Hồ Chí Minh"]}
          },
          {
            "id": 3001002,
            "title": "Evil Foreign Job",
            "detail_url": "https://evil.example.com/viec-lam/evil-3001002",
            "company": "EvilCo"
          },
          {
            "id": 3001003,
            "title": "Golang Interview Guide 2026",
            "url": "/blog/golang-interview-guide-3001003"
          }
        ]
      }
    }
  }
}</script>
</body></html>`

	jobs, hasNext, err := parseList(htmlDoc, "https://topdev.vn")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if !hasNext {
		t.Fatal("expected hasNext=true")
	}
	if len(jobs) != 1 {
		t.Fatalf("got %d jobs, want 1 (foreign host rejected)", len(jobs))
	}
	if jobs[0].SourceJobID != "3001001" || jobs[0].Title != "Platform Engineer (Kubernetes/Go)" ||
		jobs[0].CompanyRaw != "TechCorp VN" || jobs[0].City != "Hồ Chí Minh" ||
		jobs[0].URL != "https://topdev.vn/viec-lam/platform-engineer-3001001" {
		t.Errorf("unexpected job: %+v", jobs[0])
	}
}

func TestAdapterParseListClassAgnosticFallback(t *testing.T) {
	htmlDoc := `<!doctype html><html><body>
<article class="new-card-v2">
  <h3><a class="totally-new-class" href="/viec-lam/senior-backend-engineer-445566?ref=list"><span>Senior Backend Engineer</span></a></h3>
  <a href="/nha-tuyen-dung/vng-corp">VNG Corp</a>
</article>
<article class="new-card-v2">
  <a href="https://topdev.vn/viec-lam/data-engineer-445567">Data Engineer</a><span>FPT Smart Cloud</span>
</article>
<a href="https://evil.example.com/viec-lam/phish-999999">Phishing Job</a>
<a href="/blog/go-tips-123">Blog Post</a>
</body></html>`

	jobs, hasNext, err := parseList(htmlDoc, "https://topdev.vn")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	if !hasNext {
		t.Fatal("expected hasNext=true")
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2: %+v", len(jobs), jobs)
	}
	if jobs[0].SourceJobID != "445566" || jobs[0].Title != "Senior Backend Engineer" ||
		jobs[0].CompanyRaw != "VNG Corp" || jobs[0].URL != "https://topdev.vn/viec-lam/senior-backend-engineer-445566" {
		t.Errorf("unexpected job[0]: %+v", jobs[0])
	}
	if jobs[1].SourceJobID != "445567" || jobs[1].Title != "Data Engineer" ||
		jobs[1].CompanyRaw != "FPT Smart Cloud" || jobs[1].URL != "https://topdev.vn/viec-lam/data-engineer-445567" {
		t.Errorf("unexpected job[1]: %+v", jobs[1])
	}
}
