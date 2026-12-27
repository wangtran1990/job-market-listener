package crawler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
		_, _ = w.Write([]byte("<html>jobs</html>"))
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
	if _, _, err := f.Fetch(context.Background(), srv.URL+"/notfound"); err == nil {
		t.Fatal("expected error for 404")
	}
	if _, _, err := f.Fetch(context.Background(), srv.URL+"/err"); err == nil {
		t.Fatal("expected error for 500")
	}
}

func TestFetchChallengeNoBrowser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html>just a moment</html>"))
	}))
	defer srv.Close()
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0))
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected browser fallback error")
	}
}

func TestFetchChallengeViaBrowserAndConcurrentClose(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("<html>captcha</html>"))
	}))
	defer srv.Close()

	var closeCount int
	var mu sync.Mutex
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0))
	f.browser.newBrowser = func() (*browserHandle, error) {
		return &browserHandle{
			fetchHTML: func(ctx context.Context, rawURL string) (string, error) { return "<html>rendered</html>", nil },
			close: func() error {
				mu.Lock()
				closeCount++
				mu.Unlock()
				return nil
			},
		}, nil
	}

	clone := f.CloneForSource()
	body, ctype, err := clone.Fetch(context.Background(), srv.URL)
	if err != nil || string(body) != "<html>rendered</html>" || ctype != "text/html" {
		t.Fatalf("browser fetch: body=%q ctype=%q err=%v", body, ctype, err)
	}

	// Concurrent Close calls must be race-free and close the underlying handle once.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = f.Close()
		}()
	}
	wg.Wait()
	if closeCount != 1 {
		t.Fatalf("closeCount = %d, want 1", closeCount)
	}
}

func TestFetchViaBrowserInitErrorAndClose(t *testing.T) {
	f := NewFetcher(WithDelays(0, 0))
	f.browser.newBrowser = func() (*browserHandle, error) { return nil, errors.New("no chromium") }
	if _, _, err := f.fetchViaBrowser(context.Background(), "https://x"); err == nil {
		t.Fatal("expected init error")
	}
	if err := NewFetcher().Close(); err != nil {
		t.Fatalf("Close empty: %v", err)
	}
}

func TestWithMaxListPagesAndCloneForSource(t *testing.T) {
	f := NewFetcher(WithMaxListPages(7), WithDelays(20*time.Millisecond, 20*time.Millisecond))
	if f.MaxListPages() != 7 {
		t.Fatalf("MaxListPages = %d, want 7", f.MaxListPages())
	}
	c1 := f.CloneForSource()
	c2 := f.CloneForSource()
	if c1.MaxListPages() != 7 || c2.MaxListPages() != 7 {
		t.Fatal("clone did not inherit MaxListPages")
	}
	if c1.limiter == c2.limiter {
		t.Fatal("clones must have independent rate limiters")
	}
	if c1.client != c2.client || c1.browser != c2.browser {
		t.Fatal("clones must share HTTP client and lazy browser handle")
	}
}

func TestFetchRedirectSameHostAllowed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/final", http.StatusFound) })
	mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("done")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0), withAllowLoopbackForTest())
	body, _, err := f.Fetch(context.Background(), srv.URL+"/start")
	if err != nil || string(body) != "done" {
		t.Fatalf("same-host redirect: body=%q err=%v", body, err)
	}
}

func TestFetchRedirectForeignHostBlocked(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("other")) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0), withAllowLoopbackForTest())
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected cross-host redirect to be blocked")
	}
}

