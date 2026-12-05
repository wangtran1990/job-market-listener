package crawler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"job-market-listener/backend/internal/store"
)

func TestResolveURL(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		ref     string
		want    string
		wantErr bool
	}{
		{"relative", "https://itviec.com", "/it-jobs/1", "https://itviec.com/it-jobs/1", false},
		{"same host absolute", "https://itviec.com", "https://itviec.com/x", "https://itviec.com/x", false},
		{"foreign host", "https://itviec.com", "https://evil.com/x", "", true},
		{"bad scheme", "https://itviec.com", "javascript:alert(1)", "", true},
		{"host case-insensitive", "https://itviec.com", "https://ITVIEC.com/x", "https://ITVIEC.com/x", false},
		{"bad base", "://bad", "/x", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveURL(tc.base, tc.ref)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("err=%v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFetchStatusCodes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html>jobs</html>"))
	})
	mux.HandleFunc("/notfound", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	mux.HandleFunc("/err", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0))
	body, ctype, err := f.Fetch(context.Background(), srv.URL+"/ok")
	if err != nil || string(body) != "<html>jobs</html>" || ctype != "text/html" {
		t.Fatalf("ok fetch: body=%q ctype=%q err=%v", body, ctype, err)
	}
	if _, _, err := f.Fetch(context.Background(), srv.URL+"/notfound"); err != nil {
		t.Fatalf("404 fetch err: %v", err)
	}
	if _, _, err := f.Fetch(context.Background(), srv.URL+"/err"); err != nil {
		t.Fatalf("500 fetch err: %v", err)
	}
}

func TestFetchChallengeNoBrowser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("<html>just a moment</html>"))
	}))
	defer srv.Close()
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0))
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected browser fallback error")
	}
}

type stubPage struct {
	html    string
	navErr  error
	waitErr error
	htmlErr error
}

func (p *stubPage) Navigate(string) error { return p.navErr }
func (p *stubPage) WaitLoad() error       { return p.waitErr }
func (p *stubPage) HTML() (string, error) { return p.html, p.htmlErr }
func (p *stubPage) Close() error          { return nil }

type stubBrowser struct {
	page       *stubPage
	newPageErr error
	closed     bool
}

func (b *stubBrowser) Connect() error { return nil }
func (b *stubBrowser) Close() error   { b.closed = true; return nil }
func (b *stubBrowser) NewPage() (page, error) {
	if b.newPageErr != nil {
		return nil, b.newPageErr
	}
	return b.page, nil
}

func TestFetchChallengeViaBrowser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("<html>captcha</html>"))
	}))
	defer srv.Close()

	page := &stubPage{html: "<html>rendered</html>"}
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0))
	f.newBrowser = func() (browser, error) { return &stubBrowser{page: page}, nil }

	body, ctype, err := f.Fetch(context.Background(), srv.URL)
	if err != nil || string(body) != "<html>rendered</html>" || ctype != "text/html" {
		t.Fatalf("browser fetch: body=%q ctype=%q err=%v", body, ctype, err)
	}
}

func TestFetchViaBrowserInitErrorAndClose(t *testing.T) {
	f := NewFetcher(WithDelays(0, 0))
	f.newBrowser = func() (browser, error) { return nil, errors.New("no chromium") }
	if _, _, err := f.fetchViaBrowser(context.Background(), "https://x"); err == nil {
		t.Fatal("expected init error")
	}
	// Close with an initialised browser.
	br := &stubBrowser{page: &stubPage{html: "x"}}
	f.browser = br
	if err := f.Close(); err != nil || !br.closed {
		t.Fatalf("Close: err=%v closed=%v", err, br.closed)
	}
	// Close with no browser.
	if err := NewFetcher().Close(); err != nil {
		t.Fatalf("Close empty: %v", err)
	}
}

func TestFetchRedirectSameHostAllowed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/final", http.StatusFound) })
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("done")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0))
	body, _, err := f.Fetch(context.Background(), srv.URL+"/start")
	if err != nil || string(body) != "done" {
		t.Fatalf("same-host redirect: body=%q err=%v", body, err)
	}
}

func TestFetchRedirectForeignHostBlocked(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("other")) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0))
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected cross-host redirect to be blocked")
	}
}

