package crawler

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
	"golang.org/x/time/rate"

	"job-market-listener/backend/internal/store"
)

// Source is the sole adapter interface for job board crawlers.
type Source interface {
	Name() string
	Crawl(ctx context.Context, emit func(RawJob) (known bool, err error)) error
}

// RawJob represents a single job listing emitted by a crawler adapter.
type RawJob struct {
	Source      string
	SourceJobID string
	URL         string
	Title       string
	CompanyRaw  string
	City        string
	Body        string
	RawPayload  json.RawMessage
	PostedAt    *time.Time
}

var trackingParams = map[string]struct{}{
	"fbclid":     {},
	"gclid":      {},
	"mc_cid":     {},
	"mc_eid":     {},
	"ref":        {},
	"source":     {},
	"src":        {},
	"utm_source": {},
	"utm_medium": {},
}

const (
	// DefaultMaxListPages bounds pagination per source unless overridden via WithMaxListPages.
	DefaultMaxListPages = 50

	defaultUserAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	defaultMinDelay     = 3 * time.Second
	defaultMaxDelay     = 6 * time.Second
	crawlTimeout        = 45 * time.Minute
	browserFetchTimeout = 45 * time.Second
	maxRedirects        = 3
)

var blockedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "This network"
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF Protocol Assignments
	netip.MustParsePrefix("192.0.2.0/24"),  // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"), // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), // Reserved for future use
	netip.MustParsePrefix("fc00::/7"),    // IPv6 ULA
	netip.MustParsePrefix("100::/64"),    // Discard-only
	netip.MustParsePrefix("2001:db8::/32"),
}

// isBlockedIP returns true if ip is nil, invalid, or belongs to loopback, private,
// link-local, multicast, unspecified, CGNAT, IPv6 ULA, or reserved address space.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func isAllowedRemoteIP(ip net.IP, allowLoopback bool) bool {
	if allowLoopback {
		if addr, ok := netip.AddrFromSlice(ip); ok && addr.Unmap().IsLoopback() {
			return true
		}
	}
	return !isBlockedIP(ip)
}

func validateFetchURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("disallowed url scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("url host is required")
	}
	return u, nil
}

var challengeMarkers = []string{
	"cf-chl",
	"just a moment",
	"captcha",
	"cloudflare",
	"access denied",
}

// NormalizeURL canonicalizes a job URL by lowercasing scheme/host, removing fragments
// and common tracking query parameters, sorting remaining params, and trimming trailing slashes.
func NormalizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}

	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""

	if u.Path != "/" {
		u.Path = strings.TrimRight(u.Path, "/")
	}

	q := u.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") {
			q.Del(k)
			continue
		}
		if _, drop := trackingParams[lk]; drop {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()

	return u.String()
}

// ResolveURL resolves ref against base and rejects the result unless it uses
// the http/https scheme and stays on base's host, preventing adapters from
// emitting off-site URLs (SSRF).
func ResolveURL(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", err
	}
	r := b.ResolveReference(u)
	if r.Scheme != "http" && r.Scheme != "https" {
		return "", fmt.Errorf("disallowed scheme %q", r.Scheme)
	}
	if !strings.EqualFold(r.Host, b.Host) {
		return "", fmt.Errorf("host %q outside base %q", r.Host, b.Host)
	}
	return r.String(), nil
}

// companyLegalPhrases are multi-word corporate entity phrases stripped as adjacent token
// sequences (ordered longest-first so compound Vietnamese legal prefixes match cleanly
// without corrupting meaningful words like "cong nghiep" or "phan mem").
var companyLegalPhrases = [][]string{
	{"trach", "nhiem", "huu", "han"},
	{"thuong", "mai", "dich", "vu"},
	{"mot", "thanh", "vien"},
	{"cong", "ty"},
	{"co", "phan"},
	{"joint", "stock"},
	{"tm", "dv"},
}

// companyLegalStopWords are unambiguous single-token legal entity suffixes.
var companyLegalStopWords = map[string]struct{}{
	"cty":          {},
	"tnhh":         {},
	"cp":           {},
	"mtv":          {},
	"ltd":          {},
	"limited":      {},
	"llc":          {},
	"inc":          {},
	"incorporated": {},
	"corp":         {},
	"corporation":  {},
	"jsc":          {},
	"company":      {},
	"co":           {},
}

