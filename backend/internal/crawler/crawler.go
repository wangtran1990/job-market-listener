package crawler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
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
	defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	defaultMinDelay  = 3 * time.Second
	defaultMaxDelay  = 6 * time.Second
	crawlTimeout     = 45 * time.Minute
	maxRedirects     = 3
)

// MaxListPages bounds pagination per source. Exposed as a var so the CLI can
// override it (default keeps prior behavior).
var MaxListPages = 50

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

var companyLegalStopWords = map[string]struct{}{
	"cong": {}, "công": {},
	"ty":   {},
	"tnhh": {},
	"co":   {}, "cổ": {},
	"phan": {}, "phần": {},
	"cp":  {},
	"mtv": {},
	"tm":  {}, "dv": {},
	"ltd": {}, "limited": {},
	"llc": {},
	"inc": {}, "incorporated": {},
	"corp": {}, "corporation": {},
	"jsc":     {},
	"company": {},
	"joint":   {}, "stock": {},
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
// by stripping punctuation, diacritics, and common Vietnamese/English corporate entity words.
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
	for _, f := range fields {
		if _, stop := companyLegalStopWords[f]; stop {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		return strings.Join(fields, " ")
	}
	return strings.Join(kept, " ")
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

// Fetcher is a shared HTTP fetcher with per-source rate limiting (3-6s jitter)
// and an optional lazy go-rod browser fallback for anti-bot challenges.
type Fetcher struct {
	client   *http.Client
	limiter  *rate.Limiter
	minDelay time.Duration
	maxDelay time.Duration
	ua       string

	browserOnce sync.Once
	newBrowser  func() (browser, error)
	browser     browser
	browserErr  error
}

// browser abstracts *rod.Browser so tests can stub Chromium without launching it.
type browser interface {
	Connect() error
	Close() error
	NewPage() (page, error)
}

// page abstracts *rod.Page.
type page interface {
	Navigate(string) error
	WaitLoad() error
	HTML() (string, error)
	Close() error
}

// FetcherOption configures a Fetcher.
type FetcherOption func(*Fetcher)

// WithClient sets a custom HTTP client (useful for tests).
func WithClient(c *http.Client) FetcherOption {
	return func(f *Fetcher) { f.client = c }
}

// WithDelays sets the min/max inter-request delay per source.
func WithDelays(min, max time.Duration) FetcherOption {
	return func(f *Fetcher) {
		f.minDelay = min
		f.maxDelay = max
	}
}

// WithRealBrowser enables the lazy go-rod + stealth browser fallback using the
// system Chromium (headless, no-sandbox) for anti-bot challenge responses.
func WithRealBrowser() FetcherOption {
	return func(f *Fetcher) { f.newBrowser = newRealBrowser }
}

// NewFetcher returns a Fetcher with a real browser User-Agent and a rate limiter
// that paces requests to minDelay..maxDelay per source.
func NewFetcher(opts ...FetcherOption) *Fetcher {
	f := &Fetcher{
		client: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					return fmt.Errorf("redirect to different host %q not allowed", req.URL.Host)
				}
				return nil
			},
		},
		ua:       defaultUserAgent,
		minDelay: defaultMinDelay,
		maxDelay: defaultMaxDelay,
		limiter:  rate.NewLimiter(rate.Every(defaultMinDelay), 1),
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

// Wait paces the next request: rate-limit to minDelay, then sleep a random
// jitter up to maxDelay-minDelay, yielding 3-6s spacing by default.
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
	t := time.NewTimer(f.minDelay + time.Duration(n.Int64()))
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
// through the lazy go-rod+stealth browser.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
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
		return f.fetchViaBrowser(ctx, rawURL)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func (f *Fetcher) fetchViaBrowser(ctx context.Context, rawURL string) ([]byte, string, error) {
	b, err := f.browserInst()
	if err != nil {
		return nil, "", fmt.Errorf("browser init: %w", err)
	}
	p, err := b.NewPage()
	if err != nil {
		return nil, "", err
	}
	defer p.Close()
	if err := p.Navigate(rawURL); err != nil {
		return nil, "", err
	}
	if err := p.WaitLoad(); err != nil {
		return nil, "", err
	}
	html, err := p.HTML()
	if err != nil {
		return nil, "", err
	}
	return []byte(html), "text/html", nil
}

func (f *Fetcher) browserInst() (browser, error) {
	f.browserOnce.Do(func() {
		if f.newBrowser == nil {
			f.browserErr = errors.New("no browser constructor provided")
			return
		}
		f.browser, f.browserErr = f.newBrowser()
	})
	return f.browser, f.browserErr
}

// Close releases the lazy browser if it was initialized.
func (f *Fetcher) Close() error {
	if f.browser != nil {
		return f.browser.Close()
	}
	return nil
}

func isChallenge(resp *http.Response, body []byte) bool {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	s := strings.ToLower(string(body))
	for _, m := range challengeMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// newRealBrowser creates a real go-rod browser with stealth evasions.
// It is only invoked lazily on the first challenge response. It uses the
// system Chromium (found via launcher.LookPath) with --no-sandbox so it can run
// as a non-root user inside the container image.
func newRealBrowser() (browser, error) {
	l := launcher.New().NoSandbox(true)
	if bin, ok := launcher.LookPath(); ok {
		l = l.Bin(bin)
	}
	u := l.MustLaunch()
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		return nil, err
	}
	return &rodBrowser{b: b}, nil
}

// rodBrowser wraps *rod.Browser, applying stealth on each new page.
type rodBrowser struct {
	b *rod.Browser
}

func (r *rodBrowser) Connect() error { return r.b.Connect() }
func (r *rodBrowser) Close() error   { return r.b.Close() }

func (r *rodBrowser) NewPage() (page, error) {
	p, err := stealth.Page(r.b)
	if err != nil {
		return nil, err
	}
	return &rodPage{p: p}, nil
}

// rodPage wraps *rod.Page.
type rodPage struct {
	p *rod.Page
}

func (r *rodPage) Navigate(u string) error { return r.p.Navigate(u) }
func (r *rodPage) WaitLoad() error         { return r.p.WaitLoad() }
func (r *rodPage) HTML() (string, error)   { return r.p.HTML() }
func (r *rodPage) Close() error            { return r.p.Close() }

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
// others. Returns per-source RunResult in the same order as sources. The
// emit callback returns known=true when a job already existed; adapters use
// consecutive known results to stop pagination early.
func RunAll(ctx context.Context, sources []Source, emit func(RawJob) (known bool, err error), store UpsertFunc) []RunResult {
	results := make([]RunResult, len(sources))
	var wg sync.WaitGroup
	for i, s := range sources {
		wg.Add(1)
		go func(idx int, src Source) {
			defer wg.Done()
			results[idx] = runSource(ctx, src, emit, store)
		}(i, s)
	}
	wg.Wait()
	return results
}

func runSource(ctx context.Context, s Source, emit func(RawJob) (known bool, err error), store UpsertFunc) (res RunResult) {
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
		if store != nil {
			p := rawJobToPosting(s.Name(), rj)
			_, isNew, changed, err := store(sourceCtx, p)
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
			}
		}
		res.Fetched++
		if emit != nil {
			return emit(rj)
		}
		return false, nil
	}

	if err := s.Crawl(sourceCtx, emitWrap); err != nil {
		res.Error = err.Error()
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			res.Failed++
		}
	}
	return res
}

func rawJobToPosting(source string, rj RawJob) store.JobPosting {
	var companyNorm *string
	if rj.CompanyRaw != "" {
		cn := NormalizeCompany(rj.CompanyRaw)
		companyNorm = &cn
	}
	var city *string
	if rj.City != "" {
		city = &rj.City
	}
	return store.JobPosting{
		Source:      source,
		SourceJobID: rj.SourceJobID,
		URL:         rj.URL,
		URLNorm:     NormalizeURL(rj.URL),
		ContentHash: ContentHash(rj.Title, rj.CompanyRaw, rj.Body),
		RawPayload:  rj.RawPayload,
		RawTitle:    rj.Title,
		CompanyRaw:  strPtr(rj.CompanyRaw),
		CompanyNorm: companyNorm,
		City:        city,
		PostedAt:    rj.PostedAt,
	}
}
