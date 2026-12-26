package crawler

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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
			in:   "https://vietnamworks.com/tim-viec-lam/x?utm_medium=email&utm_source=newsletter&utm_campaign=x&id=5",
			want: "https://vietnamworks.com/tim-viec-lam/x?id=5",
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
		{
			name: "preserves cong nghiep after cong ty co phan",
			in:   "CÔNG TY CỔ PHẦN VẬT TƯ CÔNG NGHIỆP Á CHÂU",
			want: "vat tu cong nghiep a chau",
		},
		{
			name: "preserves phan mem after cong ty co phan",
			in:   "Công Ty Cổ Phần Phần Mềm FPT",
			want: "phan mem fpt",
		},
		{
			name: "strips full vietnamese legal phrases",
			in:   "Công ty Trách Nhiệm Hữu Hạn Một Thành Viên TM DV Ánh Dương",
			want: "anh duong",
		},
		{
			name: "strips joint stock phrase only when adjacent",
			in:   "Vietnam Joint Stock Commercial Bank",
			want: "vietnam commercial bank",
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

func TestStripHTML(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "   ", want: ""},
		{name: "plain text", in: "Build   Go\tservices", want: "Build Go services"},
		{
			name: "paragraphs breaks lists and entities",
			in:   "<h3>Requirements</h3><p>Build &amp; scale<br/>Go &lt;1.27&gt; services</p><ul><li>PostgreSQL</li><li>Redis</li></ul><div>  Extra   spaces  </div>",
			want: "Requirements\nBuild & scale\nGo <1.27> services\nPostgreSQL\nRedis\nExtra spaces",
		},
		{
			name: "table rows and blank lines",
			in:   "<table><tr><td>Role</td><td>Backend</td></tr></table><br><br><p>Apply now</p>",
			want: "Role Backend\nApply now",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripHTML(tc.in); got != tc.want {
				t.Errorf("StripHTML(%q) =\n%q\nwant:\n%q", tc.in, got, tc.want)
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

func TestIsBlockedIP(t *testing.T) {
	tests := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"192.168.1.10", true},
		{"169.254.169.254", true},
		{"::ffff:169.254.169.254", true},
		{"fe80::1", true},
		{"100.64.0.1", true},
		{"0.0.0.0", true},
		{"0.1.2.3", true},
		{"224.0.0.1", true},
		{"ff02::1", true},
		{"fc00::1", true},
		{"fd12:3456:789a::1", true},
		{"192.0.2.1", true},
		{"198.18.0.1", true},
		{"240.0.0.1", true},
		{"2001:db8::1", true},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"2606:4700:4700::1111", false},
	}
	for _, tc := range tests {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("failed to parse IP %q", tc.ip)
		}
		if got := isBlockedIP(ip); got != tc.blocked {
			t.Errorf("isBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}
	if !isBlockedIP(nil) {
		t.Error("isBlockedIP(nil) = false, want true")
	}
}

func TestFetcherSSRFBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret metadata"))
	}))
	defer srv.Close()

	// Default NewFetcher must block loopback/private IPs without dialing.
	f := NewFetcher(WithDelays(0, 0))
	if _, _, err := f.Fetch(context.Background(), srv.URL); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error for loopback httptest server, got: %v", err)
	}
	// Hostname resolving to loopback (localhost) must also be blocked via DNS dialer check.
	localhostURL := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	if _, _, err := f.Fetch(context.Background(), localhostURL); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error for localhost DNS resolution, got: %v", err)
	}
	// Link-local metadata endpoint must also be blocked even with allowLoopback test helper.
	fTest := NewFetcher(WithDelays(0, 0), withAllowLoopbackForTest())
	if _, _, err := fTest.Fetch(context.Background(), "http://169.254.169.254/latest/meta-data/"); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error for 169.254.169.254, got: %v", err)
	}
	// Non-http/https scheme must be rejected.
	if _, _, err := f.Fetch(context.Background(), "file:///etc/passwd"); err == nil || !strings.Contains(err.Error(), "disallowed url scheme") {
		t.Fatalf("expected disallowed url scheme error, got: %v", err)
	}
}