func TestFetchRedirectLimit(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/next", http.StatusFound) // same host, loops forever
	}))
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0))
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected redirect limit error")
	} else if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWaitEdgeCases(t *testing.T) {
	// min == max -> no jitter branch.
	f := NewFetcher(WithDelays(0, 0))
	if err := f.Wait(context.Background()); err != nil {
		t.Fatalf("Wait no-jitter: %v", err)
	}
	// Cancelled context -> limiter error.
	f2 := NewFetcher(WithDelays(time.Hour, time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f2.Wait(ctx); err == nil {
		t.Fatal("expected context error")
	}
}

type stubSource struct {
	name  string
	crawl func(ctx context.Context, emit func(RawJob) (bool, error)) error
}

func (s stubSource) Name() string { return s.name }
func (s stubSource) Crawl(ctx context.Context, emit func(RawJob) (bool, error)) error {
	return s.crawl(ctx, emit)
}

func TestRunAll(t *testing.T) {
	upsert := func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) {
		switch p.SourceJobID {
		case "new":
			return 1, true, true, nil
		case "skip":
			return 2, false, false, nil
		case "fail":
			return 0, false, false, errors.New("upsert boom")
		}
		return 0, false, false, nil
	}

	emitOne := func(id string) func(ctx context.Context, emit func(RawJob) (bool, error)) error {
		return func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			_, err := emit(RawJob{Source: "s", SourceJobID: id, Title: "t", URL: "https://x/" + id, Body: "b"})
			return err
		}
	}

	sources := []Source{
		stubSource{"a", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			emit(RawJob{Source: "a", SourceJobID: "new", Title: "t", URL: "https://a/1", Body: "b"})
			emit(RawJob{Source: "a", SourceJobID: "skip", Title: "t", URL: "https://a/2", Body: "b"})
			return nil
		}},
		stubSource{"b", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			return errors.New("boom")
		}},
		stubSource{"c", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			panic("kaboom")
		}},
		stubSource{"d", emitOne("fail")},
	}

	res := RunAll(context.Background(), sources, func(r RawJob) (bool, error) { return false, nil }, upsert)
	if len(res) != 4 {
		t.Fatalf("results = %d, want 4", len(res))
	}
	if res[0].Source != "a" || res[0].New != 1 || res[0].Skipped != 1 || res[0].Fetched != 2 || res[0].Error != "" {
		t.Fatalf("res[0] = %+v", res[0])
	}
	if res[1].Error != "boom" || res[1].Failed != 1 {
		t.Fatalf("res[1] = %+v", res[1])
	}
	// Panic is recovered and surfaced via the named return.
	if !strings.Contains(res[2].Error, "panic: kaboom") || res[2].Failed != 1 || res[2].Source != "c" {
		t.Fatalf("res[2] = %+v", res[2])
	}
	if res[3].Error != "upsert boom" || res[3].Failed < 1 {
		t.Fatalf("res[3] = %+v", res[3])
	}
	for i, r := range res {
		if r.Duration <= 0 {
			t.Fatalf("res[%d] duration not set: %+v", i, r)
		}
	}
}

func TestRawJobToPosting(t *testing.T) {
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	p := rawJobToPosting("itviec", RawJob{
		SourceJobID: "x", URL: "HTTPS://Itviec.com/a/?utm_source=z&a=1",
		Title: "Senior Go", CompanyRaw: "Công ty TNHH VNG", City: "HCM",
		Body: "b", PostedAt: &at,
	})
	if p.Source != "itviec" || p.URLNorm != "https://itviec.com/a?a=1" {
		t.Fatalf("posting norm: %+v", p)
	}
	if p.CompanyNorm == nil || *p.CompanyNorm != "vng" || p.City == nil || *p.City != "HCM" {
		t.Fatalf("posting fields: %+v", p)
	}
	if len(p.ContentHash) != 64 {
		t.Fatalf("content hash: %q", p.ContentHash)
	}

	p2 := rawJobToPosting("x", RawJob{URL: "u", Title: "t"})
	if p2.CompanyNorm != nil || p2.City != nil {
		t.Fatalf("empty optional fields should be nil: %+v", p2)
	}
}
