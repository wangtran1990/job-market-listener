package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type skillSortMode int

const (
	skillSortPopular skillSortMode = iota
	skillSortHottest
	skillSortCooling
)

type seriesMetric int

const (
	metricJobCount seriesMetric = iota
	metricAvgSalary
)

type dashboardLoadedMsg struct {
	period  string
	summary TrendsSummaryResponse
	skills  TrendsSkillsResponse
	series  TrendsSeriesResponse
	err     error
}

type dashboardState struct {
	period       string
	metric       seriesMetric
	skillSort    skillSortMode
	skillCursor  int
	loading      bool
	loaded       bool
	lastErr      string
	summary      TrendsSummaryResponse
	skills       []SkillTrendItem
	sortedSkills []SkillTrendItem
	series       []TrendSeriesPoint
	facets       FacetsResponse
}

func newDashboardState() dashboardState {
	return dashboardState{
		period: "week",
	}
}

func (d *dashboardState) loadAllCmd(c *Client) tea.Cmd {
	d.loading = true
	period := d.period
	from := seriesFromDate(period)

	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()

		summary, err := c.TrendsSummary(ctx, period)
		if err != nil {
			return dashboardLoadedMsg{period: period, err: err}
		}
		skills, err := c.TrendsSkills(ctx, period, 20, "", "")
		if err != nil {
			return dashboardLoadedMsg{period: period, err: err}
		}
		series, err := c.TrendsSeries(ctx, period, from)
		if err != nil {
			return dashboardLoadedMsg{period: period, err: err}
		}
		return dashboardLoadedMsg{
			period:  period,
			summary: summary,
			skills:  skills,
			series:  series,
		}
	}
}

func seriesFromDate(period string) string {
	now := time.Now()
	switch period {
	case "year":
		return now.AddDate(-3, 0, 0).Format("2006-01-02")
	case "month":
		return now.AddDate(0, -6, 0).Format("2006-01-02")
	default:
		return now.AddDate(0, 0, -84).Format("2006-01-02")
	}
}

func (d *dashboardState) handleLoaded(msg dashboardLoadedMsg) tea.Cmd {
	d.loading = false
	if msg.period != d.period {
		return nil
	}
	if msg.err != nil {
		d.lastErr = msg.err.Error()
		return nil
	}
	d.lastErr = ""
	d.loaded = true
	d.summary = msg.summary
	d.skills = msg.skills.Items
	d.series = msg.series.Points
	d.applySkillSort()
	return nil
}

func (d *dashboardState) applySkillSort() {
	out := make([]SkillTrendItem, len(d.skills))
	copy(out, d.skills)

	switch d.skillSort {
	case skillSortPopular:
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].CurrentCount != out[j].CurrentCount {
				return out[i].CurrentCount > out[j].CurrentCount
			}
			return out[i].Skill < out[j].Skill
		})
	case skillSortHottest:
		sort.SliceStable(out, func(i, j int) bool {
			pi := pctOrInf(out[i].PctChange, -1e9)
			pj := pctOrInf(out[j].PctChange, -1e9)
			if pi != pj {
				return pi > pj
			}
			return out[i].CurrentCount > out[j].CurrentCount
		})
	case skillSortCooling:
		sort.SliceStable(out, func(i, j int) bool {
			pi := pctOrInf(out[i].PctChange, 1e9)
			pj := pctOrInf(out[j].PctChange, 1e9)
			if pi != pj {
				return pi < pj
			}
			return out[i].CurrentCount > out[j].CurrentCount
		})
	}
	d.sortedSkills = out
	if d.skillCursor >= len(d.sortedSkills) {
		d.skillCursor = max(0, len(d.sortedSkills)-1)
	}
}

func pctOrInf(p *float64, fallback float64) float64 {
	if p == nil {
		return fallback
	}
	return *p
}

