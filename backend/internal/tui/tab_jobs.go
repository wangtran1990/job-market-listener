package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type facetsLoadedMsg struct {
	facets FacetsResponse
	err    error
}

type jobsLoadedMsg struct {
	resp JobsListResponse
	err  error
}

type jobDetailLoadedMsg struct {
	detail JobDetailDTO
	err    error
}

type jobInputTarget int

const (
	jobInputNone jobInputTarget = iota
	jobInputSearch
	jobInputSkill
	jobInputMinSalary
)

var jobFilterLabels = []string{
	"City",
	"Role",
	"Level",
	"WorkMode",
	"Source",
	"Skill",
	"Posted",
	"MinSal",
}

type jobsState struct {
	searchInput textinput.Model
	filterInput textinput.Model
	inputTarget jobInputTarget

	filterOpen bool
	filterIdx  int

	query  JobsQuery
	facets FacetsResponse

	table      table.Model
	items      []JobSummaryDTO
	total      int64
	loading    bool
	loaded     bool
	lastErr    string
	lastWidth  int
	lastHeight int
}

func newJobsState() jobsState {
	si := textinput.New()
	si.Placeholder = "Tìm theo chức danh, công ty, kỹ năng..."
	si.CharLimit = 120
	si.Prompt = "🔍 "

	fi := textinput.New()
	fi.Placeholder = "Nhập giá trị..."
	fi.CharLimit = 64
	fi.Prompt = "✎ "

	t := table.New(
		table.WithColumns(buildJobColumns(100)),
		table.WithFocused(true),
		table.WithHeight(12),
	)
	km := table.DefaultKeyMap()
	km.PageDown = key.NewBinding(key.WithKeys("pgdown"))
	km.PageUp = key.NewBinding(key.WithKeys("pgup"))
	km.HalfPageUp = key.NewBinding(key.WithKeys("ctrl+u"))
	km.HalfPageDown = key.NewBinding(key.WithKeys("ctrl+d"))
	t.KeyMap = km

	st := table.DefaultStyles()
	st.Header = st.Header.
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(ColorBorder).
		BorderBottom(true).
		Foreground(ColorCyan).
		Bold(true)
	st.Selected = st.Selected.
		Foreground(ColorText).
		Background(ColorPrimary).
		Bold(true)
	t.SetStyles(st)

	return jobsState{
		searchInput: si,
		filterInput: fi,
		query: JobsQuery{
			Sort:     "last_seen_at",
			Page:     1,
			PageSize: 20,
		},
		table: t,
	}
}

// buildJobColumns computes 7 column widths for a card of outer width `cardWidth`.
// It explicitly subtracts len(cols)*2 for bubbles/table's default Padding(0, 1).
func buildJobColumns(cardWidth int) []table.Column {
	const numCols = 7
	innerW := max(20, cardWidth-4)
	usable := max(numCols*2, innerW-numCols*2)

	lvlW := min(8, max(4, usable/12))
	salW := min(14, max(6, usable/7))
	cityW := min(11, max(5, usable/10))
	modeW := min(7, max(4, usable/14))
	srcW := min(10, max(4, usable/11))

	rem := usable - (lvlW + salW + cityW + modeW + srcW)
	if rem < 8 {
		lvlW, salW, cityW, modeW, srcW = 4, 6, 5, 4, 4
		rem = max(4, usable-(lvlW+salW+cityW+modeW+srcW))
	}
	titleW := max(2, (rem*60)/100)
	compW := max(2, rem-titleW)

	return []table.Column{
		{Title: "Chức danh", Width: titleW},
		{Title: "Công ty", Width: compW},
		{Title: "Level", Width: lvlW},
		{Title: "Lương", Width: salW},
		{Title: "Thành phố", Width: cityW},
		{Title: "Mode", Width: modeW},
		{Title: "Nguồn", Width: srcW},
	}
}

func (j *jobsState) metaText() string {
	sortLabel := "Mới cập nhật"
	switch j.query.Sort {
	case "posted_at_desc":
		sortLabel = "Ngày đăng mới"
	case "salary_desc":
		sortLabel = "Lương cao nhất"
	}
	totalPages := max(1, int((j.total+int64(max(1, j.query.PageSize))-1)/int64(max(1, j.query.PageSize))))
	meta := fmt.Sprintf("Tổng: %d · Trang %d/%d · %s", j.total, j.query.Page, totalPages, sortLabel)
	if j.loading {
		meta += " · Đang tải..."
	}
	return meta
}

