package tui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestValidateCVFile(t *testing.T) {
	dir := t.TempDir()

	// Valid PDF
	pdfPath := filepath.Join(dir, "resume.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7 sample cv content"), 0o600); err != nil {
		t.Fatal(err)
	}
	sz, kind, err := ValidateCVFile(pdfPath)
	if err != nil || kind != "PDF" || sz <= 0 {
		t.Fatalf("expected valid PDF, got size=%d kind=%q err=%v", sz, kind, err)
	}

	// Valid DOCX (PK magic bytes)
	docxPath := filepath.Join(dir, "resume.docx")
	if err := os.WriteFile(docxPath, []byte("PK\x03\x04docx bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sz, kind, err = ValidateCVFile(docxPath)
	if err != nil || kind != "DOCX" || sz <= 0 {
		t.Fatalf("expected valid DOCX, got size=%d kind=%q err=%v", sz, kind, err)
	}

	// Invalid magic bytes
	txtPath := filepath.Join(dir, "fake.pdf")
	if err := os.WriteFile(txtPath, []byte("NOT A PDF FILE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateCVFile(txtPath); err == nil {
		t.Fatal("expected error for invalid magic bytes")
	}

	// Empty file
	emptyPath := filepath.Join(dir, "empty.pdf")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateCVFile(emptyPath); err == nil {
		t.Fatal("expected error for empty file")
	}

	// Oversized file (> 5MB)
	bigPath := filepath.Join(dir, "big.pdf")
	bigData := make([]byte, MaxCVSizeBytes+10)
	copy(bigData, "%PDF")
	if err := os.WriteFile(bigPath, bigData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ValidateCVFile(bigPath); err == nil {
		t.Fatal("expected error for oversized CV > 5MB")
	}

	// Directory rejected
	if _, _, err := ValidateCVFile(dir); err == nil {
		t.Fatal("expected error for directory path")
	}

	// Missing file rejected
	if _, _, err := ValidateCVFile(filepath.Join(dir, "missing.pdf")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestIsSafeExternalURL(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://vietnamworks.com/job/123", true},
		{"http://topdev.vn/it-jobs/abc", true},
		{"HTTPS://ITVIEC.COM/jobs/go", true},
		{"javascript:alert(1)", false},
		{"data:text/html,<script>alert(1)</script>", false},
		{"file:///etc/passwd", false},
		{"/relative/path", false},
		{"https://", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsSafeExternalURL(tc.raw); got != tc.want {
			t.Errorf("IsSafeExternalURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestFormattersAndVisualHelpers(t *testing.T) {
	if got := FormatVND(35_000_000); got != "35M" {
		t.Fatalf("FormatVND(35M) = %q", got)
	}
	if got := FormatVND(35_500_000); got != "35.5M" {
		t.Fatalf("FormatVND(35.5M) = %q", got)
	}
	if got := FormatVND(950_000); got != "950K" {
		t.Fatalf("FormatVND(950K) = %q", got)
	}

	minS, maxS := int64(30_000_000), int64(50_000_000)
	if got := FormatSalaryRange(&minS, &maxS, false); got != "30M – 50M" {
		t.Fatalf("FormatSalaryRange = %q", got)
	}
	if got := FormatSalaryRange(nil, nil, true); got != "Thương lượng" {
		t.Fatalf("FormatSalaryRange negotiable = %q", got)
	}

	if v, ok := ParseSalaryShortcut("25m"); !ok || v != 25_000_000 {
		t.Fatalf("ParseSalaryShortcut(25m) = %d, %v", v, ok)
	}
	if v, ok := ParseSalaryShortcut("1.5m"); !ok || v != 1_500_000 {
		t.Fatalf("ParseSalaryShortcut(1.5m) = %d, %v", v, ok)
	}
	if _, ok := ParseSalaryShortcut("invalid"); ok {
		t.Fatal("expected invalid salary shortcut to return false")
	}

	if ShortSource("vietnamworks") != "vnw" || ShortSource("topdev") != "tdev" || ShortSource("topcv") != "tcv" || ShortSource("itviec") != "itv" {
		t.Fatal("ShortSource mismatch")
	}

	sp := RenderSparkline([]float64{10, 20, 30, 40}, 4)
	if sp == "" {
		t.Fatal("expected non-empty sparkline")
	}
	if RenderSparkline(nil, 10) != "" || RenderSparkline([]float64{1}, 0) != "" {
		t.Fatal("expected empty sparkline for empty/zero width")
	}

	sb := RenderScoreBar(85, 10)
	if !strings.Contains(sb, "85%") {
		t.Fatalf("expected 85%% in score bar, got %q", sb)
	}
	if !strings.Contains(RenderScoreBar(150, 5), "100%") {
		t.Fatal("expected score bar clamp to 100%")
	}
	if !strings.Contains(RenderScoreBar(-5, 5), "0%") {
		t.Fatal("expected score bar clamp to 0%")
	}

	if got := Truncate("Senior Golang Engineer", 10); got != "Senior Go…" {
		t.Fatalf("Truncate = %q", got)
	}
	wrapped := WrapText("alpha beta gamma delta", 10)
	if !strings.Contains(wrapped, "\n") {
		t.Fatalf("expected wrapped lines, got %q", wrapped)
	}
}

func TestRESTClientAllEndpointsAndErrors(t *testing.T) {
	const testToken = "secret-admin-tok"
	var triggerMode atomic.Int32 // 0=202, 1=409, 2=503

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/healthz":
			_ = json.NewEncoder(w).Encode(HealthResponse{Status: "ok", DB: "ok"})

		case r.Method == http.MethodGet && r.URL.Path == "/api/trends/summary":
			avg := int64(42_000_000)
			pct := 12.5
			_ = json.NewEncoder(w).Encode(TrendsSummaryResponse{
				Period:       r.URL.Query().Get("period"),
				CurrentJobs:  120,
				PrevJobs:     100,
				PctChange:    &pct,
				AvgSalaryVND: &avg,
				RemoteRatio:  25.0,
				HybridRatio:  35.0,
				OnsiteRatio:  40.0,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/trends/skills":
			pct := 20.0
			_ = json.NewEncoder(w).Encode(TrendsSkillsResponse{
				Period: r.URL.Query().Get("period"),
				Items: []SkillTrendItem{
					{Skill: "Go", CurrentCount: 45, PrevCount: 38, PctChange: &pct},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/trends/series":
			avg := int64(40_000_000)
			_ = json.NewEncoder(w).Encode(TrendsSeriesResponse{
				Period: r.URL.Query().Get("period"),
				Points: []TrendSeriesPoint{
					{Period: "2026-12-01", JobCount: 55, AvgSalaryVND: &avg},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/jobs":
			if r.URL.Query().Get("min_salary") != "25000000" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(JobsListResponse{
				Items: []JobSummaryDTO{
					{ID: 7, Title: "Backend Go", Company: "Acme", Sources: []string{"vietnamworks"}, LastSeenAt: time.Now()},
				},
				Total:    1,
				Page:     1,
				PageSize: 20,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/jobs/7":
			sum := "Normalized summary only"
			_ = json.NewEncoder(w).Encode(JobDetailDTO{
				JobSummaryDTO: JobSummaryDTO{ID: 7, Title: "Backend Go", Company: "Acme", LastSeenAt: time.Now()},
				Summary:       &sum,
				FirstSeenAt:   time.Now(),
				SourceLinks:   []SourceLinkDTO{{Source: "vietnamworks", URL: "https://vietnamworks.com/job/7"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/facets":
			_ = json.NewEncoder(w).Encode(FacetsResponse{
				Cities:    []string{"Ho Chi Minh", "Ha Noi"},
				Roles:     []string{"Backend"},
				Levels:    []string{"Senior"},
				Sources:   []string{"vietnamworks", "topdev"},
				WorkModes: []string{"remote", "hybrid", "onsite"},
				Skills:    []string{"Go", "PostgreSQL"},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/cv/match":
			if err := r.ParseMultipartForm(MaxCVSizeBytes); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f, hdr, err := r.FormFile("cv")
			if err != nil || hdr.Filename != "cv.pdf" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			b, _ := io.ReadAll(f)
			_ = f.Close()
			if !strings.HasPrefix(string(b), "%PDF") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var filt CVMatchFilterDTO
			if err := json.Unmarshal([]byte(r.FormValue("filters")), &filt); err != nil || filt.PostedWithin != 14 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(CVMatchResponse{
				Filters:        filt,
				CandidateCount: 1,
				Items: []CVMatchItemDTO{
					{
						Job:           JobSummaryDTO{ID: 7, Title: "Backend Go", Company: "Acme"},
						MatchScore:    88,
						MatchReasons:  []string{"Strong Go + PostgreSQL"},
						SkillGaps:     []string{"Kubernetes"},
						CVSuggestions: []string{"Highlight concurrency benchmarks"},
						SourceLinks:   []SourceLinkDTO{{Source: "topdev", URL: "https://topdev.vn/job/7"}},
					},
				},
			})

		// Admin routes
		case strings.HasPrefix(r.URL.Path, "/api/crawl/"),
			strings.HasPrefix(r.URL.Path, "/api/pipeline/"),
			r.URL.Path == "/api/sources":
			if triggerMode.Load() == 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(ErrorResponse{Error: "admin endpoints disabled", Code: "admin_disabled"})
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(ErrorResponse{Error: "unauthorized", Code: "auth_required"})
				return
			}
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/pipeline/status":
				_ = json.NewEncoder(w).Encode(PipelineStatusResponse{
					Pending: 2, Done: 10, DailyTokensUsed: 1500, DailyTokenBudget: 500000,
					LLMUsage: []LLMUsageDTO{{Day: "2026-12-10", Purpose: "extract", Model: "gpt-4o-mini", PromptTokens: 1000, CompletionTokens: 500, Requests: 3}},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/api/sources":
				_ = json.NewEncoder(w).Encode([]SourceConfigDTO{{Source: "vietnamworks", Enabled: true, UpdatedAt: time.Now()}})
			case r.Method == http.MethodPatch && r.URL.Path == "/api/sources":
				var req SourcePatchRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				_ = json.NewEncoder(w).Encode(SourceConfigDTO{Source: req.Source, Enabled: req.Enabled, UpdatedAt: time.Now()})
			case r.Method == http.MethodGet && r.URL.Path == "/api/crawl/runs":
				_ = json.NewEncoder(w).Encode([]CrawlRunDTO{{ID: 1, Source: "vietnamworks", Status: "success", StartedAt: time.Now()}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/crawl/trigger":
				if triggerMode.Load() == 1 {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(ErrorResponse{Error: "a crawl is already running", Code: "locked"})
					return
				}
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(CrawlTriggerResponse{Started: true, Sources: []string{"vietnamworks"}, Message: "crawl accepted"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/pipeline/retry-dead":
				_ = json.NewEncoder(w).Encode(RetryDeadResponse{Retried: 4})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := NewClient(srv.URL, "")

	if h, err := c.Healthz(ctx); err != nil || h.Status != "ok" {
		t.Fatalf("Healthz failed: %+v %v", h, err)
	}
	if ts, err := c.TrendsSummary(ctx, "week"); err != nil || ts.CurrentJobs != 120 {
		t.Fatalf("TrendsSummary failed: %+v %v", ts, err)
	}
	if sk, err := c.TrendsSkills(ctx, "week", 20, "", ""); err != nil || len(sk.Items) != 1 {
		t.Fatalf("TrendsSkills failed: %+v %v", sk, err)
	}
	if sr, err := c.TrendsSeries(ctx, "week", "2026-11-01"); err != nil || len(sr.Points) != 1 {
		t.Fatalf("TrendsSeries failed: %+v %v", sr, err)
	}
	if jl, err := c.ListJobs(ctx, JobsQuery{MinSalary: 25_000_000, Page: 1, PageSize: 20}); err != nil || len(jl.Items) != 1 {
		t.Fatalf("ListJobs failed: %+v %v", jl, err)
	}
	if jd, err := c.GetJobDetail(ctx, 7); err != nil || jd.ID != 7 {
		t.Fatalf("GetJobDetail failed: %+v %v", jd, err)
	}
	if fc, err := c.Facets(ctx); err != nil || len(fc.Cities) != 2 {
		t.Fatalf("Facets failed: %+v %v", fc, err)
	}

	// CV Match multipart upload
	cvPath := filepath.Join(t.TempDir(), "cv.pdf")
	if err := os.WriteFile(cvPath, []byte("%PDF-1.4\nGo developer"), 0o600); err != nil {
		t.Fatal(err)
	}
	cm, err := c.MatchCV(ctx, cvPath, CVMatchFilterDTO{PostedWithin: 14})
	if err != nil || len(cm.Items) != 1 || cm.Items[0].MatchScore != 88 {
		t.Fatalf("MatchCV failed: %+v %v", cm, err)
	}

	// 401 when token missing
	if _, err := c.PipelineStatus(ctx); !IsUnauthorized(err) {
		t.Fatalf("expected 401 Unauthorized, got %v", err)
	}

	// Set token -> Ops succeed
	c.SetToken(testToken)
	if ps, err := c.PipelineStatus(ctx); err != nil || ps.Done != 10 {
		t.Fatalf("PipelineStatus failed: %+v %v", ps, err)
	}
	if srcs, err := c.ListSources(ctx); err != nil || len(srcs) != 1 {
		t.Fatalf("ListSources failed: %+v %v", srcs, err)
	}
	if patched, err := c.PatchSource(ctx, "vietnamworks", false); err != nil || patched.Enabled {
		t.Fatalf("PatchSource failed: %+v %v", patched, err)
	}
	if runs, err := c.CrawlRuns(ctx, 10); err != nil || len(runs) != 1 {
		t.Fatalf("CrawlRuns failed: %+v %v", runs, err)
	}
	if trig, err := c.TriggerCrawl(ctx, []string{"vietnamworks"}); err != nil || !trig.Started {
		t.Fatalf("TriggerCrawl 202 failed: %+v %v", trig, err)
	}
	if n, err := c.RetryDead(ctx); err != nil || n != 4 {
		t.Fatalf("RetryDead failed: %d %v", n, err)
	}

	// 409 Conflict
	triggerMode.Store(1)
	if _, err := c.TriggerCrawl(ctx, nil); !IsConflict(err) {
		t.Fatalf("expected 409 Conflict, got %v", err)
	}

	// 503 Admin Disabled
	triggerMode.Store(2)
	if _, err := c.PipelineStatus(ctx); !IsAdminDisabled(err) {
		t.Fatalf("expected 503 admin_disabled, got %v", err)
	}
}

func TestAppModelNavigationInputIsolationAndGuards(t *testing.T) {
	c := NewClient("http://127.0.0.1:0", "")
	m := NewAppWithClient(c, Options{APIURL: "http://127.0.0.1:0"})

	// Tiny terminal guard (40x12) must not panic and must show warning
	_, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	viewSmall := m.View()
	if !strings.Contains(viewSmall, "quá nhỏ") {
		t.Fatalf("expected tiny terminal warning, got %q", viewSmall)
	}

	// Normal terminal size
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	// Tab switching 1-4
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if m.activeTab != TabJobs {
		t.Fatalf("expected TabJobs, got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	if m.activeTab != TabCVMatch {
		t.Fatalf("expected TabCVMatch, got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	if m.activeTab != TabOps {
		t.Fatalf("expected TabOps, got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if m.activeTab != TabDashboard {
		t.Fatalf("expected TabDashboard, got %v", m.activeTab)
	}

	// ModeInput isolation on Tab 2 Search: typing '1', 'q', '?', 'j' must NOT switch tab / quit / open help
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if m.mode != ModeInput {
		t.Fatalf("expected ModeInput after '/', got %v", m.mode)
	}
	for _, ch := range []rune{'1', 'q', '?', 'j'} {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		_ = cmd
		if m.activeTab != TabJobs || m.mode != ModeInput || m.modal != ModalNone {
			t.Fatalf("input isolation violated on rune %q: tab=%v mode=%v modal=%v", ch, m.activeTab, m.mode, m.modal)
		}
	}
	if m.jobs.searchInput.Value() != "1q?j" {
		t.Fatalf("expected searchInput value '1q?j', got %q", m.jobs.searchInput.Value())
	}

	// Ctrl+C must quit even in ModeInput
	_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if quitCmd == nil {
		t.Fatal("expected Ctrl+C to return tea.Quit cmd")
	}

	// Esc exits ModeInput back to ModeNormal
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != ModeNormal {
		t.Fatalf("expected ModeNormal after Esc, got %v", m.mode)
	}

	// Toast auto-clear respects toastID
	_ = m.setToast(toastInfo, "first")
	id1 := m.toastID
	_ = m.setToast(toastSuccess, "second")
	_, _ = m.Update(toastClearMsg{id: id1})
	if m.toastText != "second" {
		t.Fatalf("stale toastClearMsg should not clear newer toast, got %q", m.toastText)
	}
	_, _ = m.Update(toastClearMsg{id: m.toastID})
	if m.toastText != "" {
		t.Fatalf("matching toastClearMsg should clear toast, got %q", m.toastText)
	}

	// Dashboard skill drill-down: Enter on skill switches to Tab 2 with Skill filter applied
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	_, _ = m.Update(dashboardLoadedMsg{
		period:  "week",
		summary: TrendsSummaryResponse{Period: "2026-12-10", CurrentJobs: 50},
		skills:  TrendsSkillsResponse{Period: "week", Items: []SkillTrendItem{{Skill: "Golang", CurrentCount: 30}}},
	})
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.activeTab != TabJobs || m.jobs.query.Skill != "Golang" {
		t.Fatalf("expected drill-down to TabJobs with Skill='Golang', got tab=%v skill=%q", m.activeTab, m.jobs.query.Skill)
	}

	// View renders cleanly across all 4 tabs without panic
	for _, tab := range []TabID{TabDashboard, TabJobs, TabCVMatch, TabOps} {
		m.activeTab = tab
		out := m.View()
		if !strings.Contains(out, "JML") {
			t.Fatalf("tab %v View missing header brand", tab)
		}
	}
}

func TestModalsCVMatchAndOpsStateTransitions(t *testing.T) {
	c := NewClient("http://127.0.0.1:0", "")
	m := NewAppWithClient(c, Options{APIURL: "http://127.0.0.1:0"})
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	// Help modal open/close
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if m.mode != ModeModal || m.modal != ModalHelp {
		t.Fatalf("expected ModalHelp, got mode=%v modal=%v", m.mode, m.modal)
	}
	if !strings.Contains(m.View(), "Trợ giúp") {
		t.Fatal("expected Help modal rendered")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != ModeNormal || m.modal != ModalNone {
		t.Fatalf("expected modal closed after Esc")
	}

	// Job Detail modal renders normalized summary (never raw JD)
	m.modal = ModalJobDetail
	m.mode = ModeModal
	sum := "Normalized summary"
	_, _ = m.Update(jobDetailLoadedMsg{detail: JobDetailDTO{
		JobSummaryDTO: JobSummaryDTO{ID: 1, Title: "Go Dev", Company: "Tech", Skills: []string{"Go"}, LastSeenAt: time.Now()},
		Summary:       &sum,
		FirstSeenAt:   time.Now(),
		SourceLinks: []SourceLinkDTO{
			{Source: "vietnamworks", URL: "https://vietnamworks.com/job/1"},
			{Source: "evil", URL: "javascript:alert(1)"},
		},
	}})
	detailView := m.View()
	if !strings.Contains(detailView, "Normalized summary") || strings.Contains(detailView, "javascript:") {
		t.Fatalf("unexpected Job Detail modal view: %q", detailView)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Tab 3 CV Match results + input isolation
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if m.mode != ModeInput {
		t.Fatalf("expected ModeInput on Tab 3 'e'")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if m.activeTab != TabCVMatch || m.cvMatch.pathInput.Value() != "q" {
		t.Fatalf("expected 'q' routed to pathInput")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	_, _ = m.Update(cvMatchDoneMsg{resp: CVMatchResponse{
		CandidateCount: 1,
		Items: []CVMatchItemDTO{{
			Job:           JobSummaryDTO{ID: 9, Title: "Staff Go", Company: "FinTech"},
			MatchScore:    92,
			MatchReasons:  []string{"9 years Go"},
			SkillGaps:     []string{"Rust"},
			CVSuggestions: []string{"Add metrics"},
			SourceLinks:   []SourceLinkDTO{{Source: "itviec", URL: "https://itviec.com/jobs/9"}},
		}},
	}})
	cvView := m.View()
	if !strings.Contains(cvView, "92%") || !strings.Contains(cvView, "Staff Go") {
		t.Fatalf("expected CV match result in view, got %q", cvView)
	}

	// Tab 4 Ops: token entry updates Client in RAM and clears input buffer
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	if m.mode != ModeInput || !m.ops.editingToken {
		t.Fatal("expected Ops token input mode")
	}
	for _, r := range "my-tok" {
		_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !c.HasToken() || m.ops.tokenInput.Value() != "" || m.mode != ModeNormal {
		t.Fatalf("expected token saved in RAM and input cleared, hasToken=%v val=%q mode=%v", c.HasToken(), m.ops.tokenInput.Value(), m.mode)
	}

	// Confirm Crawl All modal
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	if m.modal != ModalConfirmCrawlAll {
		t.Fatalf("expected ModalConfirmCrawlAll, got %v", m.modal)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.modal != ModalNone || m.mode != ModeNormal {
		t.Fatal("expected ModalConfirmCrawlAll cancelled on 'n'")
	}

	// Crawl Error Summary modal
	errMsg := "upstream timeout 504"
	m.openCrawlErrorModal(CrawlRunDTO{ID: 12, Source: "topcv", Status: "failed", StartedAt: time.Now(), ErrorSummary: &errMsg})
	if m.modal != ModalCrawlError || !strings.Contains(m.View(), "upstream timeout 504") {
		t.Fatal("expected CrawlError modal with error summary")
	}
}
