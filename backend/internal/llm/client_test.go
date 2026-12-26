package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func testServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(handler)
}

func TestChatSuccessAndUsage(t *testing.T) {
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("missing bearer header")
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.ResponseFormat == nil || req.ResponseFormat.Type != "json_object" {
			t.Errorf("json mode not set")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(chatResponse{
			Choices: []struct {
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
			}{{Message: struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{Role: "assistant", Content: `{"role":"dev"}`}}},
			Usage: struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				TotalTokens      int64 `json:"total_tokens"`
			}{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		})
	})
	defer srv.Close()

	c := New(srv.URL, "sk-test", 10*time.Second)
	content, usage, err := c.Chat(context.Background(), "m", "sys", "usr", true)
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if content != `{"role":"dev"}` {
		t.Errorf("content = %q", content)
	}
	if usage.PromptTokens != 10 || usage.CompletionTokens != 5 || usage.TotalTokens != 15 || usage.Requests != 1 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChatRetryPreservesRequestBody(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	calls := 0
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls++
		attempt := calls
		bodies = append(bodies, string(raw))
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if attempt == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"rate limited","type":"rate_limit_error"}}`)
			return
		}
		if attempt == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"overloaded","type":"server_error"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(chatResponse{
			Choices: []struct {
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
			}{{Message: struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{Role: "assistant", Content: "ok"}}},
			Usage: struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				TotalTokens      int64 `json:"total_tokens"`
			}{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3},
		})
	})
	defer srv.Close()

	c := New(srv.URL, "sk-test", 10*time.Second)
	c.baseBackoff = 5 * time.Millisecond

	content, usage, err := c.Chat(context.Background(), "m", "sys", "important payload", false)
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if content != "ok" {
		t.Errorf("content = %q", content)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	for i, b := range bodies {
		if !strings.Contains(b, "important payload") {
			t.Errorf("attempt %d lost request body: %q", i+1, b)
		}
		if i > 0 && b != bodies[0] {
			t.Errorf("attempt %d body differed from attempt 1", i+1)
		}
	}
	if usage.TotalTokens != 3 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "5")
	if got := retryAfter(h); got != 5*time.Second {
		t.Errorf("retryAfter(5) = %v, want 5s", got)
	}
	h.Set("Retry-After", "120")
	if got := retryAfter(h); got != maxRetryAfter {
		t.Errorf("retryAfter(120) = %v, want clamped %v", got, maxRetryAfter)
	}
	h.Set("Retry-After", "0")
	if got := retryAfter(h); got != 0 {
		t.Errorf("retryAfter(0) = %v, want 0", got)
	}
	future := time.Now().UTC().Add(10 * time.Second).Format(http.TimeFormat)
	h.Set("Retry-After", future)
	if got := retryAfter(h); got <= 0 || got > 11*time.Second {
		t.Errorf("retryAfter(http-date) = %v, want (0, 11s]", got)
	}
	farFuture := time.Now().UTC().Add(5 * time.Minute).Format(http.TimeFormat)
	h.Set("Retry-After", farFuture)
	if got := retryAfter(h); got != maxRetryAfter {
		t.Errorf("retryAfter(far http-date) = %v, want clamped %v", got, maxRetryAfter)
	}
}

func TestChat401NoRetry(t *testing.T) {
	calls := 0
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid key","type":"invalid_request_error"}}`)
	})
	defer srv.Close()

	c := New(srv.URL, "sk-bad", 10*time.Second)
	_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
	if err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (no retry on 401)", calls)
	}
	if strings.Contains(err.Error(), "sk-bad") || strings.Contains(err.Error(), "Authorization") {
		t.Errorf("error leaks credential: %v", err)
	}
}