func (j *jobsState) searchLayout(width int) (searchCardW, metaW int) {
	meta := j.metaText()
	mw := lipgloss.Width(meta)
	minSearch := min(width-12, max(24, (width*42)/100))
	searchCardW = max(minSearch, width-mw-1)
	if searchCardW > width-10 {
		searchCardW = max(20, width-10)
	}
	metaW = max(8, width-searchCardW-1)
	return searchCardW, metaW
}

func (j *jobsState) filterCardHeight(width int) int {
	if width >= 120 {
		return 4
	}
	return 5
}

func (j *jobsState) layoutHeights(width, height int) (tblCardH int) {
	usedH := 3 // search card height = 3
	if j.filterOpen {
		usedH += j.filterCardHeight(width)
	} else if j.hasActiveFilters() {
		usedH++
	}
	if j.lastErr != "" {
		usedH++
	}
	// Reserve 1 line for bottom pagination/hints bar.
	return max(4, height-usedH-1)
}

func (j *jobsState) resize(width, height int) {
	j.lastWidth = width
	j.lastHeight = height
	searchCardW, _ := j.searchLayout(width)
	j.searchInput.Width = max(12, searchCardW-8)
	j.filterInput.Width = max(14, width-32)
	j.table.SetColumns(buildJobColumns(width))
	tblCardH := j.layoutHeights(width, height)
	j.table.SetHeight(max(3, tblCardH-2))
	j.syncRows()
}

func (j *jobsState) resetFilters() {
	j.query = JobsQuery{
		Sort:     j.query.Sort,
		Page:     1,
		PageSize: 20,
	}
	j.searchInput.SetValue("")
}

func (m *AppModel) fetchFacetsCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()
		f, err := m.client.Facets(ctx)
		return facetsLoadedMsg{facets: f, err: err}
	}
}

func (j *jobsState) fetchCmd(c *Client) tea.Cmd {
	j.loading = true
	q := j.query
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()
		resp, err := c.ListJobs(ctx, q)
		return jobsLoadedMsg{resp: resp, err: err}
	}
}

func (j *jobsState) handleLoaded(msg jobsLoadedMsg) tea.Cmd {
	j.loading = false
	if msg.err != nil {
		j.lastErr = msg.err.Error()
		if j.lastWidth > 0 && j.lastHeight > 0 {
			j.resize(j.lastWidth, j.lastHeight)
		}
		return nil
	}
	j.lastErr = ""
	j.loaded = true
	j.items = msg.resp.Items
	j.total = msg.resp.Total
	if msg.resp.Page > 0 {
		j.query.Page = msg.resp.Page
	}
	if msg.resp.PageSize > 0 {
		j.query.PageSize = msg.resp.PageSize
	}
	j.syncRows()
	if len(j.items) == 0 {
		j.table.SetCursor(0)
	} else if j.table.Cursor() >= len(j.items) {
		j.table.SetCursor(len(j.items) - 1)
	}
	if j.lastWidth > 0 && j.lastHeight > 0 {
		j.resize(j.lastWidth, j.lastHeight)
	}
	return nil
}

func (j *jobsState) syncRows() {
	cols := j.table.Columns()
	colW := func(idx int, def int) int {
		if idx < len(cols) && cols[idx].Width > 0 {
			return cols[idx].Width
		}
		return def
	}
	rows := make([]table.Row, len(j.items))
	for i, it := range j.items {
		rows[i] = table.Row{
			TruncateANSI(it.Title, colW(0, 20)),
			TruncateANSI(it.Company, colW(1, 14)),
			TruncateANSI(derefStr(it.Level, "-"), colW(2, 8)),
			TruncateANSI(FormatSalaryRange(it.SalaryMinVND, it.SalaryMaxVND, it.SalaryNegotiable), colW(3, 14)),
			TruncateANSI(derefStr(it.City, "-"), colW(4, 11)),
			TruncateANSI(derefStr(it.WorkMode, "-"), colW(5, 7)),
			TruncateANSI(ShortSources(it.Sources), colW(6, 10)),
		}
	}
	j.table.SetRows(rows)
	if len(rows) > 0 {
		if j.table.Cursor() < 0 {
			j.table.SetCursor(0)
		} else if j.table.Cursor() >= len(rows) {
			j.table.SetCursor(len(rows) - 1)
		}
	}
}

