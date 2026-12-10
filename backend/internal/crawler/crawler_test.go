package crawler

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty",
			in:   "   ",
			want: "",
		},
		{
			name: "lowercase scheme host strip fragment and tracking",
			in:   "HTTPS://ITViec.com/it-jobs/golang-dev-123/?utm_source=google&utm_campaign=fall&fbclid=abc&page=2&a=1#apply",
			want: "https://itviec.com/it-jobs/golang-dev-123?a=1&page=2",
		},
		{
			name: "strip ref and src params",
			in:   "https://topdev.vn/detail-jobs/backend-1/?ref=home&src=search",
			want: "https://topdev.vn/detail-jobs/backend-1",
		},
		{
			name: "strip all utm params",
			in:   "https://topcv.vn/tim-viec-lam/x?utm_medium=email&utm_source=newsletter&utm_campaign=x&id=5",
			want: "https://topcv.vn/tim-viec-lam/x?id=5",
		},
		{
			name: "preserve root path slash",
			in:   "https://example.com/",
			want: "https://example.com/",
		},
		{
			name: "strip trailing slash on non-root",
			in:   "https://example.com/jobs/abc/",
			want: "https://example.com/jobs/abc",
		},
		{
			name: "unparseable fallback",
			in:   "  not-a-url  ",
			want: "not-a-url",
		},
		{
			name: "keep non-tracking query order sorted",
			in:   "https://example.com/job?b=2&a=1",
			want: "https://example.com/job?a=1&b=2",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeURL(tc.in); got != tc.want {
				t.Errorf("NormalizeURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeCompany(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty",
			in:   "  ",
			want: "",
		},
		{
			name: "vietnamese tnhh",
			in:   "Công ty TNHH FPT Software",
			want: "fpt software",
		},
		{
			name: "vietnamese co phan",
			in:   "Công Ty Cổ Phần VNG",
			want: "vng",
		},
		{
			name: "english co ltd",
			in:   "NAB Innovation Centre Vietnam Co., Ltd.",
			want: "nab innovation centre vietnam",
		},
		{
			name: "english jsc and punctuation",
			in:   "Tiki Corporation (JSC)",
			want: "tiki",
		},
		{
			name: "diacritics stripped then stop words",
			in:   "Công Ty Cổ Phần FPT",
			want: "fpt",
		},
		{
			name: "only stop words fallback",
			in:   "Company Ltd",
			want: "company ltd",
		},
		{
			name: "mixed case and punctuation",
			in:   "VNG Corporation - Vietnam",
			want: "vng vietnam",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeCompany(tc.in); got != tc.want {
				t.Errorf("NormalizeCompany(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestContentHash(t *testing.T) {
	h1 := ContentHash("Senior Go Engineer", "VNG", "Build backend\n\tservices")
	h2 := ContentHash("  Senior   Go Engineer ", "VNG", "Build   backend services ")
	h3 := ContentHash("Senior Go Engineer", "VNG", "Build frontend services")

	if len(h1) != 64 {
		t.Fatalf("hash length = %d, want 64", len(h1))
	}
	for _, r := range h1 {
		if r < '0' || r > '9' && (r < 'a' || r > 'f') {
			t.Fatalf("hash not lowercase hex: %s", h1)
		}
	}
	if h1 != h2 {
		t.Errorf("whitespace normalization mismatch: %s != %s", h1, h2)
	}
	if h1 == h3 {
		t.Errorf("different bodies produced identical hash: %s", h1)
	}
}

func TestIsChallenge(t *testing.T) {
	tests := []struct {
		name string
		code int
		body string
		want bool
	}{
		{name: "cloudflare 403", code: http.StatusForbidden, body: `<html>cf-chl</html>`, want: true},
		{name: "just a moment 503", code: http.StatusServiceUnavailable, body: `Just a moment`, want: true},
		{name: "captcha 403", code: http.StatusForbidden, body: `captcha verification`, want: true},
		{name: "normal 200", code: http.StatusOK, body: `<html>jobs</html>`, want: false},
		{name: "403 without markers", code: http.StatusForbidden, body: `forbidden`, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.code}
			if got := isChallenge(resp, []byte(tc.body)); got != tc.want {
				t.Errorf("isChallenge(%d,%q) = %v, want %v", tc.code, tc.body, got, tc.want)
			}
		})
	}
}

func TestFetcherWaitPaces(t *testing.T) {
	f := NewFetcher(WithDelays(15*time.Millisecond, 25*time.Millisecond))
	ctx := context.Background()
	start := time.Now()
	if err := f.Wait(ctx); err != nil {
		t.Fatalf("Wait 1: %v", err)
	}
	if err := f.Wait(ctx); err != nil {
		t.Fatalf("Wait 2: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 15*time.Millisecond {
		t.Errorf("Wait too fast: %v (want >= 15ms)", elapsed)
	}
}