func TestErrorRedactsAPIKeyFromBody(t *testing.T) {
	const secret = "sk-super-secret-12345"
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"Incorrect API key provided: `+secret+`","type":"invalid_request_error"}}`)
	})
	defer srv.Close()

	c := New(srv.URL, secret, 10*time.Second)
	_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks API key: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in error, got: %v", err)
	}
}

func TestEmbedBatchAndUsagePromptTokens(t *testing.T) {
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Input) != 2 {
			t.Errorf("input len = %d, want 2", len(req.Input))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(embedResponse{
			Data: []struct {
				Embedding []float32 `json:"embedding"`
			}{{Embedding: []float32{0.1, 0.2}}, {Embedding: []float32{0.3, 0.4}}},
			Usage: struct {
				PromptTokens int64 `json:"prompt_tokens"`
				TotalTokens  int64 `json:"total_tokens"`
			}{PromptTokens: 0, TotalTokens: 7},
		})
	})
	defer srv.Close()

	c := New(srv.URL, "sk-test", 10*time.Second)
	vecs, usage, err := c.Embed(context.Background(), "embed-m", []string{"a", "b"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != 2 || len(vecs[0]) != 2 || vecs[1][1] != 0.4 {
		t.Errorf("vecs = %v", vecs)
	}
	if usage.PromptTokens != 7 || usage.TotalTokens != 7 || usage.Requests != 1 {
		t.Errorf("usage = %+v, want PromptTokens=7 TotalTokens=7 Requests=1", usage)
	}
}

func TestTimeoutNoLeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
			return
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "sk-secret", 50*time.Millisecond)
	_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("error leaks api key: %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "timeout") && !strings.Contains(err.Error(), "context deadline") {
		t.Errorf("unexpected timeout error: %v", err)
	}
}

func TestTrimJSONFence(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", `{"a":1}`, `{"a":1}`},
		{"json fence", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"upper JSON fence", "```JSON\n{\"a\":1}\n```", `{"a":1}`},
		{"bare fence", "```\n{\"a\":1}\n```", `{"a":1}`},
		{"whitespace", "  {\"a\":1}  ", `{"a":1}`},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TrimJSONFence(tc.in); got != tc.want {
				t.Errorf("TrimJSONFence(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestEmbedDimensionsAndMRL(t *testing.T) {
	t.Run("sends dimensions and truncates with L2 normalization", func(t *testing.T) {
		var gotDims int
		srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
			var req embedRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gotDims = req.Dimensions
			vec := make([]float32, 2048)
			for i := range vec {
				vec[i] = float32(i%7 + 1)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(embedResponse{
				Data: []struct {
					Embedding []float32 `json:"embedding"`
				}{{Embedding: vec}},
			})
		})
		defer srv.Close()

		c := New(srv.URL, "sk-test", 10*time.Second).WithEmbeddingDims(1536)
		vecs, _, err := c.Embed(context.Background(), "embed-m", []string{"hello"})
		if err != nil {
			t.Fatalf("Embed: %v", err)
		}
		if gotDims != 1536 {
			t.Fatalf("request dimensions = %d, want 1536", gotDims)
		}
		if len(vecs) != 1 || len(vecs[0]) != 1536 {
			t.Fatalf("len(vecs[0]) = %d, want 1536", len(vecs[0]))
		}
		var sumSq float64
		for _, v := range vecs[0] {
			sumSq += float64(v) * float64(v)
		}
		norm := math.Sqrt(sumSq)
		if math.Abs(norm-1.0) > 1e-5 {
			t.Fatalf("L2 norm = %v, want ~1.0", norm)
		}
	})

	t.Run("error when fewer dims returned", func(t *testing.T) {
		srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(embedResponse{
				Data: []struct {
					Embedding []float32 `json:"embedding"`
				}{{Embedding: make([]float32, 512)}},
			})
		})
		defer srv.Close()

		c := New(srv.URL, "sk-test", 10*time.Second).WithEmbeddingDims(1536)
		_, _, err := c.Embed(context.Background(), "embed-m", []string{"hello"})
		if err == nil || !strings.Contains(err.Error(), "returned 512 dims, expected 1536") {
			t.Fatalf("err = %v, want dims mismatch error", err)
		}
	})

	t.Run("fallback without dimensions on 400 and MRL truncate", func(t *testing.T) {
		var calls int
		var sawDims []bool
		srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_, hasDims := m["dimensions"]
			sawDims = append(sawDims, hasDims)
			w.Header().Set("Content-Type", "application/json")
			if hasDims {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"dimensions unsupported","type":"invalid_request_error"}}`)
				return
			}
			vec := make([]float32, 2048)
			for i := range vec {
				vec[i] = 2.0
			}
			_ = json.NewEncoder(w).Encode(embedResponse{
				Data: []struct {
					Embedding []float32 `json:"embedding"`
				}{{Embedding: vec}},
			})
		})
		defer srv.Close()

		c := New(srv.URL, "sk-test", 10*time.Second).WithEmbeddingDims(1536)
		vecs, _, err := c.Embed(context.Background(), "embed-m", []string{"hello"})
		if err != nil {
			t.Fatalf("Embed fallback failed: %v", err)
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2", calls)
		}
		if len(sawDims) != 2 || !sawDims[0] || sawDims[1] {
			t.Fatalf("sawDims = %v, want [true false]", sawDims)
		}
		if len(vecs) != 1 || len(vecs[0]) != 1536 {
			t.Fatalf("len(vecs[0]) = %d, want 1536", len(vecs[0]))
		}
		var sumSq float64
		for _, v := range vecs[0] {
			sumSq += float64(v) * float64(v)
		}
		if math.Abs(math.Sqrt(sumSq)-1.0) > 1e-5 {
			t.Fatalf("L2 norm = %v, want ~1.0", math.Sqrt(sumSq))
		}
	})

	t.Run("DEGRADED 400 does not trigger dimensions fallback and is non-retryable", func(t *testing.T) {
		var calls int
		srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"title":"Bad Request","detail":"DEGRADED function cannot be invoked"}`)
		})
		defer srv.Close()

		c := New(srv.URL, "sk-test", 10*time.Second).WithEmbeddingDims(1536)
		_, _, err := c.Embed(context.Background(), "embed-m", []string{"hello"})
		if err == nil {
			t.Fatal("expected error")
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1 (no fallback on DEGRADED)", calls)
		}
		if !IsNonRetryable(err) {
			t.Errorf("IsNonRetryable(%v) = false, want true", err)
		}
		if !IsProviderError(err) {
			t.Errorf("IsProviderError(%v) = false, want true", err)
		}
	})
}

