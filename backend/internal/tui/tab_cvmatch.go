package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/filepicker"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type cvSuggestionsMsg struct {
	items []CVFileCandidate
}

type cvMatchDoneMsg struct {
	resp CVMatchResponse
	err  error
}

type cvInputTarget int

const (
	cvInputNone cvInputTarget = iota
	cvInputPath
	cvInputMinSalary
)

var cvFilterLabels = []string{
	"Posted",
	"City",
	"WorkMode",
	"Level",
	"Role",
	"Source",
	"MinSal",
}

type cvMatchState struct {
	pathInput   textinput.Model
	salaryInput textinput.Model
	inputTarget cvInputTarget

	filePicker  filepicker.Model
	pickingFile bool

	cvValid     bool
	cvSize      int64
	cvKind      string
	cvErr       string
	suggestions []CVFileCandidate
	suggestIdx  int

	filterOpen bool
	filterIdx  int
	filter     CVMatchFilterDTO
	facets     FacetsResponse

	loading     bool
	result      *CVMatchResponse
	selectedIdx int
	detailVP    viewport.Model
	lastWidth   int
	lastHeight  int
}

func newCVMatchState() cvMatchState {
	pi := textinput.New()
	pi.Placeholder = "~/Documents/cv.pdf (hỗ trợ .pdf, .docx <= 5MB)"
	pi.CharLimit = 260
	pi.Prompt = "📄 "

	si := textinput.New()
	si.Placeholder = "Ví dụ: 25m hoặc 25000000"
	si.CharLimit = 32
	si.Prompt = "💰 "

	fp := filepicker.New()
	fp.AllowedTypes = []string{".pdf", ".docx"}
	fp.AutoHeight = false
	fp.ShowPermissions = false
	fp.Height = 10
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		fp.CurrentDirectory = home
	}

	vp := viewport.New(50, 14)

	return cvMatchState{
		pathInput:   pi,
		salaryInput: si,
		filePicker:  fp,
		filter: CVMatchFilterDTO{
			PostedWithin: 30,
		},
		detailVP: vp,
	}
}

func (c *cvMatchState) resize(width, height int) {
	c.lastWidth = width
	c.lastHeight = height
	c.pathInput.Width = max(24, width-32)
	c.salaryInput.Width = max(18, width-32)
	c.filePicker.Height = max(6, height-10)

	leftW := max(26, (width*40)/100)
	rightW := max(28, width-leftW-1)
	c.detailVP.Width = max(20, rightW-4)
	c.detailVP.Height = max(6, height-12)
	c.syncDetailViewport()
}

func (c *cvMatchState) discoverRecentCmd() tea.Cmd {
	return func() tea.Msg {
		return cvSuggestionsMsg{items: DiscoverRecentCVs(5)}
	}
}

func (c *cvMatchState) validateCurrentPath() {
	raw := strings.TrimSpace(c.pathInput.Value())
	if raw == "" {
		c.cvValid = false
		c.cvErr = ""
		c.cvKind = ""
		c.cvSize = 0
		return
	}
	sz, kind, err := ValidateCVFile(raw)
	if err != nil {
		c.cvValid = false
		c.cvErr = err.Error()
		c.cvKind = ""
		c.cvSize = sz
		return
	}
	c.cvValid = true
	c.cvErr = ""
	c.cvKind = kind
	c.cvSize = sz
}

func (c *cvMatchState) runMatchCmd(client *Client) tea.Cmd {
	path := strings.TrimSpace(c.pathInput.Value())
	filter := c.filter
	c.loading = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), cvMatchHTTPTimeout)
		defer cancel()
		resp, err := client.MatchCV(ctx, path, filter)
		return cvMatchDoneMsg{resp: resp, err: err}
	}
}

func (c *cvMatchState) updateFilePickerMsg(msg tea.Msg, _ *AppModel) tea.Cmd {
	var cmd tea.Cmd
	c.filePicker, cmd = c.filePicker.Update(msg)
	return cmd
}