func TestFetchRedirectLimit(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/next", http.StatusFound)
	}))
	defer srv.Close()
	f := NewFetcher(WithDelays(0, 0), withAllowLoopbackForTest())
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected redirect limit error")
	} else if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWaitEdgeCases(t *testing.T) {
	f := NewFetcher(WithDelays(0, 0))
	if err := f.Wait(context.Background()); err != nil {
		t.Fatalf("Wait no-jitter: %v", err)
	}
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

func TestRunAllAndEarlyStopKnown(t *testing.T) {
	var sawRunID *int64
	upsert := func(ctx context.Context, p store.JobPosting) (int64, bool, bool, error) {
		if p.LastCrawlRunID != nil {
			id := *p.LastCrawlRunID
			sawRunID = &id
		}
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

	var gotKnownNew, gotKnownSkip bool
	sources := []Source{
		stubSource{"a", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			gotKnownNew, _ = emit(RawJob{Source: "a", SourceJobID: "new", Title: "t", URL: "https://a/1", Body: "b"})
			gotKnownSkip, _ = emit(RawJob{Source: "a", SourceJobID: "skip", Title: "t", URL: "https://a/2", Body: "b"})
			return nil
		}},
		stubSource{"b", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			return errors.New("boom")
		}},
		stubSource{"c", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			panic("kaboom")
		}},
		stubSource{"d", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
			_, err := emit(RawJob{Source: "d", SourceJobID: "fail", Title: "t", URL: "https://d/fail", Body: "b"})
			return err
		}},
	}

	res := RunAll(context.Background(), sources, nil, upsert)
	if len(res) != 4 {
		t.Fatalf("results = %d, want 4", len(res))
	}
	if gotKnownNew || !gotKnownSkip {
		t.Errorf("known flags wrong: new=%v (want false), skip=%v (want true)", gotKnownNew, gotKnownSkip)
	}
	if res[0].Source != "a" || res[0].New != 1 || res[0].Skipped != 1 || res[0].Fetched != 2 || res[0].Error != "" {
		t.Fatalf("res[0] = %+v", res[0])
	}
	if res[1].Error != "boom" || res[1].Failed != 1 {
		t.Fatalf("res[1] = %+v", res[1])
	}
	if !strings.Contains(res[2].Error, "panic: kaboom") || res[2].Failed != 1 || res[2].Source != "c" {
		t.Fatalf("res[2] = %+v", res[2])
	}
	if res[3].Error != "upsert boom" || res[3].Failed < 1 {
		t.Fatalf("res[3] = %+v", res[3])
	}

	// Verify RunSource stamps LastCrawlRunID.
	_ = RunSource(context.Background(), stubSource{"s", func(ctx context.Context, emit func(RawJob) (bool, error)) error {
		_, err := emit(RawJob{Source: "s", SourceJobID: "new", Title: "t", URL: "https://s/1", Body: "b"})
		return err
	}}, 99, nil, upsert)
	if sawRunID == nil || *sawRunID != 99 {
		t.Fatalf("LastCrawlRunID = %v, want 99", sawRunID)
	}
}

func TestRawJobToPosting(t *testing.T) {
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	p := rawJobToPosting("itviec", 42, RawJob{
		SourceJobID: "x", URL: "HTTPS://Itviec.com/a/?utm_source=z&a=1",
		Title: "Senior Go", CompanyRaw: "Công ty TNHH VNG", City: "HCM",
		Body: "Build backend services", PostedAt: &at,
	})
	if p.Source != "itviec" || p.URLNorm != "https://itviec.com/a?a=1" {
		t.Fatalf("posting norm: %+v", p)
	}
	if p.LastCrawlRunID == nil || *p.LastCrawlRunID != 42 {
		t.Fatalf("LastCrawlRunID = %v, want 42", p.LastCrawlRunID)
	}
	if p.CompanyNorm == nil || *p.CompanyNorm != "vng" || p.City == nil || *p.City != "HCM" {
		t.Fatalf("posting fields: %+v", p)
	}
	if len(p.ContentHash) != 64 {
		t.Fatalf("content hash: %q", p.ContentHash)
	}
	var payload map[string]string
	if err := json.Unmarshal(p.RawPayload, &payload); err != nil {
		t.Fatalf("RawPayload should be valid JSON: %v (%s)", err, string(p.RawPayload))
	}
	if payload["body"] != "Build backend services" || payload["title"] != "Senior Go" {
		t.Fatalf("RawPayload content = %+v", payload)
	}

	p2 := rawJobToPosting("x", 0, RawJob{URL: "u", Title: "t"})
	if p2.CompanyNorm != nil || p2.City != nil || p2.LastCrawlRunID != nil {
		t.Fatalf("empty optional fields should be nil: %+v", p2)
	}
}

