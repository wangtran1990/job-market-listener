package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTimeout      = 60 * time.Second
	defaultBaseBackoff  = 1 * time.Second
	maxRetryAfter       = 30 * time.Second
	maxRetryAttempts    = 4
	maxResponseBodySize = 8 << 20
)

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
		var se *statusError
		if errors.As(err, &se) && se.status == http.StatusBadRequest {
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
				return nil, usage, fmt.Errorf("llm: embedding returned %d dims, expected %d", len(vec), c.embedDims)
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

type statusError struct {
	status int
	err    error
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

func (c *Client) postJSON(ctx context.Context, path string, data []byte, v any) (Usage, error) {
	resp, err := c.doWithRetry(ctx, path, data)
	if err != nil {
		return Usage{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize))
	if err != nil {
		return Usage{}, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Usage{}, &statusError{status: resp.StatusCode, err: c.handleError(resp.StatusCode, raw)}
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
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.apiKey)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return nil, err
			}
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
			drainBody(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("llm: rate limited (429), attempt %d/%d", attempt, maxRetryAttempts)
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
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			drainBody(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("llm: server error %d, attempt %d/%d", resp.StatusCode, attempt, maxRetryAttempts)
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
	return nil, lastErr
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

func (c *Client) handleError(status int, raw []byte) error {
	// Never surface the api key; return a sanitized message.
	var errResp struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &errResp) == nil && errResp.Error.Message != "" {
		msg := errResp.Error.Message
		errType := errResp.Error.Type
		if c.apiKey != "" {
			msg = strings.ReplaceAll(msg, c.apiKey, "[REDACTED]")
			errType = strings.ReplaceAll(errType, c.apiKey, "[REDACTED]")
		}
		return fmt.Errorf("llm: HTTP %d: %s (type=%s)", status, msg, errType)
	}
	return fmt.Errorf("llm: HTTP %d", status)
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
