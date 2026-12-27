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

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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

	if ShortSource("vietnamworks") != "vnw" || ShortSource("topdev") != "tdev" || ShortSource("itviec") != "itv" ||
		ShortSource("greenhouse") != "gh" || ShortSource("smartrecruiters") != "sr" || ShortSource("ashby") != "ashby" {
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

	if got := TruncateANSI("Senior Golang Engineer", 10); got != "Senior Go…" {
		t.Fatalf("TruncateANSI = %q", got)
	}
	wrapped := WrapText("alpha beta gamma delta", 10)
	if !strings.Contains(wrapped, "\n") {
		t.Fatalf("expected wrapped lines, got %q", wrapped)
	}
}

func TestTruncateANSIAndRenderCard(t *testing.T) {
	// Preserves ANSI color and closes cleanly with \x1b[0m
	colored := "\x1b[36mSenior Golang Engineer\x1b[0m"
	cut := TruncateANSI(colored, 10)
	if lipgloss.Width(cut) != 10 {
		t.Fatalf("expected display width 10, got %d (%q)", lipgloss.Width(cut), cut)
	}
	if !strings.Contains(cut, "\x1b[36m") || !strings.HasSuffix(cut, "\x1b[0m") {
		t.Fatalf("expected ANSI color preserved and reset cleanly, got %q", cut)
	}
	if ansi.Strip(cut) != "Senior Go…" {
		t.Fatalf("unexpected stripped text %q", ansi.Strip(cut))
	}

	// Unclosed ANSI sequence must still be terminated with \x1b[0m
	unclosed := "\x1b[31mVery Long Unclosed Colored String"
	cutUnclosed := TruncateANSI(unclosed, 8)
	if lipgloss.Width(cutUnclosed) != 8 {
		t.Fatalf("expected width 8, got %d", lipgloss.Width(cutUnclosed))
	}
	if !strings.HasSuffix(cutUnclosed, "\x1b[0m") {
		t.Fatalf("expected trailing reset on unclosed ANSI string, got %q", cutUnclosed)
	}

	// Wide emoji + Vietnamese diacritics never exceed maxCols
	emojiStr := "🔥 Tuyển Senior Go Developer Hồ Chí Minh"
	cutEmoji := TruncateANSI(emojiStr, 12)
	if w := lipgloss.Width(cutEmoji); w > 12 {
		t.Fatalf("emoji truncation exceeded maxCols 12: got %d (%q)", w, cutEmoji)
	}

	if TruncateANSI("hello", 0) != "" || TruncateANSI("hello", -3) != "" {
		t.Fatal("expected empty string for non-positive maxCols")
	}

	// RenderCard enforces exact outer dimensions even with overflowing content
	card := RenderCard(
		"\x1b[36mVery Long Title That Should Truncate Cleanly\x1b[0m",
		[]string{
			"Line 1: 🔥 Unicode emoji and very long text exceeding card width significantly",
			"Line 2\nLine 3 embedded newline",
			"Line 4 should be clipped if outerH=5",
			"Line 5 should be clipped",
		},
		30, 5, true,
	)
	cardLines := strings.Split(card, "\n")
	if len(cardLines) != 5 {
		t.Fatalf("expected RenderCard height=5, got %d", len(cardLines))
	}
	for i, l := range cardLines {
		if w := lipgloss.Width(l); w > 30 {
			t.Fatalf("RenderCard line %d exceeded outerW=30: got %d (%q)", i, w, l)
		}
	}
}

func TestNoRemovedSourceReferencesInTUI(t *testing.T) {
	removedSlug := "top" + "cv"
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(data)), removedSlug) {
			t.Fatalf("file %s still contains removed source %q", e.Name(), removedSlug)
		}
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