func TestFetcherWithLoggerDiagnostics(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/bad", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found"))
	})
	mux.HandleFunc("/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html>Just a moment...</html>"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0), WithLogger(logger))
	f.browser.newBrowser = func() (*browserHandle, error) {
		return &browserHandle{
			fetchHTML: func(ctx context.Context, rawURL string) (string, error) {
				return "<html>cf-chl still blocked</html>", nil
			},
			close: func() error { return nil },
		}, nil
	}

	clone := f.CloneForSource()
	if _, _, err := clone.Fetch(context.Background(), srv.URL+"/bad?secret=1"); err == nil {
		t.Fatal("expected 404 error")
	}
	if _, _, err := clone.Fetch(context.Background(), srv.URL+"/challenge"); err != nil {
		t.Fatalf("challenge fallback err: %v", err)
	}

	out := logBuf.String()
	for _, want := range []string{
		"crawler http error response",
		"status=404",
		"browser_fallback=false",
		"crawler challenge response detected",
		"status=403",
		"browser_fallback=true",
		"crawler browser fallback returned suspicious html",
		"challenge_marker=true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in logs, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret=1") {
		t.Errorf("log should emit host+path without query string, got:\n%s", out)
	}
}

func TestFetcherJSONAndPostJSON(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/get", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		if r.Header.Get("Origin") != "https://topdev.vn" {
			t.Errorf("Origin = %q, want https://topdev.vn", r.Header.Get("Origin"))
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/post", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"echo":"` + req["q"].(string) + `"}`))
	})
	mux.HandleFunc("/challenge", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html>Just a moment</html>"))
	})
	mux.HandleFunc("/notfound", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"missing"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	browserCalled := false
	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0), WithLogger(logger))
	f.browser.newBrowser = func() (*browserHandle, error) {
		browserCalled = true
		return nil, errors.New("should not launch browser for json")
	}

	gotGet, err := f.FetchJSON(context.Background(), srv.URL+"/get", map[string]string{"Origin": "https://topdev.vn"})
	if err != nil || string(gotGet) != `{"ok":true}` {
		t.Fatalf("FetchJSON = (%q, %v)", string(gotGet), err)
	}

	gotPost, err := f.PostJSON(context.Background(), srv.URL+"/post", []byte(`{"q":"it"}`), map[string]string{"Origin": "https://www.vietnamworks.com"})
	if err != nil || string(gotPost) != `{"echo":"it"}` {
		t.Fatalf("PostJSON = (%q, %v)", string(gotPost), err)
	}

	_, err = f.FetchJSON(context.Background(), srv.URL+"/challenge", nil)
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusForbidden || !statusErr.Challenge {
		t.Fatalf("challenge err = %v, want HTTPStatusError(403, challenge=true)", err)
	}
	if browserCalled {
		t.Fatal("doJSON must not invoke browser fallback")
	}

	_, err = f.FetchJSON(context.Background(), srv.URL+"/notfound", nil)
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusNotFound || statusErr.Challenge {
		t.Fatalf("404 err = %v, want HTTPStatusError(404, challenge=false)", err)
	}

	// SSRF protection must apply to FetchJSON / PostJSON with default transport.
	ssrfFetcher := NewFetcher(WithDelays(0, 0))
	if _, err := ssrfFetcher.FetchJSON(context.Background(), srv.URL+"/get", nil); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked on FetchJSON, got: %v", err)
	}
	if _, err := ssrfFetcher.PostJSON(context.Background(), srv.URL+"/post", []byte(`{}`), nil); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked on PostJSON, got: %v", err)
	}

	if !strings.Contains(logBuf.String(), "crawler json http error response") {
		t.Errorf("expected WARN log from doJSON, got: %s", logBuf.String())
	}
}

func TestFetcherJSONOversizedBodyReturnsExplicitError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := bytes.Repeat([]byte("a"), 64*1024)
		for written := 0; written <= (10<<20)+64*1024; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	f := NewFetcher(WithClient(srv.Client()), WithDelays(0, 0), WithLogger(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))))
	_, err := f.FetchJSON(context.Background(), srv.URL+"/huge", nil)
	if err == nil || !strings.Contains(err.Error(), "exceeded 10485760 byte limit") {
		t.Fatalf("FetchJSON huge err = %v, want explicit 10 MiB limit error", err)
	}
}
