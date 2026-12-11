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

	loading      bool
	loaded       bool
	lastErr      string
	lastWidth    int
	lastHeight   int
	lastAdm      adminState
	lastHasToken bool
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
		progress.WithWidth(28),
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

	rt := table.New(table.WithColumns(buildRunsColumns(70)), table.WithFocused(false), table.WithHeight(10))
	rt.KeyMap = km
	rt.SetStyles(st)

	ut := table.New(table.WithColumns(buildUsageColumns(70)), table.WithFocused(false), table.WithHeight(10))
	ut.KeyMap = km
	ut.SetStyles(st)

	o := opsState{
		tokenInput: ti,
		focus:      opsFocusSources,
		budgetBar:  pb,
		runsTable:  rt,
		usageTable: ut,
	}
	o.syncFocus()
	return o
}

// buildRunsColumns computes 6 columns for a card of outer width `cardWidth`,
// subtracting len(cols)*2 for bubbles/table's default Padding(0, 1).
func buildRunsColumns(cardWidth int) []table.Column {
	const numCols = 6
	innerW := max(20, cardWidth-4)
	usable := max(numCols*2, innerW-numCols*2)

	var idW, srcW, stW, startW, cntW int
	switch {
	case usable >= 48:
		idW, srcW, stW, startW, cntW = 4, 6, 8, 11, 13
	case usable >= 38:
		idW, srcW, stW, startW, cntW = 3, 5, 7, 6, 11
	default:
		idW, srcW, stW, startW, cntW = 3, 4, 6, 5, 8
	}
	errW := max(2, usable-idW-srcW-stW-startW-cntW)

	return []table.Column{
		{Title: "ID", Width: idW},
		{Title: "Nguồn", Width: srcW},
		{Title: "Trạng thái", Width: stW},
		{Title: "Bắt đầu", Width: startW},
		{Title: "F/N/U/Fail", Width: cntW},
		{Title: "Lỗi", Width: errW},
	}
}

// buildUsageColumns computes 5 columns for a card of outer width `cardWidth`,
// subtracting len(cols)*2 for bubbles/table's default Padding(0, 1).
func buildUsageColumns(cardWidth int) []table.Column {
	const numCols = 5
	innerW := max(20, cardWidth-4)
	usable := max(numCols*2, innerW-numCols*2)

	var dayW, purpW, tokW, reqW int
	if usable >= 45 {
		dayW, purpW, tokW, reqW = 10, 8, 13, 5
	} else {
		dayW, purpW, tokW, reqW = 5, 7, 11, 4
	}
	modW := max(4, usable-dayW-purpW-tokW-reqW)

	return []table.Column{
		{Title: "Ngày", Width: dayW},
		{Title: "Mục đích", Width: purpW},
		{Title: "Model", Width: modW},
		{Title: "Prompt/Comp", Width: tokW},
		{Title: "Reqs", Width: reqW},
	}
}

func (o *opsState) syncFocus() {
	if o.focus == opsFocusTable {
		o.runsTable.Focus()
		o.usageTable.Focus()
	} else {
		o.runsTable.Blur()
		o.usageTable.Blur()
	}
}

func (o *opsState) bannerHeight(adm adminState, hasToken bool) int {
	switch {
	case o.editingToken:
		return 3
	case adm == adminDisabled:
		return 4
	case adm == adminUnauthorized || (!hasToken && !o.loaded):
		return 3
	default:
		return 0
	}
}

func (o *opsState) layoutMetrics(width, height int, adm adminState, hasToken bool) (bannerH, pipelineH, bodyH, leftW, rightW int) {
	bannerH = o.bannerHeight(adm, hasToken)
	pipelineH = 4
	bodyH = max(5, height-bannerH-pipelineH)
	leftW = min(max(24, width-28), max(24, (width*32)/100))
	if leftW < 20 {
		leftW = width / 3
	}
	rightW = max(20, width-leftW-1)
	return bannerH, pipelineH, bodyH, leftW, rightW
}

func (o *opsState) syncLayout(adm adminState, hasToken bool) {
	o.lastAdm = adm
	o.lastHasToken = hasToken
	if o.lastWidth > 0 && o.lastHeight > 0 {
		o.resize(o.lastWidth, o.lastHeight)
	}
}