func (j *jobsState) updateNonKey(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch j.inputTarget {
	case jobInputSearch:
		j.searchInput, cmd = j.searchInput.Update(msg)
	case jobInputSkill, jobInputMinSalary:
		j.filterInput, cmd = j.filterInput.Update(msg)
	}
	return cmd
}

func (j *jobsState) updateInput(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	if msg.Type == tea.KeyEsc {
		j.inputTarget = jobInputNone
		j.searchInput.Blur()
		j.filterInput.Blur()
		app.mode = ModeNormal
		app.syncKeyMapContext()
		return nil
	}

	if msg.Type == tea.KeyEnter {
		switch j.inputTarget {
		case jobInputSearch:
			j.query.Query = strings.TrimSpace(j.searchInput.Value())
			j.query.Page = 1
			j.searchInput.Blur()
		case jobInputSkill:
			j.query.Skill = strings.TrimSpace(j.filterInput.Value())
			j.query.Page = 1
			j.filterInput.Blur()
		case jobInputMinSalary:
			raw := strings.TrimSpace(j.filterInput.Value())
			val, ok := ParseSalaryShortcut(raw)
			if !ok {
				return app.setToast(toastWarn, "Lương không hợp lệ (ví dụ: 25m hoặc 25000000)")
			}
			j.query.MinSalary = val
			j.query.Page = 1
			j.filterInput.Blur()
		}
		j.inputTarget = jobInputNone
		app.mode = ModeNormal
		app.syncKeyMapContext()
		j.table.SetCursor(0)
		return j.fetchCmd(app.client)
	}

	var cmd tea.Cmd
	if j.inputTarget == jobInputSearch {
		j.searchInput, cmd = j.searchInput.Update(msg)
	} else {
		j.filterInput, cmd = j.filterInput.Update(msg)
	}
	return cmd
}

func (j *jobsState) update(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	switch {
	case key.Matches(msg, app.keys.Search):
		j.inputTarget = jobInputSearch
		j.searchInput.SetValue(j.query.Query)
		j.searchInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink

	case key.Matches(msg, app.keys.ToggleFilt):
		j.filterOpen = !j.filterOpen
		j.resize(app.contentWidth(), app.contentHeight())
		return nil

	case key.Matches(msg, app.keys.CycleSort):
		switch j.query.Sort {
		case "last_seen_at":
			j.query.Sort = "posted_at_desc"
		case "posted_at_desc":
			j.query.Sort = "salary_desc"
		default:
			j.query.Sort = "last_seen_at"
		}
		j.query.Page = 1
		j.table.SetCursor(0)
		return j.fetchCmd(app.client)

	case key.Matches(msg, app.keys.ClearFilt):
		j.resetFilters()
		j.table.SetCursor(0)
		j.resize(app.contentWidth(), app.contentHeight())
		return tea.Batch(j.fetchCmd(app.client), app.setToast(toastInfo, "Đã xóa toàn bộ bộ lọc"))

	case key.Matches(msg, app.keys.PageNext):
		totalPages := max(1, int((j.total+int64(max(1, j.query.PageSize))-1)/int64(max(1, j.query.PageSize))))
		if j.query.Page < totalPages {
			j.query.Page++
			j.table.SetCursor(0)
			return j.fetchCmd(app.client)
		}
		return nil

	case key.Matches(msg, app.keys.PagePrev):
		if j.query.Page > 1 {
			j.query.Page--
			j.table.SetCursor(0)
			return j.fetchCmd(app.client)
		}
		return nil

	case key.Matches(msg, app.keys.Left):
		if j.filterOpen {
			j.filterIdx = (j.filterIdx + len(jobFilterLabels) - 1) % len(jobFilterLabels)
		}
		return nil

	case key.Matches(msg, app.keys.Right):
		if j.filterOpen {
			j.filterIdx = (j.filterIdx + 1) % len(jobFilterLabels)
		}
		return nil

	case msg.String() == " ":
		if j.filterOpen {
			return j.activateFilterChip(app)
		}
		return nil

	case key.Matches(msg, app.keys.Enter):
		if j.filterOpen {
			return j.activateFilterChip(app)
		}
		idx := j.table.Cursor()
		if idx >= 0 && idx < len(j.items) {
			return app.openJobDetailModal(j.items[idx].ID)
		}
		return nil
	}

	var cmd tea.Cmd
	j.table, cmd = j.table.Update(msg)
	return cmd
}