// vietnameseDiacritics maps accented Vietnamese characters to their ASCII base.
var vietnameseDiacritics = strings.NewReplacer(
	"à", "a", "á", "a", "ạ", "a", "ả", "a", "ã", "a", "ầ", "a", "ấ", "a", "ậ", "a", "ẩ", "a", "ẫ", "a",
	"ằ", "a", "ắ", "a", "ặ", "a", "ẳ", "a", "ẵ", "a",
	"â", "a", "ă", "a",
	"đ", "d",
	"è", "e", "é", "e", "ẹ", "e", "ẻ", "e", "ẽ", "e", "ề", "e", "ế", "e", "ệ", "e", "ể", "e", "ễ", "e", "ê", "e",
	"ì", "i", "í", "i", "ị", "i", "ỉ", "i", "ĩ", "i",
	"ò", "o", "ó", "o", "ọ", "o", "ỏ", "o", "õ", "o", "ồ", "o", "ố", "o", "ộ", "o", "ổ", "o", "ỗ", "o", "ờ", "o", "ớ", "o", "ợ", "o", "ở", "o", "ỡ", "o", "ô", "o", "ơ", "o",
	"ù", "u", "ú", "u", "ụ", "u", "ủ", "u", "ũ", "u", "ừ", "u", "ứ", "u", "ự", "u", "ử", "u", "ữ", "u", "ư", "u",
	"ỳ", "y", "ý", "y", "ỵ", "y", "ỷ", "y", "ỹ", "y",
)

// NormalizeCompany produces a canonical lowercase company key for Tier 2 blocking
// by stripping punctuation, diacritics, and Vietnamese/English corporate legal phrases/suffixes.
func NormalizeCompany(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = vietnameseDiacritics.Replace(s)
	if s == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}

	fields := strings.Fields(b.String())
	kept := make([]string, 0, len(fields))
	for i := 0; i < len(fields); {
		if n := matchLegalPhrase(fields[i:]); n > 0 {
			i += n
			continue
		}
		if _, stop := companyLegalStopWords[fields[i]]; stop {
			i++
			continue
		}
		kept = append(kept, fields[i])
		i++
	}
	if len(kept) == 0 {
		return strings.Join(fields, " ")
	}
	return strings.Join(kept, " ")
}

func matchLegalPhrase(tokens []string) int {
	for _, phrase := range companyLegalPhrases {
		if len(tokens) < len(phrase) {
			continue
		}
		matched := true
		for j, p := range phrase {
			if tokens[j] != p {
				matched = false
				break
			}
		}
		if matched {
			return len(phrase)
		}
	}
	return 0
}

var (
	htmlBlockBreakRe = regexp.MustCompile(`(?i)<\s*(?:br\s*/?|/\s*(?:p|li|div|tr|h[1-6]))\s*>`)
	htmlTagRe        = regexp.MustCompile(`(?s)<[^>]+>`)
)

// StripHTML converts an HTML fragment to clean plain text by replacing block/break tags
// with newlines, stripping remaining tags, unescaping HTML entities, and normalizing whitespace.
func StripHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	s = htmlBlockBreakRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		cleaned := strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
		if cleaned != "" {
			lines = append(lines, cleaned)
		}
	}
	return strings.Join(lines, "\n")
}