func (c *cvMatchState) updateInput(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	if c.pickingFile {
		if msg.Type == tea.KeyEsc {
			c.pickingFile = false
			app.mode = ModeNormal
			app.syncKeyMapContext()
			return nil
		}
		var cmd tea.Cmd
		c.filePicker, cmd = c.filePicker.Update(msg)
		if ok, path := c.filePicker.DidSelectFile(msg); ok {
			c.pickingFile = false
			c.pathInput.SetValue(path)
			c.validateCurrentPath()
			app.mode = ModeNormal
			app.syncKeyMapContext()
			if c.cvValid {
				return app.setToast(toastSuccess, fmt.Sprintf("Đã chọn %s (%s)", c.cvKind, FormatBytes(c.cvSize)))
			}
			return app.setToast(toastWarn, c.cvErr)
		}
		if ok, _ := c.filePicker.DidSelectDisabledFile(msg); ok {
			return app.setToast(toastWarn, "Chỉ hỗ trợ chọn file .pdf hoặc .docx")
		}
		return cmd
	}

	if msg.Type == tea.KeyEsc {
		c.inputTarget = cvInputNone
		c.pathInput.Blur()
		c.salaryInput.Blur()
		app.mode = ModeNormal
		app.syncKeyMapContext()
		return nil
	}

	if msg.Type == tea.KeyEnter {
		switch c.inputTarget {
		case cvInputPath:
			c.validateCurrentPath()
			c.pathInput.Blur()
		case cvInputMinSalary:
			val, ok := ParseSalaryShortcut(c.salaryInput.Value())
			if !ok {
				return app.setToast(toastWarn, "Lương không hợp lệ (ví dụ: 25m)")
			}
			if val > 0 {
				c.filter.MinSalary = &val
			} else {
				c.filter.MinSalary = nil
			}
			c.salaryInput.Blur()
		}
		c.inputTarget = cvInputNone
		app.mode = ModeNormal
		app.syncKeyMapContext()
		return nil
	}

	var cmd tea.Cmd
	if c.inputTarget == cvInputPath {
		c.pathInput, cmd = c.pathInput.Update(msg)
		c.validateCurrentPath()
	} else if c.inputTarget == cvInputMinSalary {
		c.salaryInput, cmd = c.salaryInput.Update(msg)
	}
	return cmd
}

func (c *cvMatchState) update(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	switch {
	case key.Matches(msg, app.keys.EditCVPath):
		c.inputTarget = cvInputPath
		c.pathInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink

	case key.Matches(msg, app.keys.OpenPicker):
		c.pickingFile = true
		c.inputTarget = cvInputNone
		app.mode = ModeInput
		app.syncKeyMapContext()
		return c.filePicker.Init()

	case key.Matches(msg, app.keys.CycleQuick):
		if len(c.suggestions) == 0 {
			return app.setToast(toastInfo, "Không tìm thấy file PDF/DOCX <= 5MB trong ., ~/Downloads, ~/Documents")
		}
		cand := c.suggestions[c.suggestIdx%len(c.suggestions)]
		c.suggestIdx = (c.suggestIdx + 1) % len(c.suggestions)
		c.pathInput.SetValue(cand.Path)
		c.validateCurrentPath()
		return app.setToast(toastInfo, fmt.Sprintf("Đã chọn gợi ý: %s (%s · %s)", cand.Name, cand.Kind, FormatBytes(cand.Size)))

	case key.Matches(msg, app.keys.ToggleFilt):
		c.filterOpen = !c.filterOpen
		return nil

	case key.Matches(msg, app.keys.Left):
		if c.filterOpen {
			c.filterIdx = (c.filterIdx + len(cvFilterLabels) - 1) % len(cvFilterLabels)
		}
		return nil

	case key.Matches(msg, app.keys.Right):
		if c.filterOpen {
			c.filterIdx = (c.filterIdx + 1) % len(cvFilterLabels)
		}
		return nil

	case msg.String() == " ":
		if c.filterOpen {
			return c.activateFilterChip(app)
		}
		return nil

	case key.Matches(msg, app.keys.RunMatch):
		if app.cvMatching {
			return app.setToast(toastWarn, "Đang có tiến trình đối chiếu CV chạy nền")
		}
		c.validateCurrentPath()
		if !c.cvValid {
			msgErr := c.cvErr
			if msgErr == "" {
				msgErr = "Vui lòng chọn file CV hợp lệ trước"
			}
			return app.setToast(toastWarn, msgErr)
		}
		app.cvMatching = true
		app.cvMatchStart = time.Now()
		app.cvElapsedSec = 0
		return tea.Batch(
			c.runMatchCmd(app.client),
			tea.Tick(time.Second, func(time.Time) tea.Msg { return cvElapsedTickMsg{} }),
		)

	case key.Matches(msg, app.keys.Up):
		if c.result != nil && c.selectedIdx > 0 {
			c.selectedIdx--
			c.syncDetailViewport()
		}
		return nil

	case key.Matches(msg, app.keys.Down):
		if c.result != nil && c.selectedIdx < len(c.result.Items)-1 {
			c.selectedIdx++
			c.syncDetailViewport()
		}
		return nil

	case msg.String() == "pgdown":
		var cmd tea.Cmd
		c.detailVP, cmd = c.detailVP.Update(msg)
		return cmd

	case msg.String() == "pgup":
		var cmd tea.Cmd
		c.detailVP, cmd = c.detailVP.Update(msg)
		return cmd
	}

	// Open / copy source link of selected CV match item
	if c.result != nil && c.selectedIdx >= 0 && c.selectedIdx < len(c.result.Items) {
		links := safeLinks(c.result.Items[c.selectedIdx].SourceLinks)
		s := msg.String()
		if s == "x" && len(links) > 0 {
			return app.openURL(links[0].URL)
		}
		if s == "y" && len(links) > 0 {
			return app.copyOrShowURL(links[0].URL)
		}
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
			idx := int(s[0] - '1')
			if idx < len(links) {
				return app.openURL(links[idx].URL)
			}
		}
	}
	return nil
}