func TestExhaustedRetriesPreserveSanitizedBody(t *testing.T) {
	const secret = "sk-leak-check-999"
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var calls int
			srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				_, _ = io.WriteString(w, `{"error":{"message":"quota exhausted for `+secret+`","type":"rate_limit_error"}}`)
			})
			defer srv.Close()

			c := New(srv.URL, secret, 10*time.Second)
			c.baseBackoff = 1 * time.Millisecond
			_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
			if err == nil {
				t.Fatal("expected error")
			}
			if calls != maxRetryAttempts {
				t.Fatalf("calls = %d, want %d", calls, maxRetryAttempts)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret: %v", err)
			}
			if !strings.Contains(err.Error(), "quota exhausted") || !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("expected sanitized body in error, got: %v", err)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != code {
				t.Fatalf("expected APIError status %d, got err=%v", code, err)
			}
			if !IsProviderError(err) {
				t.Errorf("IsProviderError = false, want true")
			}
			if IsNonRetryable(err) {
				t.Errorf("IsNonRetryable = true, want false for %d", code)
			}
		})
	}
}

func TestWithRPMLimitPacesAndRespectsContext(t *testing.T) {
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(chatResponse{
			Choices: []struct {
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
			}{{Message: struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{Role: "assistant", Content: "ok"}}},
		})
	})
	defer srv.Close()

	// 1200 RPM = 20 req/sec -> 50ms between consecutive requests.
	c := New(srv.URL, "sk-test", 5*time.Second).WithRPMLimit(1200)
	start := time.Now()
	if _, _, err := c.Chat(context.Background(), "m", "", "1", false); err != nil {
		t.Fatalf("chat 1: %v", err)
	}
	if _, _, err := c.Chat(context.Background(), "m", "", "2", false); err != nil {
		t.Fatalf("chat 2: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Errorf("RPM limiter did not pace requests: elapsed=%v, want >= 40ms", elapsed)
	}

	// Context cancellation during rate-limit wait returns immediately.
	slow := New(srv.URL, "sk-test", 5*time.Second).WithRPMLimit(1)
	if _, _, err := slow.Chat(context.Background(), "m", "", "1", false); err != nil {
		t.Fatalf("slow chat 1: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := slow.Chat(ctx, "m", "", "2", false); err == nil {
		t.Fatal("expected context error while waiting on RPM limiter")
	}
}

func TestTimeoutErrorWrapping(t *testing.T) {
	t.Run("header timeout wraps clearly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()

		c := New(srv.URL, "sk-secret", 40*time.Millisecond)
		_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if !strings.Contains(err.Error(), "llm request timed out after") {
			t.Fatalf("expected timeout wrapper message, got: %v", err)
		}
		if !IsProviderError(err) {
			t.Errorf("IsProviderError = false, want true")
		}
		if IsNonRetryable(err) {
			t.Errorf("IsNonRetryable = true, want false")
		}
	})

	t.Run("body read timeout wraps clearly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()

		c := New(srv.URL, "sk-secret", 40*time.Millisecond)
		_, _, err := c.Chat(context.Background(), "m", "", "hi", false)
		if err == nil {
			t.Fatal("expected body timeout error")
		}
		if !strings.Contains(err.Error(), "llm request timed out after") {
			t.Fatalf("expected timeout wrapper message, got: %v", err)
		}
		if !IsProviderError(err) {
			t.Errorf("IsProviderError = false, want true")
		}
	})
}