// ContentHash returns a 64-char lowercase hex SHA-256 hash of normalized title, company, and body.
func ContentHash(title, company, body string) string {
	h := sha256.New()
	h.Write([]byte(collapseWhitespace(title)))
	h.Write([]byte{'\x00'})
	h.Write([]byte(collapseWhitespace(company)))
	h.Write([]byte{'\x00'})
	h.Write([]byte(collapseWhitespace(body)))
	return hex.EncodeToString(h.Sum(nil))
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func strPtr(s string) *string { return &s }

// browserHandle holds concrete function hooks for a headless browser instance.
type browserHandle struct {
	fetchHTML func(ctx context.Context, rawURL string) (string, error)
	close     func() error
}

// sharedBrowser coordinates lazy browser startup and concurrency-safe shutdown across
// per-source Fetcher clones.
type sharedBrowser struct {
	mu          sync.Mutex
	newBrowser  func() (*browserHandle, error)
	inst        *browserHandle
	initErr     error
	initialized bool
	closed      bool
}

func (sb *sharedBrowser) get() (*browserHandle, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if sb.closed {
		return nil, errors.New("browser already closed")
	}
	if !sb.initialized {
		sb.initialized = true
		if sb.newBrowser == nil {
			sb.initErr = errors.New("no browser constructor provided")
		} else {
			sb.inst, sb.initErr = sb.newBrowser()
		}
	}
	return sb.inst, sb.initErr
}

func (sb *sharedBrowser) close() error {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	sb.closed = true
	if sb.inst == nil {
		return nil
	}
	inst := sb.inst
	sb.inst = nil
	if inst.close != nil {
		return inst.close()
	}
	return nil
}

// Fetcher is an HTTP fetcher with per-source rate limiting (3-6s jitter),
// configurable max list pages, and an optional lazy go-rod browser fallback
// for anti-bot challenges.
type Fetcher struct {
	client        *http.Client
	limiter       *rate.Limiter
	minDelay      time.Duration
	maxDelay      time.Duration
	maxListPages  int
	ua            string
	allowLoopback bool
	browser       *sharedBrowser
	logger        *slog.Logger
}

// FetcherOption configures a Fetcher.
type FetcherOption func(*Fetcher)

// WithLogger sets a custom logger for crawler fetch diagnostics.
func WithLogger(l *slog.Logger) FetcherOption {
	return func(f *Fetcher) {
		if l != nil {
			f.logger = l
		}
	}
}

// WithClient sets a custom HTTP client (useful for tests).
func WithClient(c *http.Client) FetcherOption {
	return func(f *Fetcher) { f.client = c }
}

// withAllowLoopbackForTest permits dialing loopback addresses (127.0.0.1 / ::1)
// in unit tests against httptest.Server. Never enabled in production.
func withAllowLoopbackForTest() FetcherOption {
	return func(f *Fetcher) { f.allowLoopback = true }
}

// WithDelays sets the min/max inter-request delay per source and updates the limiter.
func WithDelays(min, max time.Duration) FetcherOption {
	return func(f *Fetcher) {
		if min < 0 {
			min = 0
		}
		if max < min {
			max = min
		}
		f.minDelay = min
		f.maxDelay = max
		f.limiter = newDelayLimiter(min)
	}
}

// WithMaxListPages sets the per-source list pagination bound.
func WithMaxListPages(n int) FetcherOption {
	return func(f *Fetcher) {
		if n > 0 {
			f.maxListPages = n
		}
	}
}

// WithRealBrowser enables the lazy go-rod + stealth browser fallback using the
// system Chromium (headless, no-sandbox) for anti-bot challenge responses.
func WithRealBrowser() FetcherOption {
	return func(f *Fetcher) {
		f.browser.mu.Lock()
		f.browser.newBrowser = newRealBrowser
		f.browser.mu.Unlock()
	}
}

func newDelayLimiter(min time.Duration) *rate.Limiter {
	if min <= 0 {
		return rate.NewLimiter(rate.Inf, 1)
	}
	return rate.NewLimiter(rate.Every(min), 1)
}

func ssrfSafeTransport(allowLoopback bool) http.RoundTripper {
	tr := &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
		tr.MaxIdleConns = 32
		tr.MaxIdleConnsPerHost = 8
		tr.IdleConnTimeout = 90 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		var verifiedIPs []net.IP
		if ip := net.ParseIP(host); ip != nil {
			if !isAllowedRemoteIP(ip, allowLoopback) {
				return nil, fmt.Errorf("ssrf blocked: disallowed ip %s", ip)
			}
			verifiedIPs = []net.IP{ip}
		} else {
			ipAddrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("dns lookup %q: %w", host, err)
			}
			if len(ipAddrs) == 0 {
				return nil, fmt.Errorf("dns lookup %q returned no addresses", host)
			}
			for _, ia := range ipAddrs {
				if !isAllowedRemoteIP(ia.IP, allowLoopback) {
					return nil, fmt.Errorf("ssrf blocked: host %q resolved to disallowed ip %s", host, ia.IP)
				}
				verifiedIPs = append(verifiedIPs, ia.IP)
			}
		}
		var lastErr error
		for _, ip := range verifiedIPs {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
	return tr
}

// NewFetcher returns a Fetcher with a real browser User-Agent and a rate limiter
// that paces requests to minDelay..maxDelay per source.
func NewFetcher(opts ...FetcherOption) *Fetcher {
	f := &Fetcher{
		ua:           defaultUserAgent,
		minDelay:     defaultMinDelay,
		maxDelay:     defaultMaxDelay,
		maxListPages: DefaultMaxListPages,
		limiter:      newDelayLimiter(defaultMinDelay),
		browser:      &sharedBrowser{},
		logger:       slog.Default(),
	}
	for _, o := range opts {
		o(f)
	}
	if f.client == nil {
		f.client = &http.Client{
			Timeout:   30 * time.Second,
			Transport: ssrfSafeTransport(f.allowLoopback),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				if !strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https") {
					return fmt.Errorf("redirect to disallowed scheme %q", req.URL.Scheme)
				}
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					return fmt.Errorf("redirect to different host %q not allowed", req.URL.Host)
				}
				return nil
			},
		}
	}
	return f
}