func AssertFrameFits(t *testing.T, label, view string, width, height int, checkChrome bool) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != height {
		t.Fatalf("[%s @ %dx%d] expected %d lines, got %d\nview:\n%s", label, width, height, height, len(lines), view)
	}
	for i, l := range lines {
		if w := lipgloss.Width(l); w > width {
			t.Fatalf("[%s @ %dx%d] line %d width %d > %d: %q", label, width, height, i, w, width, ansi.Strip(l))
		}
	}
	if checkChrome {
		if !strings.Contains(ansi.Strip(lines[0]), "JML") {
			t.Fatalf("[%s @ %dx%d] line 0 missing JML header: %q", label, width, height, ansi.Strip(lines[0]))
		}
		if !strings.Contains(ansi.Strip(lines[1]), "[1]") {
			t.Fatalf("[%s @ %dx%d] line 1 missing [1] tabbar: %q", label, width, height, ansi.Strip(lines[1]))
		}
	}
}

func seedRichAppModel() *AppModel {
	c := NewClient("http://127.0.0.1:8080", "tok")
	m := NewAppWithClient(c, Options{APIURL: "http://127.0.0.1:8080", Token: "tok"})

	avg := int64(45_000_000)
	prevAvg := int64(40_000_000)
	pct := 14.5
	negPct := -6.2
	minSal := int64(30_000_000)
	maxSal := int64(55_000_000)
	city := "Ho Chi Minh"
	lvl := "Senior"
	mode := "hybrid"
	role := "Backend"
	domain := "Fintech"
	sum := "AI normalized summary of backend Go engineer role with distributed systems."
	errSum := "timeout connecting to upstream endpoint"

	facets := FacetsResponse{
		Cities:    []string{"Ho Chi Minh", "Ha Noi", "Da Nang"},
		Roles:     []string{"Backend", "Fullstack", "DevOps"},
		Levels:    []string{"Junior", "Middle", "Senior"},
		Sources:   []string{"vietnamworks", "topdev", "itviec"},
		WorkModes: []string{"remote", "hybrid", "onsite"},
		Skills:    []string{"Go", "PostgreSQL", "Docker", "Kubernetes"},
	}
	_, _ = m.Update(facetsLoadedMsg{facets: facets})

	_, _ = m.Update(dashboardLoadedMsg{
		period: "week",
		summary: TrendsSummaryResponse{
			Period:           "2026-12-10",
			CurrentJobs:      240,
			PrevJobs:         210,
			PctChange:        &pct,
			AvgSalaryVND:     &avg,
			PrevAvgSalaryVND: &prevAvg,
			RemoteRatio:      22.5,
			HybridRatio:      37.5,
			OnsiteRatio:      40.0,
		},
		skills: TrendsSkillsResponse{
			Period: "week",
			Items: []SkillTrendItem{
				{Skill: "Go", CurrentCount: 90, PrevCount: 70, PctChange: &pct},
				{Skill: "PostgreSQL", CurrentCount: 85, PrevCount: 80, PctChange: &pct},
				{Skill: "Kubernetes", CurrentCount: 40, PrevCount: 45, PctChange: &negPct},
			},
		},
		series: TrendsSeriesResponse{
			Period: "week",
			Points: []TrendSeriesPoint{
				{Period: "2026-11-19", JobCount: 180, AvgSalaryVND: &prevAvg},
				{Period: "2026-11-26", JobCount: 205, AvgSalaryVND: &avg},
				{Period: "2026-12-03", JobCount: 225, AvgSalaryVND: &avg},
				{Period: "2026-12-10", JobCount: 240, AvgSalaryVND: &avg},
			},
		},
	})

	_, _ = m.Update(jobsLoadedMsg{
		resp: JobsListResponse{
			Items: []JobSummaryDTO{
				{
					ID: 1, Title: "Senior Golang Microservices Engineer", Company: "VietFinTech Corp",
					Role: &role, Level: &lvl, City: &city, WorkMode: &mode,
					SalaryMinVND: &minSal, SalaryMaxVND: &maxSal,
					Skills: []string{"Go", "PostgreSQL", "Kafka"}, Sources: []string{"vietnamworks", "itviec"},
					LastSeenAt: time.Now(),
				},
				{
					ID: 2, Title: "Platform DevOps Engineer", Company: "CloudScale VN",
					Role: &role, Level: &lvl, City: &city, WorkMode: &mode,
					SalaryNegotiable: true,
					Skills:           []string{"Kubernetes", "Terraform"}, Sources: []string{"topdev"},
					LastSeenAt: time.Now(),
				},
			},
			Total: 2, Page: 1, PageSize: 20,
		},
	})

	nextCrawl := time.Now().Add(4 * time.Hour)
	etaSec := int64(75)
	_, _ = m.Update(opsLoadedMsg{
		pipeline: PipelineStatusResponse{
			Pending: 5, Processing: 2, Done: 150, Failed: 2, Dead: 1,
			DailyTokensUsed: 12000, DailyTokenBudget: 500000,
			LLMUsage: []LLMUsageDTO{
				{Day: "2026-12-10", Purpose: "extract", Model: "gpt-4o-mini", PromptTokens: 9000, CompletionTokens: 3000, Requests: 15},
			},
			Progress: PipelineProgressDTO{
				Active:             false,
				Stage:              "idle",
				TotalPostings:      160,
				CompletedPostings:  145,
				RemainingPostings:  10,
				DedupPending:       3,
				DedupLinked:        25,
				CanonicalJobsCount: 120,
				ProgressPct:        90.6,
				ElapsedSeconds:     95,
				SessionProcessed:   40,
				SessionFailed:      1,
				ItemsPerMinute:     25.3,
				ETASeconds:         &etaSec,
				ActiveWorkers:      0,
				WorkerCapacity:     4,
				CurrentItems:       []ActiveWorkerDTO{},
				NextScheduledCrawl: &nextCrawl,
			},
			Crawl: CrawlProgressDTO{
				Active:        false,
				Stage:         "idle",
				ActiveSources: []string{},
			},
		},
		sources: []SourceConfigDTO{
			{Source: "vietnamworks", Enabled: true, UpdatedAt: time.Now()},
			{Source: "topdev", Enabled: true, UpdatedAt: time.Now()},
			{Source: "itviec", Enabled: false, UpdatedAt: time.Now()},
		},
		runs: []CrawlRunDTO{
			{ID: 11, Source: "vietnamworks", Status: "success", StartedAt: time.Now(), DurationSeconds: 14, FetchedCount: 40, NewCount: 12, UpdatedCount: 28},
			{ID: 10, Source: "itviec", Status: "failed", StartedAt: time.Now(), DurationSeconds: 128, FetchedCount: 5, FailedCount: 5, ErrorSummary: &errSum},
		},
	})

	// Seed CV match items (12 items to also test Top-10 cap)
	cvItems := make([]CVMatchItemDTO, 12)
	for i := range cvItems {
		cvItems[i] = CVMatchItemDTO{
			Job: JobSummaryDTO{
				ID: int64(100 + i), Title: "Staff Backend Engineer (Go)", Company: "TechVN",
				City: &city, WorkMode: &mode, SalaryMinVND: &minSal, SalaryMaxVND: &maxSal,
			},
			MatchScore:    95 - i*3,
			MatchReasons:  []string{"Strong Go backend & PostgreSQL tuning experience"},
			SkillGaps:     []string{"Service Mesh / Istio"},
			CVSuggestions: []string{"Quantify latency reduction and QPS scale"},
			SourceLinks:   []SourceLinkDTO{{Source: "vietnamworks", URL: "https://vietnamworks.com/job/100"}},
		}
	}
	_, _ = m.Update(cvMatchDoneMsg{resp: CVMatchResponse{CandidateCount: 12, Items: cvItems}})

	m.jobDetail = &JobDetailDTO{
		JobSummaryDTO: JobSummaryDTO{
			ID: 1, Title: "Senior Golang Engineer", Company: "VietFinTech",
			Role: &role, Level: &lvl, City: &city, WorkMode: &mode,
			SalaryMinVND: &minSal, SalaryMaxVND: &maxSal,
			Skills: []string{"Go", "PostgreSQL", "Redis", "Docker"}, LastSeenAt: time.Now(),
		},
		Domain:      &domain,
		Summary:     &sum,
		FirstSeenAt: time.Now().AddDate(0, 0, -5),
		SourceLinks: []SourceLinkDTO{{Source: "vietnamworks", URL: "https://vietnamworks.com/job/1"}},
	}
	return m
}

