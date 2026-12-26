package cv

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"job-market-listener/backend/internal/llm"
	"job-market-listener/backend/internal/store"
)

type fakeCVLLM struct {
	mu          sync.Mutex
	srv         *httptest.Server
	chatCalls   int
	embedCalls  int
	active      int32
	maxActive   int32
	extractResp string
	matchResp   string
	failExtract bool
	failMatch   bool
	embedDelay  time.Duration
	lastMatchIn string
}

func newFakeCVLLM(t *testing.T) (*fakeCVLLM, *llm.Client) {
	t.Helper()
	f := &fakeCVLLM{
		extractResp: `{"roles":["Backend Engineer"],"level":"Senior","skills":["go","postgres"]}`,
		matchResp:   `{"match_score": 80, "match_reasons":["skills match"], "skill_gaps":["docker"], "cv_suggestions":["add docker"]}`,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat/completions":
			var req struct {
				Model    string `json:"model"`
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			v := atomic.AddInt32(&f.active, 1)
			for {
				cur := atomic.LoadInt32(&f.maxActive)
				if v <= cur || atomic.CompareAndSwapInt32(&f.maxActive, cur, v) {
					break
				}
			}
			defer atomic.AddInt32(&f.active, -1)

			f.mu.Lock()
			f.chatCalls++
			isExtract := req.Model == "extract-m"
			fail := (isExtract && f.failExtract) || (!isExtract && f.failMatch)
			resp := f.matchResp
			if isExtract {
				resp = f.extractResp
			} else if len(req.Messages) > 0 {
				f.lastMatchIn = req.Messages[len(req.Messages)-1].Content
			}
			f.mu.Unlock()

			time.Sleep(5 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"boom","type":"invalid_request_error"}}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": resp}}},
				"usage":   map[string]int64{"prompt_tokens": 6, "completion_tokens": 4, "total_tokens": 10},
			})
		case "/embeddings":
			f.mu.Lock()
			f.embedCalls++
			delay := f.embedDelay
			f.mu.Unlock()
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":  []map[string]any{{"embedding": []float32{0.1, 0.2, 0.3}}},
				"usage": map[string]int64{"prompt_tokens": 5, "total_tokens": 5},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f, llm.New(f.srv.URL, "sk-test", 5*time.Second)
}

func mkCandidate(id int64, title, company, city string, skills []string, sim float32) store.CVMatchCandidate {
	now := time.Now()
	return store.CVMatchCandidate{
		ID:         id,
		Title:      title,
		CompanyRaw: company,
		City:       &city,
		Skills:     skills,
		VectorSim:  sim,
		PostedAt:   &now,
	}
}

// ----- tests -----

func TestParseDOCXMultipleParagraphs(t *testing.T) {
	data, err := makeDocx([]string{"Hello world", "Second paragraph"}, nil)
	if err != nil {
		t.Fatalf("makeDocx: %v", err)
	}
	text, err := ParseCV(context.Background(), data)
	if err != nil {
		t.Fatalf("ParseCV: %v", err)
	}
	if !strings.Contains(text, "Hello world") || !strings.Contains(text, "Second paragraph") {
		t.Errorf("parsed text = %q", text)
	}
}

func TestParseDOCXMalformed(t *testing.T) {
	_, err := ParseCV(context.Background(), []byte("PK\x03\x04not a real zip"))
	if err == nil {
		t.Fatal("expected error for malformed docx")
	}
}

func TestParseRejectsUnknownMagicBytes(t *testing.T) {
	_, err := ParseCV(context.Background(), []byte("not a cv file"))
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported error, got %v", err)
	}
}

func TestParsePDFScanRejected(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	text, err := ParseCV(context.Background(), minimalPDF())
	if err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatalf("expected too short error, got text=%q err=%v", text, err)
	}
}

func TestParseCVTempFileCleanup(t *testing.T) {
	before := countTempPDFs()
	data, _ := makeDocx([]string{"just a cleanup check"}, nil)
	for i := 0; i < 10; i++ {
		if _, err := ParseCV(context.Background(), data); err != nil {
			t.Fatalf("ParseCV: %v", err)
		}
	}
	if after := countTempPDFs(); after > before {
		t.Errorf("temp pdf files leaked: before=%d after=%d", before, after)
	}
}