func (d *dashboardState) update(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	switch {
	case key.Matches(msg, app.keys.PeriodW):
		if d.period != "week" {
			d.period = "week"
			return d.loadAllCmd(app.client)
		}
	case key.Matches(msg, app.keys.PeriodM):
		if d.period != "month" {
			d.period = "month"
			return d.loadAllCmd(app.client)
		}
	case key.Matches(msg, app.keys.PeriodY):
		if d.period != "year" {
			d.period = "year"
			return d.loadAllCmd(app.client)
		}
	case key.Matches(msg, app.keys.ToggleV):
		if d.metric == metricJobCount {
			d.metric = metricAvgSalary
		} else {
			d.metric = metricJobCount
		}
		return nil
	case key.Matches(msg, app.keys.SortS):
		d.skillSort = (d.skillSort + 1) % 3
		d.applySkillSort()
		return nil
	case key.Matches(msg, app.keys.Up):
		if d.skillCursor > 0 {
			d.skillCursor--
		}
		return nil
	case key.Matches(msg, app.keys.Down):
		if d.skillCursor < len(d.sortedSkills)-1 {
			d.skillCursor++
		}
		return nil
	case key.Matches(msg, app.keys.Enter):
		if len(d.sortedSkills) > 0 && d.skillCursor < len(d.sortedSkills) {
			chosen := d.sortedSkills[d.skillCursor].Skill
			app.jobs.resetFilters()
			app.jobs.query.Skill = chosen
			app.jobs.query.Page = 1
			app.activeTab = TabJobs
			app.mode = ModeNormal
			app.syncKeyMapContext()
			app.jobs.resize(app.contentWidth(), app.contentHeight())
			return tea.Batch(
				app.jobs.fetchCmd(app.client),
				app.setToast(toastInfo, fmt.Sprintf("Đã lọc Khám phá Job theo skill: %s", chosen)),
			)
		}
	}
	return nil
}

func (d *dashboardState) view(width, height int) string {
	periodLabel := "Tuần (WoW)"
	switch d.period {
	case "month":
		periodLabel = "Tháng (MoM)"
	case "year":
		periodLabel = "Năm (YoY)"
	}

	hints := "  [w] Tuần  [m] Tháng  [y] Năm  [v] Job/Lương  [s] Xếp hạng Skill  [Enter] Xem Job"
	if width < 96 {
		hints = "  [w/m/y] Kỳ  [v] Job/Lương  [s] Skill  [Enter] Lọc"
	}
	toolbar := StyleSubtitle.Render("Kỳ: "+periodLabel) + StyleMuted.Render(hints)
	if d.loading {
		toolbar += "  " + RenderBadge("Đang tải...", ColorBg, ColorCyan)
	}
	toolbar = TruncateANSI(strings.ReplaceAll(toolbar, "\n", " "), width)

	if d.lastErr != "" {
		errBox := RenderCard(
			StyleDanger.Render("Lỗi tải Tổng quan"),
			[]string{
				d.lastErr,
				"",
				StyleMuted.Render("Nhấn [r] để thử lại sau khi khởi động `jml serve`."),
			},
			width,
			max(5, height-1),
			false,
		)
		return lipgloss.JoinVertical(lipgloss.Left, toolbar, errBox)
	}

	kpis, totalKPIH := d.renderKPIs(width, height)

	remH := max(6, height-1-totalKPIH)
	leftW := min(width-22, max(24, (width*52)/100))
	if leftW < 20 {
		leftW = width / 2
	}
	rightW := max(18, width-leftW-1)

	seriesH := max(3, (remH*56)/100)
	distH := max(3, remH-seriesH)
	if seriesH+distH > remH {
		seriesH = max(3, remH-3)
		distH = max(3, remH-seriesH)
	}

	leftCol := lipgloss.JoinVertical(lipgloss.Left,
		d.renderSeriesCard(leftW, seriesH),
		d.renderDistCard(leftW, distH),
	)
	rightCol := d.renderSkillsCard(rightW, remH)

	row := lipgloss.JoinHorizontal(lipgloss.Top, leftCol, " ", rightCol)
	return lipgloss.JoinVertical(lipgloss.Left, toolbar, kpis, row)
}