func (c *cvMatchState) activateFilterChip(app *AppModel) tea.Cmd {
	switch c.filterIdx {
	case 0: // PostedWithin (0, 7, 14, 30)
		switch c.filter.PostedWithin {
		case 30:
			c.filter.PostedWithin = 14
		case 14:
			c.filter.PostedWithin = 7
		case 7:
			c.filter.PostedWithin = 0
		default:
			c.filter.PostedWithin = 30
		}
	case 1: // City
		c.filter.City = cyclePtrOption(c.filter.City, c.facets.Cities)
	case 2: // WorkMode
		opts := c.facets.WorkModes
		if len(opts) == 0 {
			opts = []string{"remote", "hybrid", "onsite"}
		}
		c.filter.WorkMode = cyclePtrOption(c.filter.WorkMode, opts)
	case 3: // Level
		c.filter.Level = cyclePtrOption(c.filter.Level, c.facets.Levels)
	case 4: // Role
		c.filter.Role = cyclePtrOption(c.filter.Role, c.facets.Roles)
	case 5: // Source
		opts := c.facets.Sources
		if len(opts) == 0 {
			opts = []string{"vietnamworks", "topdev", "topcv", "itviec"}
		}
		c.filter.Source = cyclePtrOption(c.filter.Source, opts)
	case 6: // MinSalary
		c.inputTarget = cvInputMinSalary
		if c.filter.MinSalary != nil && *c.filter.MinSalary > 0 {
			c.salaryInput.SetValue(FormatVND(*c.filter.MinSalary))
		} else {
			c.salaryInput.SetValue("")
		}
		c.salaryInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink
	}
	return nil
}

func cyclePtrOption(cur *string, opts []string) *string {
	curVal := ""
	if cur != nil {
		curVal = *cur
	}
	next := cycleStringOption(curVal, opts)
	if next == "" {
		return nil
	}
	return &next
}