// CloneForSource returns a per-source Fetcher with its own independent rate limiter
// while sharing the underlying HTTP client (transport pool) and lazy browser instance.
func (f *Fetcher) CloneForSource() *Fetcher {
	return &Fetcher{
		client:        f.client,
		limiter:       newDelayLimiter(f.minDelay),
		minDelay:      f.minDelay,
		maxDelay:      f.maxDelay,
		maxListPages:  f.maxListPages,
		ua:            f.ua,
		allowLoopback: f.allowLoopback,
		browser:       f.browser,
		logger:        f.logger,
	}
}

func (f *Fetcher) log() *slog.Logger {
	if f != nil && f.logger != nil {
		return f.logger
	}
	return slog.Default()
}

func urlHostPath(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return rawURL
	}
	if u.Path == "" {
		return u.Host + "/"
	}
	return u.Host + u.Path
}

// MaxListPages returns the configured per-source pagination limit.
func (f *Fetcher) MaxListPages() int {
	if f == nil || f.maxListPages <= 0 {
		return DefaultMaxListPages
	}
	return f.maxListPages
}

// Wait paces the next request: rate-limit to minDelay via limiter, then sleep only
// a random jitter in [0, maxDelay-minDelay), avoiding double-sleeping.
func (f *Fetcher) Wait(ctx context.Context) error {
	if err := f.limiter.Wait(ctx); err != nil {
		return err
	}
	extra := f.maxDelay - f.minDelay
	if extra <= 0 {
		return nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(extra)))
	if err != nil {
		return err
	}
	jitter := time.Duration(n.Int64())
	if jitter <= 0 {
		return nil
	}
	t := time.NewTimer(jitter)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Fetch performs a GET with a browser User-Agent. When the response looks like
// an anti-bot challenge (403/503 + challenge markers), it transparently retries
// through the lazy go-rod+stealth browser. Non-challenge HTTP >= 400 returns an error.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	if _, err := validateFetchURL(rawURL); err != nil {
		return nil, "", err
	}
	if err := f.Wait(ctx); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "vi-VN,vi;q=0.9,en;q=0.8")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, "", err
	}

	if isChallenge(resp, body) {
		f.log().Warn("crawler challenge response detected",
			"url", urlHostPath(rawURL),
			"status", resp.StatusCode,
			"bytes", len(body),
			"browser_fallback", true,
		)
		return f.fetchViaBrowser(ctx, rawURL)
	}
	if resp.StatusCode >= 400 {
		f.log().Warn("crawler http error response",
			"url", urlHostPath(rawURL),
			"status", resp.StatusCode,
			"bytes", len(body),
			"browser_fallback", false,
		)
		return nil, "", fmt.Errorf("fetch %s: HTTP %d", rawURL, resp.StatusCode)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// HTTPStatusError is returned by FetchJSON and PostJSON on HTTP >= 400 responses.
type HTTPStatusError struct {
	StatusCode int
	URL        string
	Challenge  bool
}

func (e *HTTPStatusError) Error() string {
	if e == nil {
		return ""
	}
	if e.Challenge {
		return fmt.Sprintf("fetch %s: HTTP %d (challenge)", e.URL, e.StatusCode)
	}
	return fmt.Sprintf("fetch %s: HTTP %d", e.URL, e.StatusCode)
}

// FetchJSON performs a rate-limited, SSRF-safe GET request expecting a JSON response.
func (f *Fetcher) FetchJSON(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	return f.doJSON(ctx, http.MethodGet, rawURL, nil, headers)
}

// PostJSON performs a rate-limited, SSRF-safe POST request with a JSON payload.
func (f *Fetcher) PostJSON(ctx context.Context, rawURL string, payload []byte, headers map[string]string) ([]byte, error) {
	return f.doJSON(ctx, http.MethodPost, rawURL, payload, headers)
}

func (f *Fetcher) doJSON(ctx context.Context, method, rawURL string, payload []byte, headers map[string]string) ([]byte, error) {
	if _, err := validateFetchURL(rawURL); err != nil {
		return nil, err
	}
	if err := f.Wait(ctx); err != nil {
		return nil, err
	}
	var bodyReader io.Reader
	if method == http.MethodPost || len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "vi-VN,vi;q=0.9,en;q=0.8")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	const maxBody = 10 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		if len(body) > maxBody {
			body = body[:maxBody]
		}
		challenge := isChallenge(resp, body)
		f.log().Warn("crawler json http error response",
			"url", urlHostPath(rawURL),
			"status", resp.StatusCode,
			"bytes", len(body),
			"challenge", challenge,
		)
		return nil, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			URL:        rawURL,
			Challenge:  challenge,
		}
	}
	if len(body) > maxBody {
		f.log().Warn("crawler json response exceeded size limit",
			"url", urlHostPath(rawURL),
			"limit_bytes", maxBody,
		)
		return nil, fmt.Errorf("response body exceeded %d byte limit", maxBody)
	}
	return body, nil
}

