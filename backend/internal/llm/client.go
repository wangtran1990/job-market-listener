package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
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
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func New(baseURL, apiKey string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: timeout},
	}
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
	data, err := json.Marshal(embedRequest{Model: model, Input: texts})
	if err != nil {
		return nil, Usage{}, fmt.Errorf("marshal embed request: %w", err)
	}

	var result embedResponse
	usage, err := c.postJSON(ctx, "/embeddings", data, &result)
	if err != nil {
		return nil, usage, err
	}
	vecs := make([][]float32, 0, len(result.Data))
	for _, d := range result.Data {
		vecs = append(vecs, d.Embedding)
	}
	return vecs, usage, nil
}

func (c *Client) postJSON(ctx context.Context, path string, data []byte, v any) (Usage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return Usage{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.doWithRetry(req)
	if err != nil {
		return Usage{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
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

func (c *Client) doWithRetry(req *http.Request) (*http.Response, error) {
	const maxAttempts = 4
	backoff := 1 * time.Second

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			// Rewind body for retry.
			req.Body = io.NopCloser(bytes.NewReader(mustCopyBytes(req.Body)))
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return nil, err
			}
			continue
		}

		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			drainBody(resp.Body)
			resp.Body.Close()
			retryAfter := retryAfter(resp.Header)
			if retryAfter > 0 {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(retryAfter):
				}
			} else {
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(backoff):
				}
				backoff *= 2
			}
			lastErr = fmt.Errorf("llm: rate limited (429), attempt %d/%d", attempt, maxAttempts)
			continue
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			drainBody(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("llm: server error %d, attempt %d/%d", resp.StatusCode, attempt, maxAttempts)
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(backoff):
			}
			backoff *= 2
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
		return fmt.Errorf("llm: HTTP %d: %s (type=%s)", status, errResp.Error.Message, errResp.Error.Type)
	}
	return fmt.Errorf("llm: HTTP %d", status)
}

func usageFrom(v any) Usage {
	switch m := v.(type) {
	case *chatResponse:
		return Usage{PromptTokens: m.Usage.PromptTokens, CompletionTokens: m.Usage.CompletionTokens, TotalTokens: m.Usage.TotalTokens, Requests: 1}
	case chatResponse:
		return Usage{PromptTokens: m.Usage.PromptTokens, CompletionTokens: m.Usage.CompletionTokens, TotalTokens: m.Usage.TotalTokens, Requests: 1}
	case *embedResponse:
		return Usage{TotalTokens: m.Usage.TotalTokens, Requests: 1}
	case embedResponse:
		return Usage{TotalTokens: m.Usage.TotalTokens, Requests: 1}
	}
	return Usage{}
}

func mustCopyBytes(r io.Reader) []byte {
	b, _ := io.ReadAll(r)
	return b
}

func drainBody(r io.Reader) { io.Copy(io.Discard, r) }

func retryAfter(h http.Header) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		if s, err := time.Parse("Mon, 2 Jan 2006 15:04:05 GMT", v); err == nil {
			return time.Until(s)
		}
	}
	return 0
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
	Model string   `json:"model"`
	Input []string `json:"input"`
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
