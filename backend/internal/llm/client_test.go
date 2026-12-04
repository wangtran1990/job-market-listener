package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
		json.NewEncoder(w).Encode(chatResponse{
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
	if usage.TotalTokens != 15 || usage.Requests != 1 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestChat429Retry(t *testing.T) {
	calls := 0
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls < 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Header().Set("Retry-After", "10ms")
			io.WriteString(w, `{"error":{"message":"rate limited","type":"rate_limit_error"}}`)
			return
		}
		json.NewEncoder(w).Encode(chatResponse{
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
			}{TotalTokens: 3},
		})
	})
	defer srv.Close()

	c := New(srv.URL, "sk-test", 10*time.Second)
	content, usage, err := c.Chat(context.Background(), "m", "", "hi", false)
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if content != "ok" {
		t.Errorf("content = %q", content)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
	_ = usage
}

func TestChat401NoRetry(t *testing.T) {
	calls := 0
	srv := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"invalid key","type":"invalid_request_error"}}`)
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

func TestEmbedBatch(t *testing.T) {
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
		json.NewEncoder(w).Encode(embedResponse{
			Data: []struct {
				Embedding []float32 `json:"embedding"`
			}{{Embedding: []float32{0.1, 0.2}}, {Embedding: []float32{0.3, 0.4}}},
			Usage: struct {
				PromptTokens int64 `json:"prompt_tokens"`
				TotalTokens  int64 `json:"total_tokens"`
			}{TotalTokens: 7},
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
	if usage.TotalTokens != 7 || usage.Requests != 1 {
		t.Errorf("usage = %+v", usage)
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