const minExpectedBrowserHTMLBytes = 512

func (f *Fetcher) fetchViaBrowser(ctx context.Context, rawURL string) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if _, err := validateFetchURL(rawURL); err != nil {
		return nil, "", err
	}
	b, err := f.browser.get()
	if err != nil {
		f.log().Warn("crawler browser fallback init failed",
			"url", urlHostPath(rawURL),
			"error", err,
		)
		return nil, "", fmt.Errorf("browser init: %w", err)
	}
	html, err := b.fetchHTML(ctx, rawURL)
	if err != nil {
		f.log().Warn("crawler browser fallback failed",
			"url", urlHostPath(rawURL),
			"error", err,
		)
		return nil, "", err
	}
	hasChallenge := containsChallengeMarker(html)
	if len(html) < minExpectedBrowserHTMLBytes || hasChallenge {
		f.log().Warn("crawler browser fallback returned suspicious html",
			"url", urlHostPath(rawURL),
			"bytes", len(html),
			"challenge_marker", hasChallenge,
		)
	}
	return []byte(html), "text/html", nil
}

// Close releases the lazy browser if it was initialized. Safe for concurrent calls.
func (f *Fetcher) Close() error {
	if f == nil || f.browser == nil {
		return nil
	}
	return f.browser.close()
}

func containsChallengeMarker(body string) bool {
	s := strings.ToLower(body)
	for _, m := range challengeMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func isChallenge(resp *http.Response, body []byte) bool {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	return containsChallengeMarker(string(body))
}

func isAllowedBrowserRequest(ctx context.Context, u, target *url.URL) bool {
	if u == nil || target == nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if u.Host == "" || !strings.EqualFold(u.Host, target.Host) {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return !isBlockedIP(ip)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if isBlockedIP(a.IP) {
			return false
		}
	}
	return true
}

// newRealBrowser creates a real go-rod browser with stealth evasions.
// It is only invoked lazily on the first challenge response. It uses the
// system Chromium (found via launcher.LookPath) with --no-sandbox so it can run
// as a non-root user inside the container image.
func newRealBrowser() (*browserHandle, error) {
	bin, ok := launcher.LookPath()
	if !ok {
		return nil, errors.New("chromium binary not found in PATH")
	}
	l := launcher.New().NoSandbox(true).Bin(bin)
	u, err := l.Launch()
	if err != nil {
		return nil, fmt.Errorf("launch browser: %w", err)
	}
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		l.Kill()
		return nil, fmt.Errorf("connect browser: %w", err)
	}
	return &browserHandle{
		fetchHTML: func(ctx context.Context, rawURL string) (string, error) {
			targetURL, err := validateFetchURL(rawURL)
			if err != nil {
				return "", err
			}
			fetchCtx, cancel := context.WithTimeout(ctx, browserFetchTimeout)
			defer cancel()

			p, err := stealth.Page(b)
			if err != nil {
				return "", err
			}
			defer func() { _ = p.Close() }()
			p = p.Context(fetchCtx)

			router := p.HijackRequests()
			if err := router.Add("*", "", func(h *rod.Hijack) {
				if !isAllowedBrowserRequest(fetchCtx, h.Request.URL(), targetURL) {
					h.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
					return
				}
				h.ContinueRequest(&proto.FetchContinueRequest{})
			}); err != nil {
				return "", fmt.Errorf("hijack requests: %w", err)
			}
			go router.Run()
			defer func() { _ = router.Stop() }()

			if err := p.Navigate(rawURL); err != nil {
				return "", err
			}
			if err := p.WaitLoad(); err != nil {
				return "", err
			}
			return p.HTML()
		},
		close: b.Close,
	}, nil
}