func TestErrorClassifiers(t *testing.T) {
	for _, code := range []int{401, 402, 403, 404} {
		err := &APIError{StatusCode: code, Message: "bad"}
		if !IsNonRetryable(err) {
			t.Errorf("HTTP %d should be non-retryable", code)
		}
		if !IsProviderError(err) {
			t.Errorf("HTTP %d should be provider error", code)
		}
	}
	generic400 := &APIError{StatusCode: 400, Message: "input too long"}
	if IsNonRetryable(generic400) {
		t.Errorf("generic HTTP 400 should not be non-retryable")
	}
	if !IsProviderError(generic400) {
		t.Errorf("generic HTTP 400 should be provider error")
	}
	degraded400 := &APIError{StatusCode: 400, Message: "DEGRADED function cannot be invoked"}
	if !IsNonRetryable(degraded400) || !IsProviderError(degraded400) {
		t.Errorf("HTTP 400 DEGRADED should be non-retryable and provider error")
	}
	for _, code := range []int{429, 500, 502, 503, 504} {
		err := &APIError{StatusCode: code, Message: "transient"}
		if IsNonRetryable(err) {
			t.Errorf("HTTP %d should be retryable", code)
		}
		if !IsProviderError(err) {
			t.Errorf("HTTP %d should be provider error", code)
		}
	}
	degraded500 := &APIError{StatusCode: 500, Message: "DEGRADED function cannot be invoked"}
	if !IsNonRetryable(degraded500) {
		t.Errorf("DEGRADED error should be non-retryable")
	}
	if !IsNonRetryable(ErrEmbeddingDims) || !IsProviderError(ErrEmbeddingDims) {
		t.Errorf("ErrEmbeddingDims should be both non-retryable and provider error")
	}

	var syntaxErr error
	var dummy map[string]any
	syntaxErr = json.Unmarshal([]byte("{bad"), &dummy)
	if IsNonRetryable(syntaxErr) || IsProviderError(syntaxErr) {
		t.Errorf("json syntax error should not be provider/non-retryable error: %v", syntaxErr)
	}
	if IsProviderError(context.Canceled) {
		t.Errorf("context.Canceled should not be a provider error")
	}
}
