package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/time/rate"
)

const (
	defaultTimeout      = 60 * time.Second
	defaultBaseBackoff  = 1 * time.Second
	maxRetryAfter       = 30 * time.Second
	maxRetryAttempts    = 4
	maxResponseBodySize = 8 << 20
	maxErrorBodySize    = 64 << 10
	maxErrorSnippetLen  = 256
)

// ErrEmbeddingDims indicates the provider returned fewer embedding dimensions than required.
var ErrEmbeddingDims = errors.New("llm: embedding dimension mismatch")

// APIError is a typed HTTP error returned by an LLM or embedding provider.
type APIError struct {
	StatusCode int
	Message    string
	Type       string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		if e.Type != "" {
			return fmt.Sprintf("llm: HTTP %d: %s (type=%s)", e.StatusCode, e.Message, e.Type)
		}
		return fmt.Sprintf("llm: HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("llm: HTTP %d", e.StatusCode)
}

// IsNonRetryable returns true for configuration, auth, billing, missing-model,
// degraded-function, or embedding dimension shortfall errors that will not resolve by retrying.
func IsNonRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrEmbeddingDims) {
		return true
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized,
			http.StatusPaymentRequired,
			http.StatusForbidden,
			http.StatusNotFound:
			return true
		}
		if strings.Contains(strings.ToLower(apiErr.Message), "degraded function cannot be invoked") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "degraded function cannot be invoked")
}

// IsProviderError returns true for HTTP API errors (4xx/5xx), client timeouts,
// embedding dimension mismatches, and network/transport failures — distinguishing
// provider outages or misconfiguration from malformed LLM JSON output.
func IsProviderError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, ErrEmbeddingDims) {
		return true
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

// Usage tracks token consumption for a single call.
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	Requests         int
}

// Client is a minimal OpenAI-compatible HTTP client.
type Client struct {
	baseURL     string
	apiKey      string
	httpClient  *http.Client
	baseBackoff time.Duration
	embedDims   int
	limiter     *rate.Limiter
}

// New constructs an OpenAI-compatible LLM client with pooled HTTP transport.
func New(baseURL, apiKey string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	var transport http.RoundTripper
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr := dt.Clone()
		tr.MaxIdleConns = 32
		tr.MaxIdleConnsPerHost = 16
		tr.IdleConnTimeout = 90 * time.Second
		transport = tr
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
		baseBackoff: defaultBaseBackoff,
	}
}

// WithEmbeddingDims configures the target embedding dimensionality. When positive,
// Embed sends "dimensions" (falling back once without it on HTTP 400) and applies
// MRL truncation + L2 normalization when the provider returns more dimensions.
func (c *Client) WithEmbeddingDims(dims int) *Client {
	if c == nil {
		return nil
	}
	if dims > 0 {
		c.embedDims = dims
	} else {
		c.embedDims = 0
	}
	return c
}

// WithRPMLimit configures a requests-per-minute rate limit shared across callers
// of this client. A non-positive value disables rate limiting.
func (c *Client) WithRPMLimit(rpm int) *Client {
	if c == nil {
		return nil
	}
	if rpm > 0 {
		c.limiter = rate.NewLimiter(rate.Limit(float64(rpm)/60.0), 1)
	} else {
		c.limiter = nil
	}
	return c
}

// Chat sends a chat completion request. jsonMode requests a JSON object response.
func (c *Client) Chat(ctx context.Context, model, systemPrompt, userPrompt string, jsonMode bool) (string, Usage, error) {
	messages := []chatMessage{}
	if systemPrompt != "" {
		messages = append(messages, chatMessage{Role: "system", Content: systemPrompt})
	}
	messages = append(messages, chatMessage{Role: "user", Content: userPrompt})

	body := chatRequest{
		Model:       model,
		Messages:    messages,
		Temperature: 0.2,
	}
	if jsonMode {
		body.ResponseFormat = &responseFormat{Type: "json_object"}
	}

	data, err := json.Marshal(body)
	if err != nil {
		return "", Usage{}, fmt.Errorf("marshal chat request: %w", err)
	}

	var result chatResponse
	usage, err := c.postJSON(ctx, "/chat/completions", data, &result)
	if err != nil {
		return "", usage, err
	}
	if len(result.Choices) == 0 {
		return "", usage, errors.New("llm: no choices returned")
	}
	return result.Choices[0].Message.Content, usage, nil
}

