package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type opsLoadedMsg struct {
	pipeline PipelineStatusResponse
	sources  []SourceConfigDTO
	runs     []CrawlRunDTO
	err      error
}

type sourcePatchedMsg struct {
	updated SourceConfigDTO
	err     error
}

type crawlTriggeredMsg struct {
	resp CrawlTriggerResponse
	err  error
}

type retryDeadDoneMsg struct {
	retried int64
	err     error
}

type opsFocus int

const (
	opsFocusSources opsFocus = iota
	opsFocusTable
)

type opsState struct {
	tokenInput   textinput.Model
	editingToken bool

	focus     opsFocus
	showUsage bool
	srcCursor int

	budgetBar  progress.Model
	runsTable  table.Model
	usageTable table.Model

	pipeline PipelineStatusResponse
	sources  []SourceConfigDTO
	runs     []CrawlRunDTO

	loading bool
	loaded  bool
	lastErr string
}

func newOpsState() opsState {
	ti := textinput.New()
	ti.Placeholder = "Nhập ADMIN_TOKEN (chỉ lưu trong RAM)..."
	ti.EchoMode = textinput.EchoPassword
	ti.EchoCharacter = '•'
	ti.CharLimit = 256
	ti.Prompt = "🔑 "

	pb := progress.New(
		progress.WithSolidFill(string(ColorCyan)),
		progress.WithWidth(32),
	)

	km := table.DefaultKeyMap()
	km.PageDown = key.NewBinding(key.WithKeys("pgdown"))
	km.PageUp = key.NewBinding(key.WithKeys("pgup"))
	km.HalfPageUp = key.NewBinding(key.WithKeys("ctrl+u"))
	km.HalfPageDown = key.NewBinding(key.WithKeys("ctrl+d"))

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

	rt := table.New(table.WithColumns(buildRunsColumns(70)), table.WithFocused(true), table.WithHeight(10))
	rt.KeyMap = km
	rt.SetStyles(st)

	ut := table.New(table.WithColumns(buildUsageColumns(70)), table.WithFocused(true), table.WithHeight(10))
	ut.KeyMap = km
	ut.SetStyles(st)

	return opsState{
		tokenInput: ti,
		budgetBar:  pb,
		runsTable:  rt,
		usageTable: ut,
	}
}

func buildRunsColumns(width int) []table.Column {
	usable := max(46, width-4)
	idW := 5
	srcW := 7
	stW := 9
	startW := 11
	cntW := 16
	errW := max(8, usable-idW-srcW-stW-startW-cntW)
	return []table.Column{
		{Title: "ID", Width: idW},
		{Title: "Nguồn", Width: srcW},
		{Title: "Trạng thái", Width: stW},
		{Title: "Bắt đầu", Width: startW},
		{Title: "F/N/U/Fail", Width: cntW},
		{Title: "Lỗi", Width: errW},
	}
}

func buildUsageColumns(width int) []table.Column {
	usable := max(46, width-4)
	dayW := 10
	purpW := 10
	modW := max(14, usable-dayW-purpW-24)
	tokW := 15
	reqW := 6
	return []table.Column{
		{Title: "Ngày", Width: dayW},
		{Title: "Mục đích", Width: purpW},
		{Title: "Model", Width: modW},
		{Title: "Prompt/Comp", Width: tokW},
		{Title: "Reqs", Width: reqW},
	}
}

func (o *opsState) resize(width, height int) {
	o.tokenInput.Width = max(24, width-28)
	leftW := max(26, (width*32)/100)
	rightW := max(30, width-leftW-1)
	o.budgetBar.Width = max(16, min(42, width-46))
	o.runsTable.SetColumns(buildRunsColumns(rightW))
	o.usageTable.SetColumns(buildUsageColumns(rightW))
	tblH := max(5, height-12)
	o.runsTable.SetHeight(tblH)
	o.usageTable.SetHeight(tblH)
	o.syncTables()
}