func (c *cvMatchState) syncDetailViewport() {
	if c.result == nil || len(c.result.Items) == 0 || c.selectedIdx < 0 || c.selectedIdx >= len(c.result.Items) {
		c.detailVP.SetContent(StyleMuted.Render("Chọn một kết quả ở danh sách bên trái để xem lý do khớp, skill gaps và gợi ý chỉnh CV."))
		return
	}
	it := c.result.Items[c.selectedIdx]
	w := max(24, c.detailVP.Width)
	var lines []string
	lines = append(lines, StyleTitle.Render(fmt.Sprintf("#%d · %s", c.selectedIdx+1, it.Job.Title)))
	lines = append(lines, StyleSubtitle.Render(it.Job.Company))
	lines = append(lines, "Điểm phù hợp: "+RenderScoreBar(it.MatchScore, min(20, max(10, w-24))))
	lines = append(lines, StyleDim.Render(fmt.Sprintf("Lương: %s · %s · %s",
		FormatSalaryRange(it.Job.SalaryMinVND, it.Job.SalaryMaxVND, it.Job.SalaryNegotiable),
		derefStr(it.Job.City, "-"),
		derefStr(it.Job.WorkMode, "-"))))

	lines = append(lines, "")
	lines = append(lines, StyleSuccess.Render("✓ Lý do phù hợp:"))
	if len(it.MatchReasons) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có)"))
	}
	for _, r := range it.MatchReasons {
		lines = append(lines, WrapText("  • "+r, w))
	}

	lines = append(lines, "")
	lines = append(lines, StyleWarning.Render("△ Kỹ năng còn thiếu (Skill Gaps):"))
	if len(it.SkillGaps) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có)"))
	}
	for _, g := range it.SkillGaps {
		lines = append(lines, WrapText("  • "+g, w))
	}

	lines = append(lines, "")
	lines = append(lines, StyleSubtitle.Render("✎ Gợi ý cải thiện CV:"))
	if len(it.CVSuggestions) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có)"))
	}
	for _, s := range it.CVSuggestions {
		lines = append(lines, WrapText("  • "+s, w))
	}

	links := safeLinks(it.SourceLinks)
	lines = append(lines, "")
	lines = append(lines, StyleSubtitle.Render("🔗 Liên kết tin gốc (x/1-9 mở, y chép):"))
	if len(links) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có liên kết hợp lệ)"))
	}
	for i, l := range links {
		lines = append(lines, fmt.Sprintf("  [%d] %s: %s", i+1, ShortSource(l.Source), l.URL))
	}

	c.detailVP.SetContent(strings.Join(lines, "\n"))
	c.detailVP.GotoTop()
}