func (d *dashboardState) renderKPIs(width, totalHeight int) (string, int) {
	// Card 1: Total jobs + delta
	t1 := StyleMuted.Render("Tổng tin tuyển dụng")
	v1 := StyleTitle.Render(fmt.Sprintf("%d", d.summary.CurrentJobs))
	d1 := formatDeltaPct(d.summary.PctChange) + StyleDim.Render(fmt.Sprintf(" (trước: %d)", d.summary.PrevJobs))

	// Card 2: Avg Salary VND
	avgSal := "–"
	if d.summary.AvgSalaryVND != nil && *d.summary.AvgSalaryVND > 0 {
		avgSal = FormatVND(*d.summary.AvgSalaryVND) + " VND"
	}
	salDelta := StyleDim.Render("kỳ trước: –")
	if d.summary.AvgSalaryVND != nil && d.summary.PrevAvgSalaryVND != nil && *d.summary.PrevAvgSalaryVND > 0 {
		pct := float64(*d.summary.AvgSalaryVND-*d.summary.PrevAvgSalaryVND) / float64(*d.summary.PrevAvgSalaryVND) * 100
		salDelta = formatDeltaPct(&pct)
	}
	t2 := StyleMuted.Render("Lương TB chuẩn hóa")
	v2 := lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true).Render(avgSal)
	d2 := salDelta

	// Card 3: Remote / Hybrid / Onsite
	modeLine := fmt.Sprintf("R %.0f%% · H %.0f%% · O %.0f%%", d.summary.RemoteRatio, d.summary.HybridRatio, d.summary.OnsiteRatio)
	t3 := StyleMuted.Render("Cơ cấu hình thức")
	v3 := lipgloss.NewStyle().Foreground(ColorCyan).Bold(true).Render(modeLine)
	d3 := StyleDim.Render("Remote / Hybrid / Onsite")

	// Card 4: Active sources
	srcCount := len(d.facets.Sources)
	srcText := "3 sàn mặc định"
	if srcCount > 0 {
		srcText = fmt.Sprintf("%d nguồn (%s)", srcCount, ShortSources(d.facets.Sources))
	}
	t4 := StyleMuted.Render("Nguồn dữ liệu")
	v4 := lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true).Render(fmt.Sprintf("%d nguồn", max(srcCount, 3)))
	d4 := StyleDim.Render(srcText)

	if width >= 90 {
		kpiH := 5
		if totalHeight < 16 {
			kpiH = 4
		}
		cardW := max(15, (width-3)/4)
		lastW := max(15, width-3*(cardW+1))
		makeBody := func(v, dl string) []string {
			if kpiH == 4 {
				return []string{v + " " + dl}
			}
			return []string{v, dl}
		}
		row := lipgloss.JoinHorizontal(lipgloss.Top,
			RenderCard(t1, makeBody(v1, d1), cardW, kpiH, false),
			" ",
			RenderCard(t2, makeBody(v2, d2), cardW, kpiH, false),
			" ",
			RenderCard(t3, makeBody(v3, d3), cardW, kpiH, false),
			" ",
			RenderCard(t4, makeBody(v4, d4), lastW, kpiH, false),
		)
		return row, kpiH
	}

	// Narrow terminal (< 90 cols): 2x2 grid
	kpiH := 5
	if totalHeight < 22 {
		kpiH = 4
	}
	leftW := max(16, (width-1)/2)
	rightW := max(16, width-1-leftW)
	makeBody := func(v, dl string) []string {
		if kpiH == 4 {
			return []string{v + " " + dl}
		}
		return []string{v, dl}
	}
	row1 := lipgloss.JoinHorizontal(lipgloss.Top,
		RenderCard(t1, makeBody(v1, d1), leftW, kpiH, false),
		" ",
		RenderCard(t2, makeBody(v2, d2), rightW, kpiH, false),
	)
	row2 := lipgloss.JoinHorizontal(lipgloss.Top,
		RenderCard(t3, makeBody(v3, d3), leftW, kpiH, false),
		" ",
		RenderCard(t4, makeBody(v4, d4), rightW, kpiH, false),
	)
	return lipgloss.JoinVertical(lipgloss.Left, row1, row2), kpiH * 2
}