func (o *opsState) loadAllCmd(c *Client) tea.Cmd {
	o.loading = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()

		p, err := c.PipelineStatus(ctx)
		if err != nil {
			return opsLoadedMsg{err: err}
		}
		srcs, err := c.ListSources(ctx)
		if err != nil {
			return opsLoadedMsg{err: err}
		}
		runs, err := c.CrawlRuns(ctx, 50)
		if err != nil {
			return opsLoadedMsg{err: err}
		}
		return opsLoadedMsg{
			pipeline: p,
			sources:  srcs,
			runs:     runs,
		}
	}
}

func (o *opsState) triggerCrawlCmd(c *Client, sources []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), crawlHTTPTimeout)
		defer cancel()
		resp, err := c.TriggerCrawl(ctx, sources)
		return crawlTriggeredMsg{resp: resp, err: err}
	}
}

func (o *opsState) patchSourceCmd(c *Client, source string, enabled bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()
		updated, err := c.PatchSource(ctx, source, enabled)
		return sourcePatchedMsg{updated: updated, err: err}
	}
}

func (o *opsState) retryDeadCmd(c *Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()
		n, err := c.RetryDead(ctx)
		return retryDeadDoneMsg{retried: n, err: err}
	}
}

func (o *opsState) syncTables() {
	if o.srcCursor >= len(o.sources) {
		o.srcCursor = max(0, len(o.sources)-1)
	}

	rCols := o.runsTable.Columns()
	errColW := 14
	if len(rCols) > 5 && rCols[5].Width > 0 {
		errColW = rCols[5].Width
	}
	rRows := make([]table.Row, len(o.runs))
	for i, r := range o.runs {
		errPreview := "-"
		if r.ErrorSummary != nil && strings.TrimSpace(*r.ErrorSummary) != "" {
			errPreview = Truncate(strings.ReplaceAll(*r.ErrorSummary, "\n", " "), errColW)
		}
		counts := fmt.Sprintf("%d/%d/%d/%d", r.FetchedCount, r.NewCount, r.UpdatedCount, r.FailedCount)
		rRows[i] = table.Row{
			fmt.Sprintf("%d", r.ID),
			ShortSource(r.Source),
			Truncate(r.Status, 9),
			r.StartedAt.Format("01-02 15:04"),
			counts,
			errPreview,
		}
	}
	o.runsTable.SetRows(rRows)

	uCols := o.usageTable.Columns()
	modColW := 18
	if len(uCols) > 2 && uCols[2].Width > 0 {
		modColW = uCols[2].Width
	}
	uRows := make([]table.Row, len(o.pipeline.LLMUsage))
	for i, u := range o.pipeline.LLMUsage {
		uRows[i] = table.Row{
			u.Day,
			Truncate(u.Purpose, 10),
			Truncate(u.Model, modColW),
			fmt.Sprintf("%d/%d", u.PromptTokens, u.CompletionTokens),
			fmt.Sprintf("%d", u.Requests),
		}
	}
	o.usageTable.SetRows(uRows)
}

func (o *opsState) updateInput(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	if !o.editingToken {
		if msg.Type == tea.KeyEsc {
			app.mode = ModeNormal
			app.syncKeyMapContext()
		}
		return nil
	}

	if msg.Type == tea.KeyEsc {
		o.editingToken = false
		o.tokenInput.Blur()
		o.tokenInput.SetValue("")
		app.mode = ModeNormal
		app.syncKeyMapContext()
		return nil
	}

	if msg.Type == tea.KeyEnter {
		tok := strings.TrimSpace(o.tokenInput.Value())
		app.client.SetToken(tok)
		o.tokenInput.SetValue("")
		o.tokenInput.Blur()
		o.editingToken = false
		app.mode = ModeNormal
		app.syncKeyMapContext()
		if tok == "" {
			app.adminStatus = adminUnknown
			return app.setToast(toastInfo, "Đã xóa ADMIN_TOKEN khỏi RAM")
		}
		return tea.Batch(
			app.setToast(toastInfo, "Đã cập nhật ADMIN_TOKEN trong RAM, đang tải dữ liệu..."),
			o.loadAllCmd(app.client),
		)
	}

	var cmd tea.Cmd
	o.tokenInput, cmd = o.tokenInput.Update(msg)
	return cmd
}

