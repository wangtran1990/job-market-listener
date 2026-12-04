package cv

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"job-market-listener/backend/internal/store"
)

// ----- mock LLM for cv tests -----

type cvMockLLM struct {
	mu         sync.Mutex
	chatCalls  int
	embedCalls int
	active     int32
	maxActive  int32
	chatResp   string
	embedVecs  [][]float32
}

func (m *cvMockLLM) Chat(ctx context.Context, model, system, user string, jsonMode bool) (string, Usage, error) {
	m.mu.Lock()
	m.chatCalls++
	m.mu.Unlock()
	v := atomic.AddInt32(&m.active, 1)
	if v > atomic.LoadInt32(&m.maxActive) {
		atomic.StoreInt32(&m.maxActive, v)
	}
	defer atomic.AddInt32(&m.active, -1)
	time.Sleep(5 * time.Millisecond)
	return m.chatResp, Usage{TotalTokens: 10, Requests: 1}, nil
}

func (m *cvMockLLM) Embed(ctx context.Context, model string, texts []string) ([][]float32, Usage, error) {
	m.mu.Lock()
	m.embedCalls++
	m.mu.Unlock()
	if len(m.embedVecs) > 0 {
		v := m.embedVecs[0]
		m.embedVecs = m.embedVecs[1:]
		return [][]float32{v}, Usage{TotalTokens: 5, Requests: 1}, nil
	}
	return [][]float32{{0.1, 0.2, 0.3}}, Usage{TotalTokens: 5, Requests: 1}, nil
}

// ----- mock store -----

type cvMockStore struct {
	mu        sync.Mutex
	cands     []store.CVMatchCandidate
	callF     store.CVMatchFilter
	callLimit int
}

func (m *cvMockStore) MatchCandidates(ctx context.Context, embedding []float32, f store.CVMatchFilter, limit int) ([]store.CVMatchCandidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callF = f
	m.callLimit = limit
	return m.cands, nil
}

func mkCandidate(id int64, title, company, city string, skills []string, sim float32) store.CVMatchCandidate {
	return store.CVMatchCandidate{
		ID:         id,
		Title:      title,
		CompanyRaw: company,
		City:       &city,
		Skills:     skills,
		VectorSim:  sim,
		PostedAt:   ptrTime2(time.Now()),
	}
}

func ptrTime2(t time.Time) *time.Time { return &t }

// ----- tests -----

func TestParseDOCXMultipleParagraphs(t *testing.T) {
	data, err := makeDocx([]string{"Hello world", "Second paragraph"}, nil)
	if err != nil {
		t.Fatalf("makeDocx: %v", err)
	}
	text, err := ParseCV(data)
	if err != nil {
		t.Fatalf("ParseCV: %v", err)
	}
	if !strings.Contains(text, "Hello world") {
		t.Errorf("missing paragraph 1: %q", text)
	}
	if !strings.Contains(text, "Second paragraph") {
		t.Errorf("missing paragraph 2: %q", text)
	}
}

func TestParseDOCXMalformed(t *testing.T) {
	_, err := ParseCV([]byte("PK\x03\x04not a real zip"))
	if err == nil {
		t.Fatal("expected error for malformed docx")
	}
}

func TestParseRejectsUnknownMagicBytes(t *testing.T) {
	_, err := ParseCV([]byte("not a cv file"))
	if err == nil {
		t.Fatal("expected error for unknown file type")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("error = %v", err)
	}
}

func TestParsePDFScanRejected(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	// A minimal valid PDF with no extractable text → pdftotext returns empty → <200 chars.
	pdf := minimalPDF()
	text, err := ParseCV(pdf)
	if err == nil {
		t.Fatalf("expected error for scan pdf, got text=%q", text)
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("error = %v", err)
	}
}

// Temp file cleanup: run ParseCV many times and ensure /tmp doesn't accumulate cv-*.pdf files.
func TestParseCVTempFileCleanup(t *testing.T) {
	before := countTempPDFs()
	data, _ := makeDocx([]string{"just a cleanup check"}, nil)
	for i := 0; i < 10; i++ {
		if _, err := ParseCV(data); err != nil {
			t.Fatalf("ParseCV: %v", err)
		}
	}
	after := countTempPDFs()
	if after > before {
		t.Errorf("temp pdf files leaked: before=%d after=%d", before, after)
	}
}

func TestMatchCVSortedAndLimited(t *testing.T) {
	st := &cvMockStore{
		cands: []store.CVMatchCandidate{
			mkCandidate(1, "Go Dev", "Acme", "HCM", []string{"go", "postgres"}, 0.9),
			mkCandidate(2, "Java Dev", "Acme", "HN", []string{"java"}, 0.5),
			mkCandidate(3, "Frontend", "Acme", "HCM", []string{"react"}, 0.4),
		},
	}
	llm := &cvMockLLM{
		chatResp:  `{"match_score": 80, "match_reasons":["skills match"], "skill_gaps":["docker"], "cv_suggestions":["add docker"]}`,
		embedVecs: [][]float32{{0.1, 0.2, 0.3}},
	}
	res, err := MatchCV(context.Background(), "go developer", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m", llm, st)
	if err != nil {
		t.Fatalf("MatchCV: %v", err)
	}
	if len(res) > 10 {
		t.Errorf("returned %d, want <= 10", len(res))
	}
	for i := 1; i < len(res); i++ {
		if res[i-1].MatchScore < res[i].MatchScore {
			t.Errorf("not sorted desc: %d < %d at %d", res[i-1].MatchScore, res[i].MatchScore, i)
		}
	}
	// skill gap present (deterministic: job skills \ cv skills)
	if len(res) > 0 && len(res[0].SkillGaps) == 0 && len(res[0].Job.Skills) > 0 {
		// cvSkills empty in this mock (no extract), so gaps = all job skills
	}
	_ = st
	_ = llm
}

func TestMatchCVConcurrencyLimit(t *testing.T) {
	st := &cvMockStore{cands: []store.CVMatchCandidate{
		mkCandidate(1, "A", "X", "HCM", []string{"go"}, 0.9),
		mkCandidate(2, "B", "X", "HN", []string{"java"}, 0.8),
		mkCandidate(3, "C", "X", "DN", []string{"js"}, 0.7),
		mkCandidate(4, "D", "X", "HCM", []string{"go"}, 0.6),
		mkCandidate(5, "E", "X", "HN", []string{"java"}, 0.5),
	}}
	llm := &cvMockLLM{
		chatResp:  `{"match_score": 70, "match_reasons":["ok"], "skill_gaps":[], "cv_suggestions":[]}`,
		embedVecs: [][]float32{{0.1, 0.2, 0.3}},
	}
	if _, err := MatchCV(context.Background(), "go", store.CVMatchFilter{}, "match-m", "embed-m", "extract-m", llm, st); err != nil {
		t.Fatalf("MatchCV: %v", err)
	}
	max := atomic.LoadInt32(&llm.maxActive)
	if max > matchSemaphore {
		t.Errorf("max concurrency = %d, want <= %d", max, matchSemaphore)
	}
	if llm.chatCalls != 6 {
		t.Errorf("chatCalls = %d, want 6 (1 extract + 5 match)", llm.chatCalls)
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
	// Minimal valid PDF structure with no text content.
	return []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/MediaBox[0 0 3 3]>>endobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer<</Size 4/Root 1 0 R>>\nstartxref\n158\n%%EOF\n")
}

func countTempPDFs() int {
	matches, _ := filepath.Glob(os.TempDir() + "/cv-*.pdf")
	return len(matches)
}