// RunResult summarizes a single source crawl.
type RunResult struct {
	Source   string
	Fetched  int
	New      int
	Updated  int
	Skipped  int
	Failed   int
	Error    string
	Duration time.Duration
}

// UpsertFunc persists a crawled job posting. isNew=true on first insert,
// changed=true when content_hash differed from the stored value.
type UpsertFunc func(ctx context.Context, p store.JobPosting) (id int64, isNew bool, changed bool, err error)

// RunAll runs every source in its own goroutine, isolated by a per-source
// 45-minute timeout and panic recovery. One failing source never stops the
// others. Returns per-source RunResult in the same order as sources.
func RunAll(ctx context.Context, sources []Source, emit func(RawJob) (known bool, err error), upsert UpsertFunc) []RunResult {
	results := make([]RunResult, len(sources))
	var wg sync.WaitGroup
	for i, s := range sources {
		wg.Add(1)
		go func(idx int, src Source) {
			defer wg.Done()
			results[idx] = RunSource(ctx, src, 0, emit, upsert)
		}(i, s)
	}
	wg.Wait()
	return results
}

// RunSource runs a single source adapter with a 45-minute timeout and panic recovery.
// When runID > 0, LastCrawlRunID is stamped on every upserted posting.
// When upsert != nil, emit returns known = (!isNew && !changed) so adapter early-stop works.
func RunSource(ctx context.Context, s Source, runID int64, emit func(RawJob) (known bool, err error), upsert UpsertFunc) (res RunResult) {
	res = RunResult{Source: s.Name()}
	start := time.Now()
	defer func() {
		res.Duration = time.Since(start)
		if r := recover(); r != nil {
			res.Error = fmt.Sprintf("panic: %v", r)
			res.Failed++
		}
	}()

	sourceCtx, cancel := context.WithTimeout(ctx, crawlTimeout)
	defer cancel()

	emitWrap := func(rj RawJob) (known bool, err error) {
		if upsert != nil {
			p := rawJobToPosting(s.Name(), runID, rj)
			_, isNew, changed, err := upsert(sourceCtx, p)
			if err != nil {
				res.Failed++
				return false, err
			}
			if isNew {
				res.New++
			} else if changed {
				res.Updated++
			} else {
				res.Skipped++
				known = true
			}
		}
		res.Fetched++
		if emit != nil {
			emitKnown, err := emit(rj)
			if err != nil {
				return false, err
			}
			if upsert == nil {
				known = emitKnown
			}
		}
		return known, nil
	}

	if err := s.Crawl(sourceCtx, emitWrap); err != nil {
		res.Error = err.Error()
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			res.Failed++
		}
	}
	return res
}

func rawJobToPosting(source string, runID int64, rj RawJob) store.JobPosting {
	var companyNorm *string
	if rj.CompanyRaw != "" {
		cn := NormalizeCompany(rj.CompanyRaw)
		companyNorm = &cn
	}
	var city *string
	if rj.City != "" {
		city = &rj.City
	}
	var lastRunID *int64
	if runID > 0 {
		id := runID
		lastRunID = &id
	}
	payload := rj.RawPayload
	if len(payload) == 0 {
		b, _ := json.Marshal(struct {
			Title   string `json:"title"`
			Company string `json:"company,omitempty"`
			City    string `json:"city,omitempty"`
			Body    string `json:"body,omitempty"`
		}{
			Title:   rj.Title,
			Company: rj.CompanyRaw,
			City:    rj.City,
			Body:    rj.Body,
		})
		payload = b
	}
	return store.JobPosting{
		Source:         source,
		SourceJobID:    rj.SourceJobID,
		LastCrawlRunID: lastRunID,
		URL:            rj.URL,
		URLNorm:        NormalizeURL(rj.URL),
		ContentHash:    ContentHash(rj.Title, rj.CompanyRaw, rj.Body),
		RawPayload:     payload,
		RawTitle:       rj.Title,
		CompanyRaw:     strPtr(rj.CompanyRaw),
		CompanyNorm:    companyNorm,
		City:           city,
		PostedAt:       rj.PostedAt,
	}
}