func (j *jobsState) activateFilterChip(app *AppModel) tea.Cmd {
	switch j.filterIdx {
	case 0: // City
		j.query.City = cycleStringOption(j.query.City, j.facets.Cities)
	case 1: // Role
		j.query.Role = cycleStringOption(j.query.Role, j.facets.Roles)
	case 2: // Level
		j.query.Level = cycleStringOption(j.query.Level, j.facets.Levels)
	case 3: // WorkMode
		opts := j.facets.WorkModes
		if len(opts) == 0 {
			opts = []string{"remote", "hybrid", "onsite"}
		}
		j.query.WorkMode = cycleStringOption(j.query.WorkMode, opts)
	case 4: // Source
		opts := j.facets.Sources
		if len(opts) == 0 {
			opts = []string{"vietnamworks", "topdev", "itviec", "greenhouse", "smartrecruiters", "ashby"}
		}
		j.query.Source = cycleStringOption(j.query.Source, opts)
	case 5: // Skill inline textinput
		j.inputTarget = jobInputSkill
		j.filterInput.Placeholder = "Nhập tên skill (trống = tất cả)..."
		j.filterInput.SetValue(j.query.Skill)
		j.filterInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink
	case 6: // PostedWithin
		switch j.query.PostedWithin {
		case 0:
			j.query.PostedWithin = 7
		case 7:
			j.query.PostedWithin = 14
		case 14:
			j.query.PostedWithin = 30
		default:
			j.query.PostedWithin = 0
		}
	case 7: // MinSalary inline textinput
		j.inputTarget = jobInputMinSalary
		j.filterInput.Placeholder = "Ví dụ: 25m hoặc 25000000 (trống = tất cả)"
		if j.query.MinSalary > 0 {
			j.filterInput.SetValue(FormatVND(j.query.MinSalary))
		} else {
			j.filterInput.SetValue("")
		}
		j.filterInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink
	}
	j.query.Page = 1
	j.table.SetCursor(0)
	return j.fetchCmd(app.client)
}

func cycleStringOption(cur string, opts []string) string {
	if len(opts) == 0 {
		return ""
	}
	if cur == "" {
		return opts[0]
	}
	for i, v := range opts {
		if v == cur {
			if i+1 < len(opts) {
				return opts[i+1]
			}
			return ""
		}
	}
	return opts[0]
}

