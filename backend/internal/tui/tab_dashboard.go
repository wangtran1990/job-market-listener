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

	toolbar := StyleSubtitle.Render("Kỳ phân tích: "+periodLabel) +
		StyleMuted.Render("  [w] Tuần  [m] Tháng  [y] Năm  [v] Job/Lương  [s] Xếp hạng Skill  [Enter] Xem Job theo Skill")
	if d.loading {
		toolbar += "  " + RenderBadge("Đang tải...", ColorBg, ColorCyan)
	}
	if d.lastErr != "" {
		return lipgloss.JoinVertical(lipgloss.Left,
			toolbar,
			"",
			StyleDanger.Render("Lỗi tải Tổng quan: "+d.lastErr),
			StyleMuted.Render("Nhấn [r] để thử lại sau khi khởi động `jml serve`."),
		)
	}

	kpis := d.renderKPIs(width)

	bodyH := max(8, height-lipgloss.Height(toolbar)-lipgloss.Height(kpis)-2)
	leftW := max(28, (width*48)/100)
	rightW := max(28, width-leftW-1)

	leftCol := lipgloss.JoinVertical(lipgloss.Left,
		d.renderSeriesCard(leftW, max(6, (bodyH*55)/100)),
		d.renderDistCard(leftW, max(5, bodyH-max(6, (bodyH*55)/100))),
	)
	rightCol := d.renderSkillsCard(rightW, bodyH)

	row := lipgloss.JoinHorizontal(lipgloss.Top, leftCol, " ", rightCol)
	return lipgloss.JoinVertical(lipgloss.Left, toolbar, kpis, row)
}

func (d *dashboardState) renderKPIs(width int) string {
	cardW := max(15, (width-3)/4)
	innerW := max(10, cardW-4)

	// Card 1: Total jobs + delta
	c1 := lipgloss.JoinVertical(lipgloss.Left,
		StyleMuted.Render(Truncate("Tổng tin tuyển dụng", innerW)),
		StyleTitle.Render(fmt.Sprintf("%d", d.summary.CurrentJobs)),
		formatDeltaPct(d.summary.PctChange)+StyleDim.Render(fmt.Sprintf(" (kỳ trước: %d)", d.summary.PrevJobs)),
	)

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
	c2 := lipgloss.JoinVertical(lipgloss.Left,
		StyleMuted.Render(Truncate("Lương TB chuẩn hóa", innerW)),
		lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true).Render(Truncate(avgSal, innerW)),
		salDelta,
	)

	// Card 3: Remote / Hybrid / Onsite
	modeLine := fmt.Sprintf("R %.0f%% · H %.0f%% · O %.0f%%", d.summary.RemoteRatio, d.summary.HybridRatio, d.summary.OnsiteRatio)
	c3 := lipgloss.JoinVertical(lipgloss.Left,
		StyleMuted.Render(Truncate("Cơ cấu hình thức", innerW)),
		lipgloss.NewStyle().Foreground(ColorCyan).Bold(true).Render(Truncate(modeLine, innerW)),
		StyleDim.Render("Remote / Hybrid / Onsite"),
	)

	// Card 4: Active sources
	srcCount := len(d.facets.Sources)
	srcText := "4 sàn mặc định"
	if srcCount > 0 {
		srcText = fmt.Sprintf("%d nguồn (%s)", srcCount, ShortSources(d.facets.Sources))
	}
	c4 := lipgloss.JoinVertical(lipgloss.Left,
		StyleMuted.Render(Truncate("Nguồn dữ liệu", innerW)),
		lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true).Render(fmt.Sprintf("%d nguồn", max(srcCount, 4))),
		StyleDim.Render(Truncate(srcText, innerW)),
	)

	return lipgloss.JoinHorizontal(lipgloss.Top,
		StyleCard.Width(cardW).Render(c1),
		" ",
		StyleCard.Width(cardW).Render(c2),
		" ",
		StyleCard.Width(cardW).Render(c3),
		" ",
		StyleCard.Width(max(15, width-3*(cardW+1))).Render(c4),
	)
}