func (d *dashboardState) renderSeriesCard(width, height int) string {
	innerW := max(12, width-4)
	titleText := "Chuỗi thời gian: Số tin tuyển dụng"
	if d.metric == metricAvgSalary {
		titleText = "Chuỗi thời gian: Lương TB (VND)"
	}
	title := StyleSubtitle.Render(titleText)

	if len(d.series) == 0 {
		return RenderCard(title, []string{StyleMuted.Render("Chưa có dữ liệu chuỗi thời gian.")}, width, height, false)
	}

	vals := make([]float64, len(d.series))
	maxVal := 0.0
	for i, pt := range d.series {
		var v float64
		if d.metric == metricJobCount {
			v = float64(pt.JobCount)
		} else if pt.AvgSalaryVND != nil {
			v = float64(*pt.AvgSalaryVND)
		}
		vals[i] = v
		if v > maxVal {
			maxVal = v
		}
	}

	var body []string
	body = append(body, "Trend: "+RenderSparkline(vals, max(6, innerW-8)))

	innerH := max(1, height-2)
	// 1 line for card title + 1 line for Trend sparkline = 2 lines used
	maxBars := max(0, innerH-2)
	if maxBars > 0 {
		start := max(0, len(d.series)-maxBars)
		barW := max(4, innerW-18)
		for i := start; i < len(d.series); i++ {
			pt := d.series[i]
			valStr := fmt.Sprintf("%4d", pt.JobCount)
			col := ColorPrimary
			if d.metric == metricAvgSalary {
				col = ColorSuccess
				if pt.AvgSalaryVND != nil {
					valStr = fmt.Sprintf("%5s", FormatVND(*pt.AvgSalaryVND))
				} else {
					valStr = "    –"
				}
			}
			bar := RenderHBar(vals[i], maxVal, barW, col)
			body = append(body, fmt.Sprintf("%s %s %s", StyleDim.Render(PadRightANSI(pt.Period, 10)), bar, valStr))
		}
	}

	return RenderCard(title, body, width, height, false)
}

func (d *dashboardState) renderDistCard(width, height int) string {
	innerW := max(12, width-4)
	barW := max(4, innerW-16)
	title := StyleSubtitle.Render("Phân bố hình thức & Facets")
	body := []string{
		fmt.Sprintf("Remote  %s %5.1f%%", RenderHBar(d.summary.RemoteRatio, 100, barW, ColorSuccess), d.summary.RemoteRatio),
		fmt.Sprintf("Hybrid  %s %5.1f%%", RenderHBar(d.summary.HybridRatio, 100, barW, ColorCyan), d.summary.HybridRatio),
		fmt.Sprintf("Onsite  %s %5.1f%%", RenderHBar(d.summary.OnsiteRatio, 100, barW, ColorPrimary), d.summary.OnsiteRatio),
	}
	if len(d.facets.Cities) > 0 {
		body = append(body, StyleDim.Render("Cities: "+strings.Join(d.facets.Cities, ", ")))
	}
	if len(d.facets.Levels) > 0 {
		body = append(body, StyleDim.Render("Levels: "+strings.Join(d.facets.Levels, ", ")))
	}
	return RenderCard(title, body, width, height, false)
}

func (d *dashboardState) renderSkillsCard(width, height int) string {
	innerW := max(16, width-4)
	sortTitle := "Phổ biến nhất"
	switch d.skillSort {
	case skillSortHottest:
		sortTitle = "Tăng nóng nhất"
	case skillSortCooling:
		sortTitle = "Giảm mạnh nhất"
	}
	title := StyleSubtitle.Render("Top Skills") + StyleMuted.Render(" · "+sortTitle)

	if len(d.sortedSkills) == 0 {
		return RenderCard(title, []string{StyleMuted.Render("Chưa có dữ liệu kỹ năng.")}, width, height, false)
	}

	const (
		prefixW = 2
		curW    = 5
		prevW   = 5
	)
	deltaW := 9
	if innerW < 34 {
		deltaW = 8
	}
	rightFixedW := 1 + curW + 1 + prevW + 1 + deltaW
	skillColW := max(6, innerW-prefixW-rightFixedW)

	header := StyleDim.Render(
		"  " + PadRightANSI("Skill", skillColW) + " " +
			fmt.Sprintf("%*s %*s %-*s", curW, "Hiện", prevW, "Trước", deltaW, "Biến động"),
	)
	body := []string{header}

	innerH := max(1, height-2)
	// 1 line card title + 1 line column header = 2 lines overhead
	maxRows := max(1, innerH-2)
	start := 0
	if d.skillCursor >= maxRows {
		start = d.skillCursor - maxRows + 1
	}
	end := min(len(d.sortedSkills), start+maxRows)

	for i := start; i < end; i++ {
		sk := d.sortedSkills[i]
		prefix := "  "
		nameStyle := lipgloss.NewStyle().Foreground(ColorText)
		if i == d.skillCursor {
			prefix = "▸ "
			nameStyle = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
		}
		name := nameStyle.Render(PadRightANSI(sk.Skill, skillColW))
		delta := PadRightANSI(formatDeltaPct(sk.PctChange), deltaW)
		row := fmt.Sprintf("%s%s %*d %*d %s", prefix, name, curW, sk.CurrentCount, prevW, sk.PrevCount, delta)
		body = append(body, row)
	}
	return RenderCard(title, body, width, height, false)
}