func (o *opsState) update(msg tea.KeyMsg, app *AppModel) tea.Cmd {
	switch {
	case key.Matches(msg, app.keys.SetToken):
		o.editingToken = true
		o.tokenInput.SetValue("")
		o.tokenInput.Focus()
		app.mode = ModeInput
		app.syncKeyMapContext()
		return textinput.Blink

	case key.Matches(msg, app.keys.ToggleUsage):
		o.showUsage = !o.showUsage
		return nil

	case key.Matches(msg, app.keys.TogglePoll):
		app.opsAutoPoll = !app.opsAutoPoll
		if app.opsAutoPoll {
			return tea.Batch(
				app.setToast(toastInfo, "Đã bật auto-poll Ops (3s)"),
				app.ensureOpsPoll(),
			)
		}
		return app.setToast(toastInfo, "Đã tắt auto-poll Ops")

	case msg.String() == "tab", key.Matches(msg, app.keys.Left), key.Matches(msg, app.keys.Right):
		if o.focus == opsFocusSources {
			o.focus = opsFocusTable
		} else {
			o.focus = opsFocusSources
		}
		return nil

	case key.Matches(msg, app.keys.ToggleSrc):
		if len(o.sources) > 0 && o.srcCursor < len(o.sources) {
			src := o.sources[o.srcCursor]
			return o.patchSourceCmd(app.client, src.Source, !src.Enabled)
		}
		return nil

	case key.Matches(msg, app.keys.CrawlOne):
		if len(o.sources) > 0 && o.srcCursor < len(o.sources) {
			src := o.sources[o.srcCursor]
			return o.triggerCrawlCmd(app.client, []string{src.Source})
		}
		return nil

	case key.Matches(msg, app.keys.CrawlAll):
		app.modal = ModalConfirmCrawlAll
		app.mode = ModeModal
		app.syncKeyMapContext()
		return nil

	case key.Matches(msg, app.keys.RetryDead):
		return o.retryDeadCmd(app.client)

	case key.Matches(msg, app.keys.Enter):
		if !o.showUsage {
			idx := o.runsTable.Cursor()
			if idx >= 0 && idx < len(o.runs) {
				app.openCrawlErrorModal(o.runs[idx])
			}
		}
		return nil
	}

	if o.focus == opsFocusSources {
		if key.Matches(msg, app.keys.Up) && o.srcCursor > 0 {
			o.srcCursor--
		} else if key.Matches(msg, app.keys.Down) && o.srcCursor < len(o.sources)-1 {
			o.srcCursor++
		}
		return nil
	}

	var cmd tea.Cmd
	if o.showUsage {
		o.usageTable, cmd = o.usageTable.Update(msg)
	} else {
		o.runsTable, cmd = o.runsTable.Update(msg)
	}
	return cmd
}