func (o *opsState) resize(width, height int) {
	o.lastWidth = width
	o.lastHeight = height
	o.tokenInput.Width = max(18, width-48)
	_, _, bodyH, _, rightW := o.layoutMetrics(width, height, o.lastAdm, o.lastHasToken)
	o.budgetBar.Width = max(12, min(36, width-58))
	o.runsTable.SetColumns(buildRunsColumns(rightW))
	o.usageTable.SetColumns(buildUsageColumns(rightW))
	tblH := max(3, bodyH-3) // 2 card border lines + 1 header line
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
	rColW := func(idx, def int) int {
		if idx < len(rCols) && rCols[idx].Width > 0 {
			return rCols[idx].Width
		}
		return def
	}
	errColW := rColW(5, 10)
	startW := rColW(3, 11)
	rRows := make([]table.Row, len(o.runs))
	for i, r := range o.runs {
		errPreview := "-"
		if r.ErrorSummary != nil && strings.TrimSpace(*r.ErrorSummary) != "" {
			cleanErr := strings.ReplaceAll(strings.ReplaceAll(*r.ErrorSummary, "\r", ""), "\n", " ")
			errPreview = TruncateANSI(cleanErr, errColW)
		}
		startedStr := r.StartedAt.Format("15:04")
		if startW >= 11 {
			startedStr = r.StartedAt.Format("01-02 15:04")
		}
		counts := fmt.Sprintf("%d/%d/%d/%d", r.FetchedCount, r.NewCount, r.UpdatedCount, r.FailedCount)
		rRows[i] = table.Row{
			TruncateANSI(fmt.Sprintf("%d", r.ID), rColW(0, 4)),
			TruncateANSI(ShortSource(r.Source), rColW(1, 5)),
			TruncateANSI(r.Status, rColW(2, 7)),
			TruncateANSI(startedStr, startW),
			TruncateANSI(counts, rColW(4, 11)),
			errPreview,
		}
	}
	o.runsTable.SetRows(rRows)
	if len(rRows) > 0 {
		if o.runsTable.Cursor() < 0 {
			o.runsTable.SetCursor(0)
		} else if o.runsTable.Cursor() >= len(rRows) {
			o.runsTable.SetCursor(len(rRows) - 1)
		}
	}

	uCols := o.usageTable.Columns()
	uColW := func(idx, def int) int {
		if idx < len(uCols) && uCols[idx].Width > 0 {
			return uCols[idx].Width
		}
		return def
	}
	dayColW := uColW(0, 10)
	uRows := make([]table.Row, len(o.pipeline.LLMUsage))
	for i, u := range o.pipeline.LLMUsage {
		dayVal := u.Day
		if dayColW < 10 && len(dayVal) >= 10 {
			dayVal = dayVal[5:10] // MM-DD
		}
		uRows[i] = table.Row{
			TruncateANSI(dayVal, dayColW),
			TruncateANSI(u.Purpose, uColW(1, 8)),
			TruncateANSI(u.Model, uColW(2, 12)),
			TruncateANSI(fmt.Sprintf("%d/%d", u.PromptTokens, u.CompletionTokens), uColW(3, 11)),
			TruncateANSI(fmt.Sprintf("%d", u.Requests), uColW(4, 4)),
		}
	}
	o.usageTable.SetRows(uRows)
	if len(uRows) > 0 {
		if o.usageTable.Cursor() < 0 {
			o.usageTable.SetCursor(0)
		} else if o.usageTable.Cursor() >= len(uRows) {
			o.usageTable.SetCursor(len(uRows) - 1)
		}
	}
}

