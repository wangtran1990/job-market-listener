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

type cvFocus int

const (
	cvFocusPanel cvFocus = iota
	cvFocusList
	cvFocusDetail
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
	focus       cvFocus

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
		focus:       cvFocusPanel,
		filter: CVMatchFilterDTO{
			PostedWithin: 30,
		},
		detailVP: vp,
	}
}

func (c *cvMatchState) filterCardHeight(width int) int {
	if width >= 116 {
		return 4
	}
	return 5
}

func (c *cvMatchState) layoutMetrics(width, height int) (inputCardH, filterAreaH, resH, leftW, rightW int) {
	inputCardH = 4
	if c.filterOpen {
		filterAreaH = c.filterCardHeight(width)
	} else {
		filterAreaH = 1
	}
	resH = max(5, height-inputCardH-filterAreaH)
	leftW = min(max(24, width-24), max(24, (width*40)/100))
	if leftW < 20 {
		leftW = width / 2
	}
	rightW = max(18, width-leftW-1)
	return inputCardH, filterAreaH, resH, leftW, rightW
}

func (c *cvMatchState) resize(width, height int) {
	c.lastWidth = width
	c.lastHeight = height
	c.pathInput.Width = max(16, width-38)
	c.salaryInput.Width = max(16, width-36)
	c.filePicker.Height = max(4, height-6)

	_, _, resH, _, rightW := c.layoutMetrics(width, height)
	c.detailVP.Width = max(16, rightW-4)
	c.detailVP.Height = max(3, resH-3)
	c.syncDetailViewport()
}

func (c *cvMatchState) maxSelectableIdx() int {
	if c.result == nil || len(c.result.Items) == 0 {
		return -1
	}
	return min(10, len(c.result.Items)) - 1
}