func TestFrameGeometryAllTabsAndStates(t *testing.T) {
	sizes := []struct {
		w, h int
	}{
		{80, 24},
		{120, 35},
		{180, 45},
		{70, 20},
	}

	for _, sz := range sizes {
		m := seedRichAppModel()
		_, _ = m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

		// 1. Dashboard
		m.activeTab = TabDashboard
		m.mode = ModeNormal
		m.modal = ModalNone
		AssertFrameFits(t, "Dashboard", m.View(), sz.w, sz.h, true)

		// 2. Jobs
		m.activeTab = TabJobs
		m.jobs.filterOpen = false
		AssertFrameFits(t, "Jobs", m.View(), sz.w, sz.h, true)

		// 3. Jobs + Filter
		m.jobs.filterOpen = true
		m.jobs.resize(m.contentWidth(), m.contentHeight())
		AssertFrameFits(t, "Jobs+Filter", m.View(), sz.w, sz.h, true)
		m.jobs.filterOpen = false
		m.jobs.resize(m.contentWidth(), m.contentHeight())

		// 4. JobDetailModal
		m.modal = ModalJobDetail
		m.mode = ModeModal
		m.jobDetailLoading = false
		m.jobDetailViewport.SetContent(renderJobDetailContent(*m.jobDetail, m.jobDetailViewport.Width))
		AssertFrameFits(t, "JobDetailModal", m.View(), sz.w, sz.h, false)
		m.modal = ModalNone
		m.mode = ModeNormal

		// 5. CVMatch (initial)
		m.activeTab = TabCVMatch
		savedRes := m.cvMatch.result
		m.cvMatch.result = nil
		AssertFrameFits(t, "CVMatch", m.View(), sz.w, sz.h, true)

		// 6. CVMatch + Results
		m.cvMatch.result = savedRes
		m.cvMatch.syncDetailViewport()
		AssertFrameFits(t, "CVMatch+Results", m.View(), sz.w, sz.h, true)

		// 7. Ops (Runs view)
		m.activeTab = TabOps
		m.ops.editingToken = false
		m.ops.rightView = opsViewRuns
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		AssertFrameFits(t, "Ops+Runs", m.View(), sz.w, sz.h, true)

		// 8. Ops + TokenInput
		m.ops.editingToken = true
		m.mode = ModeInput
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		AssertFrameFits(t, "Ops+TokenInput", m.View(), sz.w, sz.h, true)
		m.ops.editingToken = false
		m.mode = ModeNormal

		// 9. Ops + WorkersView (active progress + multiple workers)
		m.ops.rightView = opsViewWorkers
		savedPip := m.ops.pipeline
		eta := int64(45)
		lastErr := "timeout connecting upstream"
		m.ops.pipeline.Progress.Active = true
		m.ops.pipeline.Progress.Stage = "extracting"
		m.ops.pipeline.Progress.ETASeconds = &eta
		m.ops.pipeline.Progress.ActiveWorkers = 2
		m.ops.pipeline.Progress.LastError = &lastErr
		m.ops.pipeline.Progress.CurrentItems = []ActiveWorkerDTO{
			{PostingID: 42, Source: "vietnamworks", Title: "Senior Go Backend Engineer", Step: "extracting_llm", ElapsedSeconds: 8},
			{PostingID: 43, Source: "itviec", Title: "Staff DevOps Platform Engineer", Step: "embedding", ElapsedSeconds: 3},
		}
		m.crawlActive = true
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		AssertFrameFits(t, "Ops+WorkersActive", m.View(), sz.w, sz.h, true)
		m.ops.pipeline = savedPip
		m.crawlActive = false

		// 10. Ops + UsageTable
		m.ops.rightView = opsViewUsage
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		AssertFrameFits(t, "Ops+UsageTable", m.View(), sz.w, sz.h, true)

		// 11. HelpModal
		m.openHelpModal()
		AssertFrameFits(t, "HelpModal", m.View(), sz.w, sz.h, false)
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
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 35})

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
	// Switching to Tab 4 without token must NOT produce an HTTP 401 error toast
	if m.toastText != "" {
		t.Fatalf("expected no error toast when opening TabOps without token, got %q", m.toastText)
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
	// Non-key BlinkMsg must be forwarded without panicking
	_, _ = m.Update(cursor.BlinkMsg{})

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

	// Tab 2: filterOpen + Enter activates filter chip (does NOT open JobDetailModal)
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	if !m.jobs.filterOpen {
		t.Fatal("expected filterOpen=true after 'f'")
	}
	m.jobs.facets.Cities = []string{"Ho Chi Minh", "Ha Noi"}
	m.jobs.filterIdx = 0
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == ModalJobDetail || m.jobs.query.City != "Ho Chi Minh" {
		t.Fatalf("expected Enter on filter strip to cycle City filter, modal=%v city=%q", m.modal, m.jobs.query.City)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})

	// Tab 2: cursor clamps when fewer/empty items load, and empty state renders
	_, _ = m.Update(jobsLoadedMsg{resp: JobsListResponse{Items: []JobSummaryDTO{{ID: 1, Title: "A"}, {ID: 2, Title: "B"}}, Total: 2, Page: 1, PageSize: 20}})
	m.jobs.table.SetCursor(1)
	_, _ = m.Update(jobsLoadedMsg{resp: JobsListResponse{Items: []JobSummaryDTO{{ID: 1, Title: "A"}}, Total: 1, Page: 1, PageSize: 20}})
	if m.jobs.table.Cursor() != 0 {
		t.Fatalf("expected table cursor clamped to 0 on shorter result, got %d", m.jobs.table.Cursor())
	}
	_, _ = m.Update(jobsLoadedMsg{resp: JobsListResponse{Items: nil, Total: 0, Page: 1, PageSize: 20}})
	if m.jobs.table.Cursor() > 0 {
		t.Fatalf("expected table cursor <= 0 on empty result, got %d", m.jobs.table.Cursor())
	}
	if !strings.Contains(m.View(), "Không có công việc nào") {
		t.Fatal("expected empty-state message inside Tab 2 table card")
	}
	// Reloading non-empty items recovers cursor back to 0
	_, _ = m.Update(jobsLoadedMsg{resp: JobsListResponse{Items: []JobSummaryDTO{{ID: 1, Title: "A"}}, Total: 1, Page: 1, PageSize: 20}})
	if m.jobs.table.Cursor() != 0 {
		t.Fatalf("expected table cursor recovered to 0 after empty result, got %d", m.jobs.table.Cursor())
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
}