// Embed returns embeddings for a batch of texts.
func (c *Client) Embed(ctx context.Context, model string, texts []string) ([][]float32, Usage, error) {
	if len(texts) == 0 {
		return nil, Usage{}, nil
	}
	data, err := json.Marshal(embedRequest{Model: model, Input: texts, Dimensions: c.embedDims})
	if err != nil {
		return nil, Usage{}, fmt.Errorf("marshal embed request: %w", err)
	}

	var result embedResponse
	usage, err := c.postJSON(ctx, "/embeddings", data, &result)
	if err != nil && c.embedDims > 0 {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
			!strings.Contains(strings.ToLower(apiErr.Message), "degraded function cannot be invoked") {
			// Some OpenAI-compatible providers reject the optional "dimensions" field with HTTP 400;
			// retry once without it and apply MRL truncation below.
			fallbackData, merr := json.Marshal(embedRequest{Model: model, Input: texts})
			if merr != nil {
				return nil, Usage{}, fmt.Errorf("marshal embed fallback request: %w", merr)
			}
			result = embedResponse{}
			usage, err = c.postJSON(ctx, "/embeddings", fallbackData, &result)
		}
	}
	if err != nil {
		return nil, usage, err
	}
	vecs := make([][]float32, 0, len(result.Data))
	for _, d := range result.Data {
		vec := d.Embedding
		if c.embedDims > 0 {
			if len(vec) < c.embedDims {
				return nil, usage, fmt.Errorf("%w: returned %d dims, expected %d", ErrEmbeddingDims, len(vec), c.embedDims)
			}
			if len(vec) > c.embedDims {
				vec = truncateAndNormalize(vec, c.embedDims)
			}
		}
		vecs = append(vecs, vec)
	}
	return vecs, usage, nil
}

func truncateAndNormalize(vec []float32, dims int) []float32 {
	out := make([]float32, dims)
	copy(out, vec[:dims])
	var sumSq float64
	for _, v := range out {
		fv := float64(v)
		sumSq += fv * fv
	}
	if sumSq > 0 {
		norm := math.Sqrt(sumSq)
		for i, v := range out {
			out[i] = float32(float64(v) / norm)
		}
	}
	return out
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (c *Client) postJSON(ctx context.Context, path string, data []byte, v any) (Usage, error) {
	resp, err := c.doWithRetry(ctx, path, data)
	if err != nil {
		return Usage{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize))
	if err != nil {
		if ctx.Err() == nil && isTimeoutError(err) {
			return Usage{}, fmt.Errorf("llm request timed out after %s: %w", c.httpClient.Timeout, err)
		}
		return Usage{}, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Usage{}, c.handleError(resp.StatusCode, raw)
	}

	if err := json.Unmarshal(raw, v); err != nil {
		return Usage{}, fmt.Errorf("unmarshal response: %w", err)
	}
	return usageFrom(v), nil
}

func (c *Client) doWithRetry(ctx context.Context, path string, bodyBytes []byte) (*http.Response, error) {
	backoff := c.baseBackoff
	if backoff <= 0 {
		backoff = defaultBaseBackoff
	}

	var lastErr error
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		if c.limiter != nil {
			if err := c.limiter.Wait(ctx); err != nil {
				return nil, err
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.apiKey)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			if isTimeoutError(err) {
				return nil, fmt.Errorf("llm request timed out after %s: %w", c.httpClient.Timeout, err)
			}
			lastErr = err
			if attempt < maxRetryAttempts {
				if err := sleepCtx(ctx, backoff); err != nil {
					return nil, err
				}
				backoff *= 2
			}
			continue
		}

		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
			drainBody(resp.Body)
			resp.Body.Close()
			lastErr = c.handleError(resp.StatusCode, raw)
			if attempt < maxRetryAttempts {
				delay := retryAfter(resp.Header)
				if delay <= 0 {
					delay = backoff
					backoff *= 2
				}
				if err := sleepCtx(ctx, delay); err != nil {
					return nil, err
				}
			}
			continue
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
			drainBody(resp.Body)
			resp.Body.Close()
			lastErr = c.handleError(resp.StatusCode, raw)
			if attempt < maxRetryAttempts {
				if err := sleepCtx(ctx, backoff); err != nil {
					return nil, err
				}
				backoff *= 2
			}
			continue
		case http.StatusUnauthorized, http.StatusBadRequest:
			// Never retry 401/400.
			return resp, nil
		default:
			return resp, nil
		}
	}
	return nil, fmt.Errorf("llm: exhausted %d attempts: %w", maxRetryAttempts, lastErr)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) redact(s string) string {
	if c.apiKey != "" {
		s = strings.ReplaceAll(s, c.apiKey, "[REDACTED]")
	}
	return s
}