func (c *cvMatchState) clampSelectedIdx() {
	maxIdx := c.maxSelectableIdx()
	if maxIdx < 0 {
		c.selectedIdx = 0
		return
	}
	if c.selectedIdx < 0 {
		c.selectedIdx = 0
	} else if c.selectedIdx > maxIdx {
		c.selectedIdx = maxIdx
	}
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

func (c *cvMatchState) updateNonKey(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	if c.pickingFile {
		c.filePicker, cmd = c.filePicker.Update(msg)
		return cmd
	}
	switch c.inputTarget {
	case cvInputPath:
		c.pathInput, cmd = c.pathInput.Update(msg)
	case cvInputMinSalary:
		c.salaryInput, cmd = c.salaryInput.Update(msg)
	}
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
	case msg.Type == tea.KeyTab || msg.String() == "tab":
		if c.result != nil && len(c.result.Items) > 0 {
			c.focus = (c.focus + 1) % 3
		} else {
			c.focus = cvFocusPanel
		}
		return nil

	case key.Matches(msg, app.keys.EditCVPath):
		c.focus = cvFocusPanel
		c.inputTarget = cvInputPath
		c.pathInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink

	case key.Matches(msg, app.keys.OpenPicker):
		c.focus = cvFocusPanel
		c.pickingFile = true
		c.inputTarget = cvInputNone
		c.resize(app.contentWidth(), app.contentHeight())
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
		if c.filterOpen {
			c.focus = cvFocusPanel
		}
		c.resize(app.contentWidth(), app.contentHeight())
		return nil

	case key.Matches(msg, app.keys.Left):
		if c.filterOpen && c.focus == cvFocusPanel {
			c.filterIdx = (c.filterIdx + len(cvFilterLabels) - 1) % len(cvFilterLabels)
		}
		return nil

	case key.Matches(msg, app.keys.Right):
		if c.filterOpen && c.focus == cvFocusPanel {
			c.filterIdx = (c.filterIdx + 1) % len(cvFilterLabels)
		}
		return nil

	case msg.String() == " " || key.Matches(msg, app.keys.Enter):
		if c.filterOpen && c.focus == cvFocusPanel {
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
		if c.focus == cvFocusDetail {
			var cmd tea.Cmd
			c.detailVP, cmd = c.detailVP.Update(msg)
			return cmd
		}
		if c.result != nil && c.selectedIdx > 0 {
			c.selectedIdx--
			c.syncDetailViewport()
		}
		return nil

	case key.Matches(msg, app.keys.Down):
		if c.focus == cvFocusDetail {
			var cmd tea.Cmd
			c.detailVP, cmd = c.detailVP.Update(msg)
			return cmd
		}
		maxIdx := c.maxSelectableIdx()
		if maxIdx >= 0 && c.selectedIdx < maxIdx {
			c.selectedIdx++
			c.syncDetailViewport()
		}
		return nil

	case msg.String() == "pgdown", msg.String() == "pgup":
		var cmd tea.Cmd
		c.detailVP, cmd = c.detailVP.Update(msg)
		return cmd
	}

	// Open / copy source link of selected CV match item
	c.clampSelectedIdx()
	if c.result != nil && c.selectedIdx >= 0 && c.selectedIdx < len(c.result.Items) {
		links := safeLinks(c.result.Items[c.selectedIdx].SourceLinks)
		s := msg.String()
		if s == "x" && len(links) > 0 {
			return app.openURL(links[0].URL)
		}
		if s == "y" && len(links) > 0 {
			return app.copyOrShowURL(links[0].URL)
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
			opts = []string{"vietnamworks", "topdev", "itviec", "greenhouse", "smartrecruiters", "ashby"}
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
	c.clampSelectedIdx()
	if c.result == nil || len(c.result.Items) == 0 || c.selectedIdx < 0 || c.selectedIdx >= len(c.result.Items) {
		c.detailVP.SetContent(StyleMuted.Render("Chọn một kết quả ở danh sách bên trái để xem lý do khớp, skill gaps và gợi ý chỉnh CV."))
		return
	}
	it := c.result.Items[c.selectedIdx]
	w := max(20, c.detailVP.Width)
	var lines []string
	lines = append(lines, StyleTitle.Render(fmt.Sprintf("#%d · %s", c.selectedIdx+1, it.Job.Title)))
	lines = append(lines, StyleSubtitle.Render(it.Job.Company))
	lines = append(lines, "Điểm phù hợp: "+RenderScoreBar(it.MatchScore, min(20, max(8, w-24))))
	lines = append(lines, WrapText(StyleDim.Render(fmt.Sprintf("Lương: %s · %s · %s",
		FormatSalaryRange(it.Job.SalaryMinVND, it.Job.SalaryMaxVND, it.Job.SalaryNegotiable),
		derefStr(it.Job.City, "-"),
		derefStr(it.Job.WorkMode, "-"))), w))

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
	lines = append(lines, StyleSubtitle.Render("🔗 Liên kết tin gốc (x mở link · y chép):"))
	if len(links) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có liên kết hợp lệ)"))
	}
	for i, l := range links {
		lines = append(lines, WrapText(fmt.Sprintf("  [%d] %s: %s", i+1, ShortSource(l.Source), l.URL), w))
	}

	c.detailVP.SetContent(strings.Join(lines, "\n"))
	c.detailVP.GotoTop()
}

func (c *cvMatchState) view(width, height int, matching bool, elapsed int) string {
	if c.pickingFile {
		title := StyleSubtitle.Render("Chọn file CV (.pdf / .docx <= 5MB)") +
			StyleMuted.Render("  (Enter chọn · Backspace lên thư mục · Esc hủy)")
		fpLines := append([]string{""}, strings.Split(c.filePicker.View(), "\n")...)
		return RenderCard(title, fpLines, width, height, true)
	}

	inputCardH, _, resH, leftW, rightW := c.layoutMetrics(width, height)

	statusBadge := StyleMuted.Render("Chưa chọn file")
	if c.cvValid {
		statusBadge = RenderBadge(fmt.Sprintf("✓ %s · %s", c.cvKind, FormatBytes(c.cvSize)), ColorBg, ColorSuccess)
	} else if c.cvErr != "" {
		statusBadge = RenderBadge("✗ "+TruncateANSI(c.cvErr, 26), ColorBg, ColorDanger)
	}

	innerInputW := max(16, width-4)
	badgeW := lipgloss.Width(statusBadge)
	pathSlotW := max(12, innerInputW-badgeW-1)
	row1 := lipgloss.JoinHorizontal(lipgloss.Center,
		PadRightANSI(c.pathInput.View(), pathSlotW),
		" ",
		statusBadge,
	)
	row2 := c.renderSuggestionsLine(innerInputW)
	panelActive := c.focus == cvFocusPanel || c.inputTarget == cvInputPath
	inputCard := RenderCard("", []string{row1, row2}, width, inputCardH, panelActive && !c.filterOpen)

	parts := []string{inputCard}

	if c.filterOpen {
		parts = append(parts, c.renderFilterStrip(width))
	} else {
		actionLine := fmt.Sprintf("Bộ lọc: %s  |  [e] Nhập path  [Ctrl+O] Duyệt  [g] Gợi ý  [f] Lọc  [Ctrl+R] Đối chiếu  [Tab] Đổi vùng",
			c.filterSummary())
		if matching {
			actionLine = StyleWarning.Render(fmt.Sprintf("⏳ Đang đối chiếu CV qua AI (%ds)... Bạn vẫn có thể chuyển sang tab khác.", elapsed))
		} else {
			actionLine = StyleMuted.Render(actionLine)
		}
		parts = append(parts, TruncateANSI(actionLine, width))
	}

	parts = append(parts, c.renderResultsArea(width, resH, leftW, rightW))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (c *cvMatchState) renderSuggestionsLine(maxW int) string {
	if len(c.suggestions) == 0 {
		return StyleDim.Render(TruncateANSI("Gợi ý nhanh: Không thấy file PDF/DOCX <= 5MB ở ., ~/Downloads, ~/Documents (nhấn Ctrl+O để duyệt)", maxW))
	}
	var names []string
	for i, s := range c.suggestions {
		names = append(names, fmt.Sprintf("%d:%s(%s)", i+1, TruncateANSI(s.Name, 18), s.Kind))
	}
	return StyleDim.Render(TruncateANSI("Gợi ý [g]: "+strings.Join(names, " · "), maxW))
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
	maxValW := 10
	if width < 95 {
		maxValW = 7
	}
	for i, lbl := range cvFilterLabels {
		txt := lbl + ":" + TruncateANSI(vals[i], maxValW)
		if i == c.filterIdx {
			chips[i] = RenderBadge(txt, ColorBg, ColorCyan)
		} else {
			chips[i] = RenderBadge(txt, ColorText, ColorSurfaceElev)
		}
	}

	var lines []string
	if width >= 116 {
		lines = append(lines, strings.Join(chips, " "))
	} else {
		lines = append(lines, strings.Join(chips[:4], " "))
		lines = append(lines, strings.Join(chips[4:], " "))
	}
	line2 := StyleDim.Render("←/→ chọn · Enter/Space đổi giá trị · Ctrl+R chạy đối chiếu · f ẩn bộ lọc")
	if c.inputTarget == cvInputMinSalary {
		line2 = c.salaryInput.View() + StyleDim.Render("  (Enter áp dụng · Esc hủy)")
	}
	lines = append(lines, line2)
	return RenderCard("", lines, width, c.filterCardHeight(width), true)
}

func minSalPtrLabel(p *int64) string {
	if p == nil || *p <= 0 {
		return "Tất cả"
	}
	return FormatVND(*p)
}

func (c *cvMatchState) renderResultsArea(width, height, leftW, rightW int) string {
	if c.result == nil {
		lines := []string{
			StyleMuted.Render("Chọn file CV (.pdf/.docx <= 5MB) rồi nhấn Ctrl+R để đối chiếu với các tin tuyển dụng mới nhất."),
			StyleMuted.Render("• File CV chỉ được đọc tạm trong RAM khi đối chiếu, không lưu vào cơ sở dữ liệu."),
		}
		return RenderCard("", lines, width, height, false)
	}
	if len(c.result.Items) == 0 {
		return RenderCard("", []string{StyleWarning.Render("Không tìm thấy công việc phù hợp với bộ lọc hiện tại.")}, width, height, false)
	}

	selIdx := c.selectedIdx
	maxIdx := c.maxSelectableIdx()
	if selIdx < 0 {
		selIdx = 0
	} else if maxIdx >= 0 && selIdx > maxIdx {
		selIdx = maxIdx
	}

	topCount := min(10, len(c.result.Items))
	listTitle := StyleSubtitle.Render(fmt.Sprintf("Top %d kết quả (↑/↓ chọn · Tab đổi vùng)", topCount))
	if c.focus == cvFocusList {
		listTitle = StyleSubtitle.Render(fmt.Sprintf("▸ Top %d kết quả (↑/↓ chọn · Tab đổi vùng)", topCount))
	}

	innerLW := max(14, leftW-4)
	var listLines []string
	for i := 0; i < topCount; i++ {
		it := c.result.Items[i]
		prefix := "  "
		titleStyle := lipgloss.NewStyle().Foreground(ColorText)
		if i == selIdx {
			prefix = "▸ "
			titleStyle = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
		}
		scorePart := RenderScoreBar(it.MatchScore, 5)
		idxLabel := fmt.Sprintf("#%-2d", i+1)
		titleBudget := max(6, innerLW-lipgloss.Width(prefix)-lipgloss.Width(idxLabel)-1-lipgloss.Width(scorePart)-1)
		line := fmt.Sprintf("%s%s %s %s", prefix, idxLabel, scorePart, titleStyle.Render(TruncateANSI(it.Job.Title, titleBudget)))
		listLines = append(listLines, line)
		if i == selIdx {
			sub := "    " + it.Job.Company + " · " + FormatSalaryRange(it.Job.SalaryMinVND, it.Job.SalaryMaxVND, it.Job.SalaryNegotiable)
			listLines = append(listLines, StyleDim.Render(sub))
		}
	}

	leftPane := RenderCard(listTitle, listLines, leftW, height, c.focus == cvFocusList)
	vpLines := strings.Split(c.detailVP.View(), "\n")
	rightTitle := StyleSubtitle.Render("Chi tiết phân tích") + StyleDim.Render(" (Tab cuộn · x mở link · y chép)")
	if c.focus == cvFocusDetail {
		rightTitle = StyleSubtitle.Render("▸ Chi tiết phân tích") + StyleDim.Render(" (↑/↓ cuộn · x mở link · y chép)")
	}
	rightPane := RenderCard(rightTitle, vpLines, rightW, height, c.focus == cvFocusDetail)

	return lipgloss.JoinHorizontal(lipgloss.Top, leftPane, " ", rightPane)
}