func TestModalsCVMatchAndOpsStateTransitions(t *testing.T) {
	c := NewClient("http://127.0.0.1:0", "")
	m := NewAppWithClient(c, Options{APIURL: "http://127.0.0.1:0"})
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 35})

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

	// Tab 3 CV Match: input isolation, focus cycling, Top-10 clamp, and hint check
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

	items := make([]CVMatchItemDTO, 12)
	for i := range items {
		items[i] = CVMatchItemDTO{
			Job:           JobSummaryDTO{ID: int64(i + 1), Title: "Staff Go", Company: "FinTech"},
			MatchScore:    92 - i,
			MatchReasons:  []string{"9 years Go"},
			SkillGaps:     []string{"Rust"},
			CVSuggestions: []string{"Add metrics"},
			SourceLinks:   []SourceLinkDTO{{Source: "itviec", URL: "https://itviec.com/jobs/9"}},
		}
	}
	_, _ = m.Update(cvMatchDoneMsg{resp: CVMatchResponse{
		CandidateCount: 12,
		Items:          items,
	}})
	cvView := m.View()
	if !strings.Contains(cvView, "92%") || !strings.Contains(cvView, "Staff Go") {
		t.Fatalf("expected CV match result in view, got %q", cvView)
	}
	if !strings.Contains(cvView, "x mở link · y chép") || strings.Contains(cvView, "x/1-9") {
		t.Fatalf("expected 'x mở link · y chép' hint without 'x/1-9'")
	}
	// Top-10 clamp
	for i := 0; i < 15; i++ {
		_, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if m.cvMatch.selectedIdx != 9 {
		t.Fatalf("expected selectedIdx clamped at 9, got %d", m.cvMatch.selectedIdx)
	}
	// Tab cycles focus to cvFocusDetail, where Down scrolls detailVP without changing selectedIdx
	if m.cvMatch.focus != cvFocusList {
		t.Fatalf("expected focus cvFocusList after match, got %v", m.cvMatch.focus)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.cvMatch.focus != cvFocusDetail {
		t.Fatalf("expected focus cvFocusDetail after Tab, got %v", m.cvMatch.focus)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.cvMatch.selectedIdx != 9 {
		t.Fatalf("expected selectedIdx unchanged when scrolling detailVP, got %d", m.cvMatch.selectedIdx)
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

	// Focus sync and gating on Tab 4
	errMsg := "upstream timeout 504"
	_, _ = m.Update(opsLoadedMsg{
		pipeline: PipelineStatusResponse{Pending: 1},
		sources:  []SourceConfigDTO{{Source: "vietnamworks", Enabled: true}},
		runs:     []CrawlRunDTO{{ID: 12, Source: "vietnamworks", Status: "failed", StartedAt: time.Now(), ErrorSummary: &errMsg}},
	})
	if !m.opsAutoPoll {
		t.Fatal("expected opsAutoPoll auto-enabled when Pending > 0")
	}
	// When opsFocusSources, Enter must NOT open CrawlErrorModal
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal == ModalCrawlError {
		t.Fatal("Enter on opsFocusSources should not open ModalCrawlError")
	}
	// Switch focus to table -> tables focused; Space/c must NOT trigger actions; Enter opens ModalCrawlError
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.ops.focus != opsFocusTable || !m.ops.runsTable.Focused() {
		t.Fatal("expected runsTable focused when switching to opsFocusTable")
	}
	if cmd := m.ops.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}}, m); cmd != nil {
		t.Fatal("'c' must be ignored when focus is opsFocusTable")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modal != ModalCrawlError || !strings.Contains(m.View(), "upstream timeout 504") {
		t.Fatal("expected CrawlError modal with error summary on Enter in opsFocusTable")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Auto-poll auto-disables once crawl/pipeline finishes
	_, _ = m.Update(opsLoadedMsg{
		pipeline: PipelineStatusResponse{Pending: 0, Processing: 0, Done: 5},
		sources:  []SourceConfigDTO{{Source: "vietnamworks", Enabled: true}},
		runs:     []CrawlRunDTO{{ID: 12, Source: "vietnamworks", Status: "success", StartedAt: time.Now()}},
	})
	if m.opsAutoPoll || m.crawlActive {
		t.Fatalf("expected opsAutoPoll and crawlActive false after completion, poll=%v active=%v", m.opsAutoPoll, m.crawlActive)
	}

	// [u] rotates rightView across Runs -> Workers -> Usage -> Runs
	m.ops.rightView = opsViewRuns
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if m.ops.rightView != opsViewWorkers {
		t.Fatalf("expected opsViewWorkers after 1st 'u', got %v", m.ops.rightView)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if m.ops.rightView != opsViewUsage {
		t.Fatalf("expected opsViewUsage after 2nd 'u', got %v", m.ops.rightView)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if m.ops.rightView != opsViewRuns {
		t.Fatalf("expected opsViewRuns after 3rd 'u', got %v", m.ops.rightView)
	}

	// Active Progress / DedupPending keeps auto-poll alive
	_, _ = m.Update(opsLoadedMsg{
		pipeline: PipelineStatusResponse{
			Done:     5,
			Progress: PipelineProgressDTO{Active: true, Stage: "deduping", DedupPending: 2},
		},
		sources: []SourceConfigDTO{{Source: "vietnamworks", Enabled: true}},
		runs:    []CrawlRunDTO{{ID: 12, Source: "vietnamworks", Status: "success", StartedAt: time.Now()}},
	})
	if !m.crawlActive || !m.opsAutoPoll {
		t.Fatalf("expected crawlActive and opsAutoPoll true when Progress.Active, active=%v poll=%v", m.crawlActive, m.opsAutoPoll)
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

	// Sanitize control chars for openURL
	if got := sanitizeControlChars("https://example.com/a\r\n\x1b\t"); got != "https://example.com/a" {
		t.Fatalf("sanitizeControlChars failed: %q", got)
	}

	// openCrawlErrorModal sanitizes control chars (\r/\n -> space, strips \x1b and control runes)
	badErr := "line1\r\nline2\x1b[31m\x00end"
	m.openCrawlErrorModal(CrawlRunDTO{
		ID:           99,
		Source:       "itviec",
		Status:       "failed",
		StartedAt:    time.Now(),
		ErrorSummary: &badErr,
	})
	vp := m.crawlErrorViewport.View()
	if strings.Contains(vp, "\x1b[31m") || strings.ContainsRune(vp, '\x00') || strings.ContainsRune(vp, '\r') {
		t.Fatalf("openCrawlErrorModal leaked control chars: %q", vp)
	}
	if !strings.Contains(vp, "line1 line2[31mend") {
		t.Fatalf("expected sanitized error summary in modal viewport, got: %q", vp)
	}
}

func TestTUICVMatchDisabledFromHealthz(t *testing.T) {
	c := NewClient("http://127.0.0.1:0", "")
	m := NewAppWithClient(c, Options{APIURL: "http://127.0.0.1:0"})
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 35})

	// Start on CVMatch tab, then healthz reports cv_match=false
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	if m.activeTab != TabCVMatch {
		t.Fatalf("expected TabCVMatch before healthz, got %v", m.activeTab)
	}

	_, _ = m.Update(healthResultMsg{
		resp: HealthResponse{
			Status:   "ok",
			DB:       "ok",
			Features: &HealthFeatures{CVMatch: false, InProcessCrawl: false},
		},
	})
	if m.cvMatchEnabled {
		t.Fatal("expected cvMatchEnabled to be false")
	}
	if m.activeTab != TabDashboard {
		t.Fatalf("expected fallback to TabDashboard when CVMatch disabled, got %v", m.activeTab)
	}

	// Tab bar must not show [3]
	tabBar := ansi.Strip(m.renderTabBar())
	if strings.Contains(tabBar, "[3]") {
		t.Fatalf("expected [3] hidden in tab bar, got %q", tabBar)
	}

	// Pressing '3' is ignored
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	if m.activeTab != TabDashboard {
		t.Fatalf("expected TabDashboard after pressing 3, got %v", m.activeTab)
	}

	// Cycling tabs skips TabCVMatch: Dashboard -> Jobs -> Ops -> Dashboard
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	if m.activeTab != TabJobs {
		t.Fatalf("expected TabJobs, got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	if m.activeTab != TabOps {
		t.Fatalf("expected TabOps (skipping TabCVMatch), got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{']'}})
	if m.activeTab != TabDashboard {
		t.Fatalf("expected TabDashboard, got %v", m.activeTab)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'['}})
	if m.activeTab != TabOps {
		t.Fatalf("expected TabOps on PrevTab, got %v", m.activeTab)
	}
}