func (c *cvMatchState) view(width, height int, matching bool, elapsed int) string {
	if c.pickingFile {
		box := StyleCardActive.Width(width).Height(height).Render(
			StyleSubtitle.Render("Chọn file CV (.pdf / .docx <= 5MB)") +
				StyleMuted.Render("  (Enter chọn · Backspace lên thư mục · Esc hủy)\n\n") +
				c.filePicker.View(),
		)
		return box
	}

	// File selection & status row
	statusBadge := StyleMuted.Render("Chưa chọn file")
	if c.cvValid {
		statusBadge = RenderBadge(fmt.Sprintf("✓ %s · %s", c.cvKind, FormatBytes(c.cvSize)), ColorBg, ColorSuccess)
	} else if c.cvErr != "" {
		statusBadge = RenderBadge("✗ "+Truncate(c.cvErr, 28), ColorBg, ColorDanger)
	}

	inputCard := StyleCard.Width(width).Render(
		lipgloss.JoinHorizontal(lipgloss.Center,
			lipgloss.NewStyle().Width(max(24, width-36)).Render(c.pathInput.View()),
			" ",
			statusBadge,
		) + "\n" +
			c.renderSuggestionsLine(width-4),
	)

	var parts []string
	parts = append(parts, inputCard)

	if c.filterOpen {
		parts = append(parts, c.renderFilterStrip(width))
	} else {
		actionLine := fmt.Sprintf("Bộ lọc: %s  |  [e] Nhập path  [Ctrl+O] Duyệt file  [g] Gợi ý  [f] Bộ lọc  [Ctrl+R] Đối chiếu CV",
			c.filterSummary())
		if matching {
			actionLine = StyleWarning.Render(fmt.Sprintf("⏳ Đang đối chiếu CV qua AI (%ds)... Bạn vẫn có thể chuyển sang tab khác.", elapsed))
		}
		parts = append(parts, StyleMuted.Render(Truncate(actionLine, width)))
	}

	usedH := 0
	for _, p := range parts {
		usedH += lipgloss.Height(p)
	}
	resH := max(6, height-usedH-1)
	parts = append(parts, c.renderResultsArea(width, resH))

	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (c *cvMatchState) renderSuggestionsLine(maxW int) string {
	if len(c.suggestions) == 0 {
		return StyleDim.Render("Gợi ý nhanh: Không thấy file PDF/DOCX <= 5MB ở ., ~/Downloads, ~/Documents (nhấn Ctrl+O để duyệt)")
	}
	var names []string
	for i, s := range c.suggestions {
		names = append(names, fmt.Sprintf("%d:%s(%s)", i+1, Truncate(s.Name, 18), s.Kind))
	}
	return StyleDim.Render("Gợi ý [g]: " + Truncate(strings.Join(names, " · "), max(16, maxW-12)))
}

func (c *cvMatchState) filterSummary() string {
	var parts []string
	if c.filter.PostedWithin > 0 {
		parts = append(parts, fmt.Sprintf("%d ngày", c.filter.PostedWithin))
	} else {
		parts = append(parts, "Mọi ngày")
	}
	if c.filter.City != nil {
		parts = append(parts, *c.filter.City)
	}
	if c.filter.WorkMode != nil {
		parts = append(parts, *c.filter.WorkMode)
	}
	if c.filter.Level != nil {
		parts = append(parts, *c.filter.Level)
	}
	if c.filter.Role != nil {
		parts = append(parts, *c.filter.Role)
	}
	if c.filter.Source != nil {
		parts = append(parts, ShortSource(*c.filter.Source))
	}
	if c.filter.MinSalary != nil {
		parts = append(parts, ">="+FormatVND(*c.filter.MinSalary))
	}
	return strings.Join(parts, " · ")
}

func (c *cvMatchState) renderFilterStrip(width int) string {
	vals := []string{
		postedLabel(c.filter.PostedWithin),
		orAll(derefStr(c.filter.City, "")),
		orAll(derefStr(c.filter.WorkMode, "")),
		orAll(derefStr(c.filter.Level, "")),
		orAll(derefStr(c.filter.Role, "")),
		orAll(ShortSourceOrAll(derefStr(c.filter.Source, ""))),
		minSalPtrLabel(c.filter.MinSalary),
	}
	chips := make([]string, len(cvFilterLabels))
	for i, lbl := range cvFilterLabels {
		txt := lbl + ": " + Truncate(vals[i], 12)
		if i == c.filterIdx {
			chips[i] = RenderBadge(txt, ColorBg, ColorCyan)
		} else {
			chips[i] = RenderBadge(txt, ColorText, ColorSurfaceElev)
		}
	}
	line2 := StyleDim.Render("←/→ chọn · Space đổi giá trị · Ctrl+R chạy đối chiếu · f ẩn bộ lọc")
	if c.inputTarget == cvInputMinSalary {
		line2 = c.salaryInput.View() + StyleDim.Render("  (Enter áp dụng · Esc hủy)")
	}
	return StyleCardActive.Width(width).Render(strings.Join(chips, " ") + "\n" + line2)
}

func minSalPtrLabel(p *int64) string {
	if p == nil || *p <= 0 {
		return "Tất cả"
	}
	return FormatVND(*p)
}

func (c *cvMatchState) renderResultsArea(width, height int) string {
	leftW := max(26, (width*40)/100)
	rightW := max(28, width-leftW-1)

	if c.result == nil {
		msg := "Chọn file CV (.pdf/.docx <= 5MB) rồi nhấn Ctrl+R để đối chiếu với các tin tuyển dụng mới nhất.\n" +
			"• File CV chỉ được đọc tạm trong RAM khi đối chiếu, không lưu vào cơ sở dữ liệu."
		return StyleCard.Width(width).Height(height).Render(StyleMuted.Render(msg))
	}
	if len(c.result.Items) == 0 {
		return StyleCard.Width(width).Height(height).Render(StyleWarning.Render("Không tìm thấy công việc phù hợp với bộ lọc hiện tại."))
	}

	var listLines []string
	listLines = append(listLines, StyleSubtitle.Render(fmt.Sprintf("Top %d kết quả (↑/↓ chọn)", len(c.result.Items))))
	innerLW := max(18, leftW-4)
	for i, it := range c.result.Items {
		if i >= 10 {
			break
		}
		prefix := "  "
		titleStyle := lipgloss.NewStyle().Foreground(ColorText)
		if i == c.selectedIdx {
			prefix = "▸ "
			titleStyle = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
		}
		line := fmt.Sprintf("%s#%d %s %s", prefix, i+1, RenderScoreBar(it.MatchScore, 6), titleStyle.Render(Truncate(it.Job.Title, max(8, innerLW-18))))
		listLines = append(listLines, line)
		if i == c.selectedIdx {
			listLines = append(listLines, StyleDim.Render("    "+Truncate(it.Job.Company+" · "+FormatSalaryRange(it.Job.SalaryMinVND, it.Job.SalaryMaxVND, it.Job.SalaryNegotiable), innerLW-4)))
		}
	}

	leftPane := StyleCard.Width(leftW).Height(height).Render(strings.Join(listLines, "\n"))
	c.detailVP.Width = max(20, rightW-4)
	c.detailVP.Height = max(4, height-2)
	rightPane := StyleCard.Width(rightW).Height(height).Render(c.detailVP.View())

	return lipgloss.JoinHorizontal(lipgloss.Top, leftPane, " ", rightPane)
}