func (d *dashboardState) renderSeriesCard(width, height int) string {
	innerW := max(16, width-4)
	title := "Chuỗi thời gian: Số tin tuyển dụng"
	if d.metric == metricAvgSalary {
		title = "Chuỗi thời gian: Lương trung bình (VND)"
	}

	var lines []string
	lines = append(lines, StyleSubtitle.Render(Truncate(title, innerW)))

	if len(d.series) == 0 {
		lines = append(lines, StyleMuted.Render("Chưa có dữ liệu chuỗi thời gian."))
		return StyleCard.Width(width).Height(height).Render(strings.Join(lines, "\n"))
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

	lines = append(lines, "Trend: "+RenderSparkline(vals, max(8, innerW-8)))

	maxBars := max(2, height-4)
	start := max(0, len(d.series)-maxBars)
	barW := max(6, innerW-22)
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
		lines = append(lines, fmt.Sprintf("%s %s %s", StyleDim.Render(Truncate(pt.Period, 10)), bar, valStr))
	}

	return StyleCard.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

func (d *dashboardState) renderDistCard(width, height int) string {
	innerW := max(16, width-4)
	barW := max(6, innerW-20)
	lines := []string{
		StyleSubtitle.Render("Phân bố hình thức & Facets"),
		fmt.Sprintf("Remote  %s %5.1f%%", RenderHBar(d.summary.RemoteRatio, 100, barW, ColorSuccess), d.summary.RemoteRatio),
		fmt.Sprintf("Hybrid  %s %5.1f%%", RenderHBar(d.summary.HybridRatio, 100, barW, ColorCyan), d.summary.HybridRatio),
		fmt.Sprintf("Onsite  %s %5.1f%%", RenderHBar(d.summary.OnsiteRatio, 100, barW, ColorPrimary), d.summary.OnsiteRatio),
	}
	if len(d.facets.Cities) > 0 {
		lines = append(lines, StyleDim.Render("Cities: "+Truncate(strings.Join(d.facets.Cities, ", "), innerW-8)))
	}
	if len(d.facets.Levels) > 0 {
		lines = append(lines, StyleDim.Render("Levels: "+Truncate(strings.Join(d.facets.Levels, ", "), innerW-8)))
	}
	return StyleCard.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

func (d *dashboardState) renderSkillsCard(width, height int) string {
	innerW := max(18, width-4)
	sortTitle := "Phổ biến nhất"
	switch d.skillSort {
	case skillSortHottest:
		sortTitle = "Tăng nóng nhất"
	case skillSortCooling:
		sortTitle = "Giảm mạnh nhất"
	}

	lines := []string{
		StyleSubtitle.Render("Top Skills") + StyleMuted.Render(" · "+sortTitle),
		StyleDim.Render(fmt.Sprintf("%-16s %6s %6s %9s", "Skill", "Hiện", "Trước", "Biến động")),
	}
	if len(d.sortedSkills) == 0 {
		lines = append(lines, StyleMuted.Render("Chưa có dữ liệu kỹ năng."))
		return StyleCard.Width(width).Height(height).Render(strings.Join(lines, "\n"))
	}

	maxRows := max(3, height-4)
	start := 0
	if d.skillCursor >= maxRows {
		start = d.skillCursor - maxRows + 1
	}
	end := min(len(d.sortedSkills), start+maxRows)

	skillColW := max(10, innerW-25)
	for i := start; i < end; i++ {
		sk := d.sortedSkills[i]
		prefix := "  "
		nameStyle := lipgloss.NewStyle().Foreground(ColorText)
		if i == d.skillCursor {
			prefix = "▸ "
			nameStyle = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
		}
		name := nameStyle.Render(fmt.Sprintf("%-*s", skillColW, Truncate(sk.Skill, skillColW)))
		delta := formatDeltaPct(sk.PctChange)
		row := fmt.Sprintf("%s%s %5d %5d  %s", prefix, name, sk.CurrentCount, sk.PrevCount, delta)
		lines = append(lines, row)
	}
	return StyleCard.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}