func sanitizeErrText(s string, maxRunes int) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	clean = strings.TrimSpace(clean)
	if maxRunes <= 0 {
		return clean
	}
	r := []rune(clean)
	if len(r) <= maxRunes {
		return clean
	}
	return string(r[:maxRunes-1]) + "…"
}

func (c *Client) handleError(status int, raw []byte) *APIError {
	// Never surface the api key; return a sanitized typed error.
	var errResp struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &errResp) == nil && errResp.Error.Message != "" {
		msg := sanitizeErrText(c.redact(errResp.Error.Message), maxErrorSnippetLen)
		errType := sanitizeErrText(c.redact(errResp.Error.Type), 80)
		return &APIError{
			StatusCode: status,
			Message:    msg,
			Type:       errType,
		}
	}
	var genericErr struct {
		Detail  string `json:"detail"`
		Message string `json:"message"`
		Title   string `json:"title"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(raw, &genericErr) == nil {
		msg := strings.TrimSpace(genericErr.Detail)
		if msg == "" {
			msg = strings.TrimSpace(genericErr.Message)
		}
		if msg == "" {
			msg = strings.TrimSpace(genericErr.Title)
		}
		if msg != "" {
			return &APIError{
				StatusCode: status,
				Message:    sanitizeErrText(c.redact(msg), maxErrorSnippetLen),
				Type:       sanitizeErrText(c.redact(genericErr.Type), 80),
			}
		}
	}
	if snippet := sanitizeErrText(c.redact(string(raw)), maxErrorSnippetLen); snippet != "" {
		return &APIError{
			StatusCode: status,
			Message:    snippet,
		}
	}
	return &APIError{StatusCode: status}
}

func usageFrom(v any) Usage {
	switch m := v.(type) {
	case *chatResponse:
		return Usage{
			PromptTokens:     m.Usage.PromptTokens,
			CompletionTokens: m.Usage.CompletionTokens,
			TotalTokens:      m.Usage.TotalTokens,
			Requests:         1,
		}
	case chatResponse:
		return Usage{
			PromptTokens:     m.Usage.PromptTokens,
			CompletionTokens: m.Usage.CompletionTokens,
			TotalTokens:      m.Usage.TotalTokens,
			Requests:         1,
		}
	case *embedResponse:
		pt := m.Usage.PromptTokens
		if pt == 0 {
			pt = m.Usage.TotalTokens
		}
		return Usage{PromptTokens: pt, TotalTokens: m.Usage.TotalTokens, Requests: 1}
	case embedResponse:
		pt := m.Usage.PromptTokens
		if pt == 0 {
			pt = m.Usage.TotalTokens
		}
		return Usage{PromptTokens: pt, TotalTokens: m.Usage.TotalTokens, Requests: 1}
	}
	return Usage{}
}

func drainBody(r io.Reader) { _, _ = io.Copy(io.Discard, r) }

// retryAfter parses RFC 9110 Retry-After (integer seconds or HTTP-date), clamped to maxRetryAfter.
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d <= 0 {
			return 0
		}
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	return 0
}

// TrimJSONFence strips leading ```json / ``` fences and trailing ``` from an
// LLM JSON response so it can be unmarshalled safely.
func TrimJSONFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl != -1 {
			header := strings.TrimSpace(s[3:nl])
			if header == "" || strings.EqualFold(header, "json") {
				s = s[nl+1:]
			}
		} else {
			s = strings.TrimPrefix(s, "```json")
			s = strings.TrimPrefix(s, "```JSON")
			s = strings.TrimPrefix(s, "```")
		}
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	return strings.TrimSpace(s)
}

// ----- wire types -----

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Temperature    float64         `json:"temperature"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
}

type embedRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitempty"`
}

type embedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int64 `json:"prompt_tokens"`
		TotalTokens  int64 `json:"total_tokens"`
	} `json:"usage"`
}