func (o *opsState) view(width, height int, adm adminState, crawlActive, autoPoll, hasToken bool) string {
	var parts []string

	// Token / Admin Status banner
	var banner string
	switch {
	case o.editingToken:
		banner = StyleCardActive.Width(width).Render(
			o.tokenInput.View() + StyleDim.Render("  (Enter lưu vào RAM · Esc hủy · không ghi đĩa)"),
		)
	case adm == adminDisabled:
		banner = StyleCard.Width(width).Render(
			StyleDanger.Render("⊘ Server đang tắt Admin API (503 Service Unavailable — chưa cấu hình ADMIN_TOKEN trên server)") +
				"\n" + StyleMuted.Render("Thiết lập ADMIN_TOKEN khi chạy `jml serve`, sau đó nhấn [t] để nhập token."),
		)
	case adm == adminUnauthorized || (!hasToken && !o.loaded):
		msg := "🔑 Cần ADMIN_TOKEN để xem và điều khiển Ops (401 Unauthorized)."
		if !hasToken {
			msg = "🔑 Chưa nhập ADMIN_TOKEN. Nhấn [t] để nhập token vào RAM hoặc truyền --token / ADMIN_TOKEN."
		}
		banner = StyleCard.Width(width).Render(StyleWarning.Render(msg))
	}
	if banner != "" {
		parts = append(parts, banner)
	}

	// Pipeline & LLM Budget card
	parts = append(parts, o.renderPipelineCard(width, crawlActive, autoPoll))

	usedH := 0
	for _, p := range parts {
		usedH += lipgloss.Height(p)
	}
	bodyH := max(7, height-usedH-1)
	leftW := max(26, (width*32)/100)
	rightW := max(30, width-leftW-1)

	left := o.renderSourcesCard(leftW, bodyH)
	right := o.renderHistoryCard(rightW, bodyH)
	parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right))

	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (o *opsState) renderPipelineCard(width int, crawlActive, autoPoll bool) string {
	pct := 0.0
	if o.pipeline.DailyTokenBudget > 0 {
		pct = float64(o.pipeline.DailyTokensUsed) / float64(o.pipeline.DailyTokenBudget)
		if pct > 1 {
			pct = 1
		}
	}
	pollTag := StyleDim.Render("Auto-poll: Tắt [a]")
	if autoPoll {
		pollTag = StyleSuccess.Render("Auto-poll 3s: Bật [a]")
	}
	crawlTag := ""
	if crawlActive {
		crawlTag = "  " + RenderBadge("CRAWL/PIPELINE ACTIVE", ColorBg, ColorPrimary)
	}

	line1 := fmt.Sprintf("Pipeline: Pending %s · Processing %s · Done %s · Failed %s · Dead %s   %s%s",
		StyleWarning.Render(fmt.Sprintf("%d", o.pipeline.Pending)),
		StyleSubtitle.Render(fmt.Sprintf("%d", o.pipeline.Processing)),
		StyleSuccess.Render(fmt.Sprintf("%d", o.pipeline.Done)),
		StyleDanger.Render(fmt.Sprintf("%d", o.pipeline.Failed)),
		StyleDanger.Render(fmt.Sprintf("%d", o.pipeline.Dead)),
		pollTag,
		crawlTag,
	)
	line2 := fmt.Sprintf("LLM Budget hôm nay: %s  %d / %d tokens  |  [t] Token  [R] Retry Dead  [C] Crawl tất cả",
		o.budgetBar.ViewAs(pct),
		o.pipeline.DailyTokensUsed,
		o.pipeline.DailyTokenBudget,
	)
	return StyleCard.Width(width).Render(Truncate(line1, width-4) + "\n" + Truncate(line2, width-4))
}

func (o *opsState) renderSourcesCard(width, height int) string {
	style := StyleCard
	title := StyleSubtitle.Render("Nguồn Crawl")
	if o.focus == opsFocusSources {
		style = StyleCardActive
		title = StyleSubtitle.Render("▸ Nguồn Crawl")
	}

	lines := []string{
		title + StyleDim.Render(" (Tab đổi vùng)"),
	}
	if len(o.sources) == 0 {
		lines = append(lines, StyleMuted.Render("Chưa có dữ liệu nguồn."))
	} else {
		for i, s := range o.sources {
			prefix := "  "
			if i == o.srcCursor {
				prefix = "▸ "
			}
			badge := RenderBadge("OFF", ColorTextMuted, ColorSurfaceElev)
			if s.Enabled {
				badge = RenderBadge("ON ", ColorBg, ColorSuccess)
			}
			lines = append(lines, fmt.Sprintf("%s%-13s %s", prefix, Truncate(s.Source, 13), badge))
		}
	}
	lines = append(lines, "")
	lines = append(lines, StyleDim.Render("[Space] Bật/Tắt"))
	lines = append(lines, StyleDim.Render("[c] Crawl nguồn chọn"))
	lines = append(lines, StyleDim.Render("[C] Crawl tất cả"))
	return style.Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

func (o *opsState) renderHistoryCard(width, height int) string {
	style := StyleCard
	if o.focus == opsFocusTable {
		style = StyleCardActive
	}
	header := StyleSubtitle.Render("Lịch sử Crawl Runs") + StyleMuted.Render("  [u] Xem LLM Usage · [Enter] Xem Error Summary")
	tblView := o.runsTable.View()
	if o.showUsage {
		header = StyleSubtitle.Render("Chi tiết LLM Usage hôm nay") + StyleMuted.Render("  [u] Xem Crawl Runs")
		tblView = o.usageTable.View()
	}
	return style.Width(width).Height(height).Render(header + "\n" + tblView)
}