func TestParseDOCXSecurityLimits(t *testing.T) {
	t.Run("rejects >256 zip entries", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for i := 0; i <= docxMaxZipEntries; i++ {
			f, err := zw.Create(fmt.Sprintf("file_%04d.txt", i))
			if err != nil {
				t.Fatalf("create entry %d: %v", i, err)
			}
			_, _ = f.Write([]byte("x"))
		}
		f, _ := zw.Create("word/document.xml")
		_, _ = f.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>ok</w:t></w:r></w:p></w:body></w:document>`))
		_ = zw.Close()

		_, err := ParseCV(context.Background(), buf.Bytes())
		if err == nil || !strings.Contains(err.Error(), "too many zip entries") {
			t.Fatalf("expected too many zip entries error, got: %v", err)
		}
	})

	t.Run("rejects XML depth >128", func(t *testing.T) {
		var doc strings.Builder
		for i := 0; i < docxMaxXMLDepth+5; i++ {
			doc.WriteString("<a>")
		}
		for i := 0; i < docxMaxXMLDepth+5; i++ {
			doc.WriteString("</a>")
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("word/document.xml")
		_, _ = f.Write([]byte(doc.String()))
		_ = zw.Close()

		_, err := ParseCV(context.Background(), buf.Bytes())
		if err == nil || !strings.Contains(err.Error(), "max XML depth") {
			t.Fatalf("expected max XML depth error, got: %v", err)
		}
	})

	t.Run("rejects document.xml exceeding uncompressed cap", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("word/document.xml")
		_, _ = f.Write([]byte(`<w:document><!--`))
		chunk := bytes.Repeat([]byte("A"), 64*1024)
		for written := 0; written <= docxMaxUncompressed+64*1024; written += len(chunk) {
			_, _ = f.Write(chunk)
		}
		_, _ = f.Write([]byte(`--></w:document>`))
		_ = zw.Close()

		_, err := ParseCV(context.Background(), buf.Bytes())
		if err == nil || !strings.Contains(err.Error(), "too large") && !strings.Contains(err.Error(), "exceeds max uncompressed") {
			t.Fatalf("expected uncompressed size rejection, got: %v", err)
		}
	})

	t.Run("rejects XML tokens >250000", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("word/document.xml")
		_, _ = f.Write([]byte("<w:document>"))
		// Each <a/> produces StartElement + EndElement = 2 tokens. 130,000 * 2 = 260,000 > 250,000.
		unit := bytes.Repeat([]byte("<a/>"), 1000)
		for i := 0; i < 130; i++ {
			_, _ = f.Write(unit)
		}
		_, _ = f.Write([]byte("</w:document>"))
		_ = zw.Close()

		_, err := ParseCV(context.Background(), buf.Bytes())
		if err == nil || !strings.Contains(err.Error(), "max XML tokens") {
			t.Fatalf("expected max XML tokens error, got: %v", err)
		}
	})
}

func TestMatchCVBlendedScoreAndUsage(t *testing.T) {
	fl, client := newFakeCVLLM(t)
	var usageMu sync.Mutex
	purposes := map[string]int{}

	m := &Matcher{
		llm: client,
		matchCandidatesFn: func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
			return []store.CVMatchCandidate{
				mkCandidate(1, "Go Dev", "Acme", "HCM", []string{"go", "postgres"}, 0.9),
				mkCandidate(2, "Java Dev", "Acme", "HN", []string{"java"}, 0.5),
				mkCandidate(3, "Frontend", "Acme", "HCM", []string{"react"}, 0.4),
			}, nil
		},
		recordUsageFn: func(ctx context.Context, purpose, model string, pt, ct int64) error {
			usageMu.Lock()
			purposes[purpose]++
			usageMu.Unlock()
			return nil
		},
	}

	res, err := m.MatchCV(context.Background(), "Senior Go engineer with 6 years of PostgreSQL experience", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m")
	if err != nil {
		t.Fatalf("MatchCV: %v", err)
	}
	if len(res) != 3 {
		t.Fatalf("returned %d, want 3", len(res))
	}
	// Blended scores must be sorted descending and in 0..100.
	for i := range res {
		if res[i].MatchScore < 0 || res[i].MatchScore > 100 {
			t.Errorf("result[%d] score out of bounds: %d", i, res[i].MatchScore)
		}
		if i > 0 && res[i-1].MatchScore < res[i].MatchScore {
			t.Errorf("not sorted desc: %d < %d at %d", res[i-1].MatchScore, res[i].MatchScore, i)
		}
	}
	// Candidate 1 has higher pre-score (jacc=1.0, sim=0.9) so blended score > candidate 3.
	if res[0].Job.ID != 1 || res[0].MatchScore <= res[2].MatchScore {
		t.Errorf("expected candidate 1 highest blended score: res[0]=(id=%d score=%d) res[2]=(id=%d score=%d)",
			res[0].Job.ID, res[0].MatchScore, res[2].Job.ID, res[2].MatchScore)
	}
	// Full CV excerpt must be sent to llmMatch.
	if !strings.Contains(fl.lastMatchIn, "6 years of PostgreSQL") {
		t.Errorf("llmMatch did not receive CV excerpt: %q", fl.lastMatchIn)
	}
	// Usage recorded for extract, embed, and match.
	if purposes["cv_extract"] != 1 || purposes["cv_embed"] != 1 || purposes["cv_match"] != 3 {
		t.Errorf("usage purposes = %v", purposes)
	}
}

func TestMatchCVAllMatchFailuresReturnsError(t *testing.T) {
	fl, client := newFakeCVLLM(t)
	fl.failMatch = true

	m := &Matcher{
		llm: client,
		matchCandidatesFn: func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
			return []store.CVMatchCandidate{mkCandidate(1, "Go Dev", "Acme", "HCM", []string{"go"}, 0.9)}, nil
		},
	}

	_, err := m.MatchCV(context.Background(), "go dev", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m")
	if err == nil {
		t.Fatal("expected error when all LLM match calls fail")
	}
}

func TestMatchCVExtractFailCancelsEmbedSibling(t *testing.T) {
	fl, client := newFakeCVLLM(t)
	fl.failExtract = true
	fl.embedDelay = 3 * time.Second

	m := &Matcher{
		llm: client,
		matchCandidatesFn: func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
			return nil, nil
		},
	}

	start := time.Now()
	_, err := m.MatchCV(context.Background(), "go dev", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m")
	if err == nil {
		t.Fatal("expected extract error")
	}
	if time.Since(start) > time.Second {
		t.Errorf("extract error did not cancel slow embed sibling promptly: took %v", time.Since(start))
	}
}

func TestMatchCVConcurrencyLimit(t *testing.T) {
	fl, client := newFakeCVLLM(t)
	m := &Matcher{
		llm: client,
		matchCandidatesFn: func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
			return []store.CVMatchCandidate{
				mkCandidate(1, "A", "X", "HCM", []string{"go"}, 0.9),
				mkCandidate(2, "B", "X", "HN", []string{"java"}, 0.8),
				mkCandidate(3, "C", "X", "DN", []string{"js"}, 0.7),
				mkCandidate(4, "D", "X", "HCM", []string{"go"}, 0.6),
				mkCandidate(5, "E", "X", "HN", []string{"java"}, 0.5),
			}, nil
		},
	}
	if _, err := m.MatchCV(context.Background(), "go", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m"); err != nil {
		t.Fatalf("MatchCV: %v", err)
	}
	if max := atomic.LoadInt32(&fl.maxActive); max > matchSemaphore {
		t.Errorf("max concurrency = %d, want <= %d", max, matchSemaphore)
	}
	if fl.chatCalls != 6 {
		t.Errorf("chatCalls = %d, want 6 (1 extract + 5 match)", fl.chatCalls)
	}
}

func TestMatchCVUsesSeparateEmbedClient(t *testing.T) {
	chatSrv, chatClient := newFakeCVLLM(t)
	embedSrv, embedClient := newFakeCVLLM(t)

	m := NewMatcher(nil, chatClient).WithEmbedClient(embedClient)
	m.matchCandidatesFn = func(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
		return []store.CVMatchCandidate{
			mkCandidate(1, "Go Engineer", "VNG", "HCM", []string{"go"}, 0.9),
		}, nil
	}

	res, err := m.MatchCV(context.Background(), "Senior Go engineer", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m")
	if err != nil {
		t.Fatalf("MatchCV: %v", err)
	}
	if len(res) != 1 {
		t.Fatalf("len(res) = %d, want 1", len(res))
	}
	if chatSrv.chatCalls != 2 || chatSrv.embedCalls != 0 {
		t.Errorf("chatSrv calls: chat=%d embed=%d, want 2/0", chatSrv.chatCalls, chatSrv.embedCalls)
	}
	if embedSrv.embedCalls != 1 || embedSrv.chatCalls != 0 {
		t.Errorf("embedSrv calls: chat=%d embed=%d, want 0/1", embedSrv.chatCalls, embedSrv.embedCalls)
	}
}

// ----- helpers -----

func makeDocx(paragraphs []string, tables [][]string) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	document := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>`
	for _, p := range paragraphs {
		document += `<w:p><w:r><w:t xml:space="preserve">` + escapeXML(p) + `</w:t></w:r></w:p>`
	}
	document += `  </w:body>
</w:document>`
	fo, err := w.Create("word/document.xml")
	if err != nil {
		return nil, err
	}
	if _, err := fo.Write([]byte(document)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func escapeXML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

func minimalPDF() []byte {
	return []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/MediaBox[0 0 3 3]>>endobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer<</Size 4/Root 1 0 R>>\nstartxref\n158\n%%EOF\n")
}

func countTempPDFs() int {
	matches, _ := filepath.Glob(os.TempDir() + "/cv-*.pdf")
	return len(matches)
}