func (o *opsState) updateNonKey(msg tea.Msg) tea.Cmd {
	if !o.editingToken {
		return nil
	}
	var cmd tea.Cmd
	o.tokenInput, cmd = o.tokenInput.Update(msg)
	return cmd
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
		o.syncLayout(app.adminStatus, app.client.HasToken())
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
			o.syncLayout(app.adminStatus, app.client.HasToken())
			return app.setToast(toastInfo, "Đã xóa ADMIN_TOKEN khỏi RAM")
		}
		o.syncLayout(app.adminStatus, app.client.HasToken())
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
		o.syncLayout(app.adminStatus, app.client.HasToken())
		return textinput.Blink

	case key.Matches(msg, app.keys.ToggleUsage):
		o.showUsage = !o.showUsage
		return nil

	case key.Matches(msg, app.keys.TogglePoll):
		app.opsAutoPoll = !app.opsAutoPoll
		app.opsAutoPollAuto = false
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
		o.syncFocus()
		return nil

	case key.Matches(msg, app.keys.ToggleSrc):
		if o.focus != opsFocusSources {
			return nil
		}
		if len(o.sources) > 0 && o.srcCursor < len(o.sources) {
			src := o.sources[o.srcCursor]
			return o.patchSourceCmd(app.client, src.Source, !src.Enabled)
		}
		return nil

	case key.Matches(msg, app.keys.CrawlOne):
		if o.focus != opsFocusSources {
			return nil
		}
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
		if o.focus == opsFocusTable && !o.showUsage {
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
	bannerH, pipelineH, bodyH, leftW, rightW := o.layoutMetrics(width, height, adm, hasToken)
	var parts []string

	switch {
	case o.editingToken:
		line := o.tokenInput.View() + StyleDim.Render("  (Enter lưu vào RAM · Esc hủy · không ghi đĩa)")
		parts = append(parts, RenderCard("", []string{line}, width, bannerH, true))
	case adm == adminDisabled:
		l1 := StyleDanger.Render("⊘ Server đang tắt Admin API (503 Service Unavailable — chưa cấu hình ADMIN_TOKEN trên server)")
		l2 := StyleMuted.Render("Thiết lập ADMIN_TOKEN khi chạy `jml serve`, sau đó nhấn [t] để nhập token.")
		parts = append(parts, RenderCard("", []string{l1, l2}, width, bannerH, false))
	case adm == adminUnauthorized || (!hasToken && !o.loaded):
		msg := "🔑 Cần ADMIN_TOKEN để xem và điều khiển Ops (401 Unauthorized). Nhấn [t] để nhập lại token."
		if !hasToken {
			msg = "🔑 Chưa nhập ADMIN_TOKEN. Nhấn [t] để nhập ADMIN_TOKEN vào RAM hoặc truyền --token / ADMIN_TOKEN."
		}
		parts = append(parts, RenderCard("", []string{StyleWarning.Render(msg)}, width, bannerH, false))
	}

	parts = append(parts, o.renderPipelineCard(width, pipelineH, crawlActive, autoPoll))

	left := o.renderSourcesCard(leftW, bodyH)
	right := o.renderHistoryCard(rightW, bodyH)
	parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right))

	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (o *opsState) renderPipelineCard(width, height int, crawlActive, autoPoll bool) string {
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
	return RenderCard("", []string{line1, line2}, width, height, false)
}

func (o *opsState) renderSourcesCard(width, height int) string {
	title := StyleSubtitle.Render("Nguồn Crawl") + StyleDim.Render(" (Tab đổi vùng)")
	if o.focus == opsFocusSources {
		title = StyleSubtitle.Render("▸ Nguồn Crawl") + StyleDim.Render(" (Tab đổi vùng)")
	}

	innerW := max(12, width-4)
	nameW := max(6, innerW-8)

	var body []string
	if len(o.sources) == 0 {
		body = append(body, StyleMuted.Render("Chưa có dữ liệu nguồn."))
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
			body = append(body, prefix+PadRightANSI(s.Source, nameW)+" "+badge)
		}
	}
	body = append(body, "")
	body = append(body, StyleDim.Render("[Space] Bật/Tắt"))
	body = append(body, StyleDim.Render("[c] Crawl nguồn chọn"))
	body = append(body, StyleDim.Render("[C] Crawl tất cả"))
	return RenderCard(title, body, width, height, o.focus == opsFocusSources)
}

func (o *opsState) renderHistoryCard(width, height int) string {
	focusPrefix := ""
	if o.focus == opsFocusTable {
		focusPrefix = "▸ "
	}
	header := StyleSubtitle.Render(focusPrefix+"Lịch sử Crawl Runs") + StyleMuted.Render("  [u] LLM Usage · [Enter] Chi tiết lỗi")
	tblView := o.runsTable.View()
	if o.showUsage {
		header = StyleSubtitle.Render(focusPrefix+"Chi tiết LLM Usage hôm nay") + StyleMuted.Render("  [u] Crawl Runs")
		tblView = o.usageTable.View()
	}
	lines := strings.Split(tblView, "\n")
	return RenderCard(header, lines, width, height, o.focus == opsFocusTable)
}