func (j *jobsState) view(width, height int) string {
	searchCardW, metaW := j.searchLayout(width)
	searchCard := RenderCard("", []string{j.searchInput.View()}, searchCardW, 3, j.inputTarget == jobInputSearch)
	metaRendered := StyleMuted.Render(TruncateANSI(j.metaText(), metaW))
	searchLine := lipgloss.JoinHorizontal(lipgloss.Center, searchCard, " ", metaRendered)

	parts := []string{searchLine}

	if j.filterOpen {
		parts = append(parts, j.renderFilterStrip(width))
	} else if j.hasActiveFilters() {
		summary := TruncateANSI("Đang lọc: "+j.activeFiltersSummary()+"  (nhấn [f] sửa, [c] xóa)", width)
		parts = append(parts, StyleMuted.Render(summary))
	}

	if j.lastErr != "" {
		parts = append(parts, StyleDanger.Render(TruncateANSI("Lỗi: "+strings.ReplaceAll(j.lastErr, "\n", " "), width)))
	}

	tblCardH := j.layoutHeights(width, height)
	var tblLines []string
	if len(j.items) == 0 {
		emptyMsg := "Không có công việc nào phù hợp với bộ lọc hiện tại. Nhấn [f] để chỉnh bộ lọc hoặc [c] để xóa lọc."
		if j.loading {
			emptyMsg = "Đang tải danh sách công việc..."
		} else if !j.loaded {
			emptyMsg = "Chưa có dữ liệu. Nhấn [r] để tải danh sách công việc."
		}
		tblLines = []string{
			"",
			StyleMuted.Render(WrapText(emptyMsg, max(20, width-6))),
		}
	} else {
		tblLines = strings.Split(j.table.View(), "\n")
	}
	parts = append(parts, RenderCard("", tblLines, width, tblCardH, !j.filterOpen && j.inputTarget != jobInputSearch))

	totalPages := max(1, int((j.total+int64(max(1, j.query.PageSize))-1)/int64(max(1, j.query.PageSize))))
	pagHint := fmt.Sprintf("Trang %d/%d (%d tin) · [n/p] Đổi trang · [↑/↓] Chọn · [Enter] Chi tiết · [/] Tìm · [f] Bộ lọc",
		j.query.Page, totalPages, j.total)
	if j.filterOpen {
		pagHint = fmt.Sprintf("Trang %d/%d · Đang mở bộ lọc: [←/→] Chọn · [Enter/Space] Đổi giá trị · [f] Đóng bộ lọc",
			j.query.Page, totalPages)
	}
	parts = append(parts, StyleDim.Render(TruncateANSI(pagHint, width)))

	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (j *jobsState) hasActiveFilters() bool {
	return j.query.City != "" || j.query.Role != "" || j.query.Level != "" ||
		j.query.WorkMode != "" || j.query.Source != "" || j.query.Skill != "" ||
		j.query.PostedWithin > 0 || j.query.MinSalary > 0
}

func (j *jobsState) activeFiltersSummary() string {
	var tags []string
	if j.query.City != "" {
		tags = append(tags, "City="+j.query.City)
	}
	if j.query.Role != "" {
		tags = append(tags, "Role="+j.query.Role)
	}
	if j.query.Level != "" {
		tags = append(tags, "Level="+j.query.Level)
	}
	if j.query.WorkMode != "" {
		tags = append(tags, "Mode="+j.query.WorkMode)
	}
	if j.query.Source != "" {
		tags = append(tags, "Source="+ShortSource(j.query.Source))
	}
	if j.query.Skill != "" {
		tags = append(tags, "Skill="+j.query.Skill)
	}
	if j.query.PostedWithin > 0 {
		tags = append(tags, fmt.Sprintf("%dd", j.query.PostedWithin))
	}
	if j.query.MinSalary > 0 {
		tags = append(tags, ">="+FormatVND(j.query.MinSalary))
	}
	return strings.Join(tags, " · ")
}

func (j *jobsState) renderFilterStrip(width int) string {
	vals := []string{
		orAll(j.query.City),
		orAll(j.query.Role),
		orAll(j.query.Level),
		orAll(j.query.WorkMode),
		orAll(ShortSourceOrAll(j.query.Source)),
		orAll(j.query.Skill),
		postedLabel(j.query.PostedWithin),
		minSalLabel(j.query.MinSalary),
	}

	chips := make([]string, len(jobFilterLabels))
	maxValW := 10
	if width < 95 {
		maxValW = 7
	}
	for i, lbl := range jobFilterLabels {
		txt := lbl + ":" + TruncateANSI(vals[i], maxValW)
		if i == j.filterIdx {
			chips[i] = RenderBadge(txt, ColorBg, ColorCyan)
		} else {
			chips[i] = RenderBadge(txt, ColorText, ColorSurfaceElev)
		}
	}

	var lines []string
	if width >= 120 {
		lines = append(lines, strings.Join(chips, " "))
	} else {
		lines = append(lines, strings.Join(chips[:4], " "))
		lines = append(lines, strings.Join(chips[4:], " "))
	}

	hint := StyleDim.Render("←/→ chọn bộ lọc · Enter/Space đổi giá trị · o sắp xếp · c xóa lọc · f đóng")
	if j.inputTarget == jobInputSkill || j.inputTarget == jobInputMinSalary {
		hint = j.filterInput.View() + StyleDim.Render("  (Enter áp dụng · Esc hủy)")
	}
	lines = append(lines, hint)

	return RenderCard("", lines, width, j.filterCardHeight(width), true)
}

func orAll(s string) string {
	if strings.TrimSpace(s) == "" {
		return "Tất cả"
	}
	return s
}

func ShortSourceOrAll(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return ShortSource(s)
}

func postedLabel(days int) string {
	if days <= 0 {
		return "Tất cả"
	}
	return fmt.Sprintf("%d ngày", days)
}

func minSalLabel(v int64) string {
	if v <= 0 {
		return "Tất cả"
	}
	return FormatVND(v)
}

func renderJobDetailContent(d JobDetailDTO, width int) string {
	w := max(30, width)
	var lines []string

	lines = append(lines, StyleTitle.Render(d.Title))
	lines = append(lines, StyleSubtitle.Render(d.Company))
	lines = append(lines, "")

	sal := FormatSalaryRange(d.SalaryMinVND, d.SalaryMaxVND, d.SalaryNegotiable)
	if d.SalaryCurrency != nil && *d.SalaryCurrency != "" && *d.SalaryCurrency != "VND" && d.SalaryMin != nil {
		sal += fmt.Sprintf(" (gốc %.0f–%.0f %s)", derefFloat(d.SalaryMin), derefFloat(d.SalaryMax), *d.SalaryCurrency)
	}
	loc := derefStr(d.City, "Chưa rõ")
	if d.District != nil && *d.District != "" {
		loc += ", " + *d.District
	}
	exp := "Chưa rõ"
	if d.ExpYearsMin != nil || d.ExpYearsMax != nil {
		exp = fmt.Sprintf("%d–%d năm", derefInt16(d.ExpYearsMin), derefInt16(d.ExpYearsMax))
	}

	lines = append(lines, WrapText(fmt.Sprintf("Vai trò: %-16s  Level: %-12s  Hình thức: %s",
		derefStr(d.Role, "-"), derefStr(d.Level, "-"), derefStr(d.WorkMode, "-")), w))
	lines = append(lines, WrapText(fmt.Sprintf("Mức lương: %-20s  Địa điểm: %s", sal, loc), w))
	lines = append(lines, WrapText(fmt.Sprintf("Kinh nghiệm: %-14s  Domain: %s", exp, derefStr(d.Domain, "-")), w))
	if len(d.LanguageReq) > 0 {
		lines = append(lines, WrapText("Ngôn ngữ: "+strings.Join(d.LanguageReq, ", "), w))
	}
	if len(d.Skills) > 0 {
		lines = append(lines, "")
		lines = append(lines, StyleSubtitle.Render("Kỹ năng chuẩn hóa:"))
		lines = append(lines, WrapText(strings.Join(d.Skills, " · "), w))
	}
	if d.Summary != nil && strings.TrimSpace(*d.Summary) != "" {
		lines = append(lines, "")
		lines = append(lines, StyleSubtitle.Render("Tóm tắt (AI normalized):"))
		lines = append(lines, WrapText(*d.Summary, w))
	}

	lines = append(lines, "")
	lines = append(lines, StyleDim.Render(fmt.Sprintf("Phát hiện đầu: %s · Cập nhật: %s",
		d.FirstSeenAt.Format("2006-01-02"), d.LastSeenAt.Format("2006-01-02 15:04"))))

	links := safeLinks(d.SourceLinks)
	lines = append(lines, "")
	lines = append(lines, StyleSubtitle.Render("Liên kết tin gốc:"))
	if len(links) == 0 {
		lines = append(lines, StyleMuted.Render("  (Không có liên kết hợp lệ)"))
	} else {
		for i, l := range links {
			lines = append(lines, WrapText(fmt.Sprintf("  [%d] %s: %s", i+1, ShortSource(l.Source), l.URL), w))
		}
		lines = append(lines, StyleDim.Render("  Nhấn [x] hoặc [1-9] mở trình duyệt, [y] chép/hiển thị URL"))
	}

	return strings.Join(lines, "\n")
}

func derefFloat(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefInt16(p *int16) int16 {
	if p == nil {
		return 0
	}
	return *p
}
