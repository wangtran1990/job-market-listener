package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// TabID identifies the 4 top-level TUI workspaces.
type TabID int

const (
	TabDashboard TabID = iota
	TabJobs
	TabCVMatch
	TabOps
)

// InputMode enforces strict key routing between navigation, text inputs, and modals.
type InputMode int

const (
	ModeNormal InputMode = iota
	ModeInput
	ModeModal
)

// ModalKind identifies the active overlay modal.
type ModalKind int

const (
	ModalNone ModalKind = iota
	ModalHelp
	ModalJobDetail
	ModalCrawlError
	ModalConfirmCrawlAll
)

type toastLevel int

const (
	toastInfo toastLevel = iota
	toastSuccess
	toastWarn
	toastError
)

type adminState int

const (
	adminUnknown adminState = iota
	adminOK
	adminUnauthorized
	adminDisabled
)

const (
	minTermWidth  = 68
	minTermHeight = 18

	healthPollInterval = 30 * time.Second
	toastDuration      = 4 * time.Second
)

// Options configures the TUI session.
type Options struct {
	APIURL string
	Token  string
}

// --- Async Tea Messages ---

type healthTickMsg struct{}

type healthResultMsg struct {
	resp HealthResponse
	err  error
}

type toastClearMsg struct {
	id int64
}

type cvElapsedTickMsg struct{}

type opsPollTickMsg struct{}

// Run starts the Bubble Tea program on the alternate screen with mouse support.
func Run(ctx context.Context, opts Options) error {
	m := NewApp(opts)
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
		tea.WithContext(ctx),
	)
	_, err := p.Run()
	return err
}

// AppModel is the root Bubble Tea model coordinating all 4 tabs and global state.
type AppModel struct {
	client *Client
	keys   KeyMap
	help   help.Model
	spin   spinner.Model

	width  int
	height int

	activeTab TabID
	mode      InputMode
	modal     ModalKind

	// Health & Admin status
	healthy       bool
	healthChecked bool
	healthErr     string
	adminStatus   adminState

	// Global background activity indicators
	cvMatching     bool
	cvMatchStart   time.Time
	cvElapsedSec   int
	crawlActive    bool
	opsAutoPoll    bool
	opsPollPending bool

	// Toast notification
	toastID   int64
	toastText string
	toastKind toastLevel

	// Modals
	helpViewport       viewport.Model
	jobDetail          *JobDetailDTO
	jobDetailLoading   bool
	jobDetailViewport  viewport.Model
	crawlErrorRun      *CrawlRunDTO
	crawlErrorViewport viewport.Model

	// Tabs
	dashboard dashboardState
	jobs      jobsState
	cvMatch   cvMatchState
	ops       opsState
}

// NewApp constructs a root AppModel configured with Options.
func NewApp(opts Options) *AppModel {
	return NewAppWithClient(NewClient(opts.APIURL, opts.Token), opts)
}

// NewAppWithClient constructs a root AppModel with an explicit Client (useful for tests).
func NewAppWithClient(client *Client, opts Options) *AppModel {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(ColorCyan)

	hm := help.New()
	hm.Styles.ShortKey = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
	hm.Styles.ShortDesc = lipgloss.NewStyle().Foreground(ColorTextMuted)
	hm.Styles.ShortSeparator = lipgloss.NewStyle().Foreground(ColorBorder)
	hm.Styles.FullKey = lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
	hm.Styles.FullDesc = lipgloss.NewStyle().Foreground(ColorText)
	hm.Styles.FullSeparator = lipgloss.NewStyle().Foreground(ColorBorder)

	adm := adminUnknown
	if client.HasToken() {
		adm = adminOK
	}

	m := &AppModel{
		client:             client,
		keys:               DefaultKeyMap(),
		help:               hm,
		spin:               sp,
		width:              120,
		height:             36,
		activeTab:          TabDashboard,
		mode:               ModeNormal,
		modal:              ModalNone,
		adminStatus:        adm,
		helpViewport:       viewport.New(60, 16),
		jobDetailViewport:  viewport.New(60, 16),
		crawlErrorViewport: viewport.New(60, 16),
		dashboard:          newDashboardState(),
		jobs:               newJobsState(),
		cvMatch:            newCVMatchState(),
		ops:                newOpsState(),
	}
	m.syncKeyMapContext()
	return m
}

func (m *AppModel) syncKeyMapContext() {
	m.keys.ActiveTab = m.activeTab
	m.keys.Mode = m.mode
	m.keys.Modal = m.modal
}

// Init triggers initial health, facets, dashboard, and CV suggestion discovery.
func (m *AppModel) Init() tea.Cmd {
	return tea.Batch(
		m.spin.Tick,
		m.fetchHealthCmd(),
		m.scheduleHealthPoll(),
		m.fetchFacetsCmd(),
		m.dashboard.loadAllCmd(m.client),
		m.cvMatch.discoverRecentCmd(),
	)
}

func (m *AppModel) scheduleHealthPoll() tea.Cmd {
	return tea.Tick(healthPollInterval, func(time.Time) tea.Msg {
		return healthTickMsg{}
	})
}

func (m *AppModel) fetchHealthCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		resp, err := m.client.Healthz(ctx)
		return healthResultMsg{resp: resp, err: err}
	}
}

func (m *AppModel) setToast(level toastLevel, msg string) tea.Cmd {
	m.toastID++
	id := m.toastID
	m.toastKind = level
	m.toastText = msg
	return tea.Tick(toastDuration, func(time.Time) tea.Msg {
		return toastClearMsg{id: id}
	})
}

func (m *AppModel) openURL(raw string) tea.Cmd {
	if !IsSafeExternalURL(raw) {
		return m.setToast(toastWarn, "URL không hợp lệ hoặc không an toàn (chỉ hỗ trợ http/https)")
	}
	cmd := exec.Command("xdg-open", raw)
	if err := cmd.Start(); err != nil {
		return m.setToast(toastInfo, "Mở thủ công: "+Truncate(raw, max(20, m.width-20)))
	}
	go func() { _ = cmd.Wait() }()
	return m.setToast(toastSuccess, "Đã mở liên kết: "+Truncate(raw, max(20, m.width-24)))
}

func (m *AppModel) copyOrShowURL(raw string) tea.Cmd {
	if !IsSafeExternalURL(raw) {
		return m.setToast(toastWarn, "Không có URL hợp lệ để sao chép")
	}
	for _, tool := range [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	} {
		if path, err := exec.LookPath(tool[0]); err == nil {
			cmd := exec.Command(path, tool[1:]...)
			cmd.Stdin = strings.NewReader(raw)
			if err := cmd.Run(); err == nil {
				return m.setToast(toastSuccess, "Đã chép URL: "+Truncate(raw, max(20, m.width-20)))
			}
		}
	}
	return m.setToast(toastInfo, "URL: "+raw)
}

func (m *AppModel) switchTab(tab TabID) tea.Cmd {
	if m.activeTab == tab {
		return nil
	}
	m.activeTab = tab
	m.mode = ModeNormal
	m.syncKeyMapContext()

	switch tab {
	case TabDashboard:
		if !m.dashboard.loaded && !m.dashboard.loading {
			return m.dashboard.loadAllCmd(m.client)
		}
	case TabJobs:
		if !m.jobs.loaded && !m.jobs.loading {
			return m.jobs.fetchCmd(m.client)
		}
	case TabCVMatch:
		if len(m.cvMatch.suggestions) == 0 {
			return m.cvMatch.discoverRecentCmd()
		}
	case TabOps:
		if !m.ops.loaded && !m.ops.loading {
			return m.ops.loadAllCmd(m.client)
		}
	}
	return nil
}

func (m *AppModel) contentWidth() int {
	return max(40, m.width-2)
}

func (m *AppModel) contentHeight() int {
	// Header(1) + TabBar(2) + Toast(1) + Footer(1) = 5 lines chrome
	return max(8, m.height-5)
}

func (m *AppModel) resizeComponents() {
	cw := m.contentWidth()
	ch := m.contentHeight()
	m.help.Width = max(20, m.width-2)

	modalW := max(44, min(cw-4, 96))
	modalH := max(10, ch-4)
	m.helpViewport.Width = modalW - 6
	m.helpViewport.Height = modalH - 4
	m.jobDetailViewport.Width = modalW - 6
	m.jobDetailViewport.Height = modalH - 5
	m.crawlErrorViewport.Width = modalW - 6
	m.crawlErrorViewport.Height = modalH - 5

	m.jobs.resize(cw, ch)
	m.cvMatch.resize(cw, ch)
	m.ops.resize(cw, ch)
}

// Update handles all Bubble Tea messages and user interactions.
func (m *AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeComponents()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case toastClearMsg:
		if msg.id == m.toastID {
			m.toastText = ""
		}
		return m, nil

	case healthTickMsg:
		return m, tea.Batch(m.fetchHealthCmd(), m.scheduleHealthPoll())

	case healthResultMsg:
		m.healthChecked = true
		if msg.err != nil {
			m.healthy = false
			m.healthErr = msg.err.Error()
		} else {
			m.healthy = strings.EqualFold(msg.resp.Status, "ok")
			m.healthErr = ""
		}
		return m, nil

	case cvElapsedTickMsg:
		if m.cvMatching {
			m.cvElapsedSec = int(time.Since(m.cvMatchStart).Seconds())
			return m, tea.Tick(time.Second, func(time.Time) tea.Msg { return cvElapsedTickMsg{} })
		}
		return m, nil

	case opsPollTickMsg:
		m.opsPollPending = false
		if m.opsAutoPoll || m.crawlActive {
			if m.activeTab == TabOps || m.crawlActive {
				cmds = append(cmds, m.ops.loadAllCmd(m.client), m.scheduleOpsPoll())
				return m, tea.Batch(cmds...)
			}
		}
		return m, nil

	// Tab 1 messages
	case dashboardLoadedMsg:
		return m, m.dashboard.handleLoaded(msg)

	// Tab 2 & shared facets/detail messages
	case facetsLoadedMsg:
		m.dashboard.facets = msg.facets
		m.jobs.facets = msg.facets
		m.cvMatch.facets = msg.facets
		if msg.err != nil {
			return m, m.setToast(toastWarn, "Không tải được facets: "+msg.err.Error())
		}
		return m, nil

	case jobsLoadedMsg:
		if cmd := m.jobs.handleLoaded(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if msg.err != nil {
			cmds = append(cmds, m.setToast(toastError, "Lỗi tải danh sách job: "+msg.err.Error()))
		}
		return m, tea.Batch(cmds...)

	case jobDetailLoadedMsg:
		m.jobDetailLoading = false
		if msg.err != nil {
			m.modal = ModalNone
			m.mode = ModeNormal
			m.syncKeyMapContext()
			return m, m.setToast(toastError, "Không tải được chi tiết job: "+msg.err.Error())
		}
		d := msg.detail
		m.jobDetail = &d
		m.jobDetailViewport.SetContent(renderJobDetailContent(d, m.jobDetailViewport.Width))
		m.jobDetailViewport.GotoTop()
		return m, nil

	// Tab 3 messages
	case cvSuggestionsMsg:
		m.cvMatch.suggestions = msg.items
		return m, nil

	case cvMatchDoneMsg:
		m.cvMatching = false
		m.cvMatch.loading = false
		if msg.err != nil {
			return m, m.setToast(toastError, "Đối chiếu CV thất bại: "+msg.err.Error())
		}
		m.cvMatch.result = &msg.resp
		m.cvMatch.selectedIdx = 0
		m.cvMatch.syncDetailViewport()
		return m, m.setToast(toastSuccess, fmt.Sprintf("Đối chiếu xong: %d job phù hợp nhất", len(msg.resp.Items)))

	// Tab 4 messages
	case opsLoadedMsg:
		cmd := m.handleOpsLoaded(msg)
		return m, cmd

	case sourcePatchedMsg:
		if msg.err != nil {
			m.classifyAdminErr(msg.err)
			return m, m.setToast(toastError, "Cập nhật nguồn thất bại: "+msg.err.Error())
		}
		m.adminStatus = adminOK
		for i := range m.ops.sources {
			if m.ops.sources[i].Source == msg.updated.Source {
				m.ops.sources[i] = msg.updated
			}
		}
		state := "tắt"
		if msg.updated.Enabled {
			state = "bật"
		}
		return m, m.setToast(toastSuccess, fmt.Sprintf("Đã %s nguồn %s", state, msg.updated.Source))

	case crawlTriggeredMsg:
		if msg.err != nil {
			m.classifyAdminErr(msg.err)
			if IsConflict(msg.err) {
				m.crawlActive = true
				return m, tea.Batch(
					m.setToast(toastWarn, "409 Conflict: Một tiến trình crawl khác đang chạy"),
					m.ensureOpsPoll(),
				)
			}
			return m, m.setToast(toastError, "Không thể kích hoạt crawl: "+msg.err.Error())
		}
		m.adminStatus = adminOK
		m.crawlActive = true
		m.opsAutoPoll = true
		return m, tea.Batch(
			m.setToast(toastSuccess, fmt.Sprintf("Đã khởi chạy crawl (%s)", strings.Join(msg.resp.Sources, ", "))),
			m.ops.loadAllCmd(m.client),
			m.ensureOpsPoll(),
		)

	case retryDeadDoneMsg:
		if msg.err != nil {
			m.classifyAdminErr(msg.err)
			return m, m.setToast(toastError, "Retry dead thất bại: "+msg.err.Error())
		}
		m.adminStatus = adminOK
		return m, tea.Batch(
			m.setToast(toastSuccess, fmt.Sprintf("Đã đưa %d tin dead về pending", msg.retried)),
			m.ops.loadAllCmd(m.client),
		)

	case tea.KeyMsg:
		// Ctrl+C ALWAYS exits cleanly in every mode.
		if msg.Type == tea.KeyCtrlC {
			return m, tea.Quit
		}

		if m.mode == ModeModal {
			return m, m.updateModal(msg)
		}
		if m.mode == ModeInput {
			return m, m.updateInputMode(msg)
		}

		// ModeNormal global shortcuts
		switch {
		case key.Matches(msg, m.keys.Quit):
			return m, tea.Quit
		case key.Matches(msg, m.keys.Help):
			m.openHelpModal()
			return m, nil
		case key.Matches(msg, m.keys.Tab1):
			return m, m.switchTab(TabDashboard)
		case key.Matches(msg, m.keys.Tab2):
			return m, m.switchTab(TabJobs)
		case key.Matches(msg, m.keys.Tab3):
			return m, m.switchTab(TabCVMatch)
		case key.Matches(msg, m.keys.Tab4):
			return m, m.switchTab(TabOps)
		case key.Matches(msg, m.keys.NextTab):
			return m, m.switchTab(TabID((int(m.activeTab) + 1) % 4))
		case key.Matches(msg, m.keys.PrevTab):
			return m, m.switchTab(TabID((int(m.activeTab) + 3) % 4))
		case key.Matches(msg, m.keys.Refresh):
			return m, m.refreshActiveTab()
		}

		// Delegate ModeNormal keys to active tab
		return m, m.updateActiveTab(msg)
	}

	// Non-key messages (e.g. filepicker readDirMsg) must reach active tab when needed
	if m.activeTab == TabCVMatch && m.cvMatch.pickingFile {
		return m, m.cvMatch.updateFilePickerMsg(msg, m)
	}
	return m, nil
}

func (m *AppModel) updateInputMode(msg tea.KeyMsg) tea.Cmd {
	switch m.activeTab {
	case TabJobs:
		return m.jobs.updateInput(msg, m)
	case TabCVMatch:
		return m.cvMatch.updateInput(msg, m)
	case TabOps:
		return m.ops.updateInput(msg, m)
	default:
		if msg.Type == tea.KeyEsc {
			m.mode = ModeNormal
			m.syncKeyMapContext()
		}
		return nil
	}
}

func (m *AppModel) updateActiveTab(msg tea.KeyMsg) tea.Cmd {
	switch m.activeTab {
	case TabDashboard:
		return m.dashboard.update(msg, m)
	case TabJobs:
		return m.jobs.update(msg, m)
	case TabCVMatch:
		return m.cvMatch.update(msg, m)
	case TabOps:
		return m.ops.update(msg, m)
	default:
		return nil
	}
}

func (m *AppModel) refreshActiveTab() tea.Cmd {
	switch m.activeTab {
	case TabDashboard:
		return tea.Batch(m.fetchHealthCmd(), m.fetchFacetsCmd(), m.dashboard.loadAllCmd(m.client))
	case TabJobs:
		return tea.Batch(m.fetchFacetsCmd(), m.jobs.fetchCmd(m.client))
	case TabCVMatch:
		return tea.Batch(m.fetchFacetsCmd(), m.cvMatch.discoverRecentCmd())
	case TabOps:
		return m.ops.loadAllCmd(m.client)
	default:
		return nil
	}
}

func (m *AppModel) openHelpModal() {
	m.modal = ModalHelp
	m.mode = ModeModal
	m.syncKeyMapContext()
	m.help.ShowAll = true
	content := strings.Join([]string{
		StyleTitle.Render("HƯỚNG DẪN PHÍM TẮT JML TUI"),
		"",
		m.help.FullHelpView(m.keys.FullHelp()),
		"",
		StyleMuted.Render("Ghi chú chế độ nhập liệu:"),
		"  • Khi gõ tìm kiếm (/), đường dẫn CV (e), token (t) hoặc chọn file (Ctrl+O),",
		"    tất cả phím ký tự đi thẳng vào ô nhập; nhấn Esc để quay lại điều hướng.",
		"  • Ctrl+C luôn thoát an toàn ở mọi màn hình.",
	}, "\n")
	m.helpViewport.SetContent(content)
	m.helpViewport.GotoTop()
}

func (m *AppModel) openJobDetailModal(id int64) tea.Cmd {
	m.modal = ModalJobDetail
	m.mode = ModeModal
	m.syncKeyMapContext()
	m.jobDetail = nil
	m.jobDetailLoading = true
	m.jobDetailViewport.SetContent("Đang tải chi tiết công việc...")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), stdHTTPTimeout)
		defer cancel()
		detail, err := m.client.GetJobDetail(ctx, id)
		return jobDetailLoadedMsg{detail: detail, err: err}
	}
}

func (m *AppModel) openCrawlErrorModal(run CrawlRunDTO) {
	m.modal = ModalCrawlError
	m.mode = ModeModal
	m.syncKeyMapContext()
	r := run
	m.crawlErrorRun = &r
	errText := "(Không có thông báo lỗi)"
	if run.ErrorSummary != nil && strings.TrimSpace(*run.ErrorSummary) != "" {
		errText = *run.ErrorSummary
	}
	header := fmt.Sprintf("Crawl Run #%d · %s · %s\nBắt đầu: %s\nFetched: %d | New: %d | Updated: %d | Skipped: %d | Failed: %d\n\n",
		run.ID, run.Source, run.Status, run.StartedAt.Format("2006-01-02 15:04:05"),
		run.FetchedCount, run.NewCount, run.UpdatedCount, run.SkippedCount, run.FailedCount)
	m.crawlErrorViewport.SetContent(header + WrapText(errText, max(30, m.crawlErrorViewport.Width)))
	m.crawlErrorViewport.GotoTop()
}

func (m *AppModel) updateModal(msg tea.KeyMsg) tea.Cmd {
	if m.modal == ModalConfirmCrawlAll {
		switch msg.String() {
		case "y", "Y", "enter":
			m.modal = ModalNone
			m.mode = ModeNormal
			m.syncKeyMapContext()
			return m.ops.triggerCrawlCmd(m.client, nil)
		case "n", "N", "esc", "q":
			m.modal = ModalNone
			m.mode = ModeNormal
			m.syncKeyMapContext()
			return m.setToast(toastInfo, "Đã hủy crawl tất cả nguồn")
		}
		return nil
	}

	if msg.Type == tea.KeyEsc || msg.String() == "q" || (m.modal == ModalHelp && msg.String() == "?") {
		m.modal = ModalNone
		m.mode = ModeNormal
		m.syncKeyMapContext()
		return nil
	}

	switch m.modal {
	case ModalHelp:
		var cmd tea.Cmd
		m.helpViewport, cmd = m.helpViewport.Update(msg)
		return cmd
	case ModalCrawlError:
		var cmd tea.Cmd
		m.crawlErrorViewport, cmd = m.crawlErrorViewport.Update(msg)
		return cmd
	case ModalJobDetail:
		if m.jobDetail != nil {
			links := safeLinks(m.jobDetail.SourceLinks)
			s := msg.String()
			if s == "x" && len(links) > 0 {
				return m.openURL(links[0].URL)
			}
			if s == "y" && len(links) > 0 {
				return m.copyOrShowURL(links[0].URL)
			}
			if len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
				idx := int(s[0] - '1')
				if idx < len(links) {
					return m.openURL(links[idx].URL)
				}
			}
		}
		var cmd tea.Cmd
		m.jobDetailViewport, cmd = m.jobDetailViewport.Update(msg)
		return cmd
	}
	return nil
}

func (m *AppModel) classifyAdminErr(err error) {
	switch {
	case IsAdminDisabled(err):
		m.adminStatus = adminDisabled
	case IsUnauthorized(err):
		m.adminStatus = adminUnauthorized
	}
}

func (m *AppModel) scheduleOpsPoll() tea.Cmd {
	if m.opsPollPending {
		return nil
	}
	m.opsPollPending = true
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return opsPollTickMsg{}
	})
}

func (m *AppModel) ensureOpsPoll() tea.Cmd {
	if !m.opsAutoPoll && !m.crawlActive {
		return nil
	}
	return m.scheduleOpsPoll()
}

func (m *AppModel) handleOpsLoaded(msg opsLoadedMsg) tea.Cmd {
	m.ops.loading = false
	if msg.err != nil {
		m.ops.lastErr = msg.err.Error()
		m.classifyAdminErr(msg.err)
		return m.setToast(toastError, "Lỗi Ops: "+msg.err.Error())
	}
	m.ops.lastErr = ""
	m.ops.loaded = true
	m.adminStatus = adminOK
	m.ops.pipeline = msg.pipeline
	m.ops.sources = msg.sources
	m.ops.runs = msg.runs
	m.ops.syncTables()

	running := false
	for _, r := range msg.runs {
		if strings.EqualFold(r.Status, "running") {
			running = true
			break
		}
	}
	if msg.pipeline.Processing > 0 || msg.pipeline.Pending > 0 {
		running = true
	}
	m.crawlActive = running
	if running && !m.opsAutoPoll {
		m.opsAutoPoll = true
	}
	return m.ensureOpsPoll()
}

// View renders the full terminal UI.
func (m *AppModel) View() string {
	if m.width < minTermWidth || m.height < minTermHeight {
		warn := StyleModal.Render(
			StyleWarning.Render("⚠ Cửa sổ terminal quá nhỏ") + "\n\n" +
				fmt.Sprintf("Kích thước hiện tại: %dx%d\nYêu cầu tối thiểu:   %dx%d\n\nVui lòng phóng to terminal để sử dụng JML TUI.\n(Nhấn Ctrl+C hoặc q để thoát)",
					m.width, m.height, minTermWidth, minTermHeight),
		)
		return lipgloss.Place(max(1, m.width), max(1, m.height), lipgloss.Center, lipgloss.Center, warn)
	}

	if m.mode == ModeModal && m.modal != ModalNone {
		return m.renderModalOverlay()
	}

	header := m.renderHeader()
	tabs := m.renderTabBar()
	body := m.renderBody()
	toast := m.renderToastBar()
	footer := m.renderFooter()

	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, body, toast, footer)
}

func (m *AppModel) renderHeader() string {
	brand := StyleBrand.Render("◆ JML") + StyleDim.Render(" · Vietnam IT Job Market")

	var bgParts []string
	if m.cvMatching {
		bgParts = append(bgParts, RenderBadge(fmt.Sprintf("%s CV Match %ds", m.spin.View(), m.cvElapsedSec), ColorBg, ColorCyan))
	}
	if m.crawlActive {
		bgParts = append(bgParts, RenderBadge(fmt.Sprintf("%s Đang Crawl/Xử lý", m.spin.View()), ColorBg, ColorPrimary))
	}

	healthBadge := RenderBadge("● Đang kiểm tra", ColorTextMuted, ColorSurfaceElev)
	if m.healthChecked {
		if m.healthy {
			healthBadge = RenderBadge("● API Online", ColorBg, ColorSuccess)
		} else {
			healthBadge = RenderBadge("● API Offline", ColorBg, ColorDanger)
		}
	}

	var admBadge string
	switch m.adminStatus {
	case adminOK:
		admBadge = RenderBadge("🔒 Admin", ColorSuccess, ColorSurfaceElev)
	case adminUnauthorized:
		admBadge = RenderBadge("🔑 Token sai (401)", ColorBg, ColorWarning)
	case adminDisabled:
		admBadge = RenderBadge("⊘ Admin Disabled 503", ColorBg, ColorDanger)
	default:
		admBadge = RenderBadge("🔑 Chưa nhập Token", ColorTextMuted, ColorSurfaceElev)
	}

	right := strings.Join(append(bgParts, healthBadge, admBadge), " ")
	gap := max(1, m.width-lipgloss.Width(brand)-lipgloss.Width(right)-2)
	line := brand + strings.Repeat(" ", gap) + right
	return StyleHeader.Width(m.width).Render(line)
}

func (m *AppModel) renderTabBar() string {
	labels := []struct {
		id    TabID
		label string
	}{
		{TabDashboard, "[1] Tổng quan"},
		{TabJobs, "[2] Khám phá Job"},
		{TabCVMatch, "[3] Đối chiếu CV"},
		{TabOps, "[4] Vận hành (Ops)"},
	}
	parts := make([]string, len(labels))
	for i, t := range labels {
		if t.id == m.activeTab {
			parts[i] = StyleTabActive.Render(t.label)
		} else {
			parts[i] = StyleTabInactive.Render(t.label)
		}
	}
	row := strings.Join(parts, " ")
	modeTag := ""
	switch m.mode {
	case ModeInput:
		modeTag = RenderBadge("INPUT (Esc thoát)", ColorBg, ColorWarning)
	case ModeModal:
		modeTag = RenderBadge("MODAL (Esc đóng)", ColorBg, ColorCyan)
	}
	if modeTag != "" {
		gap := max(1, m.width-lipgloss.Width(row)-lipgloss.Width(modeTag)-2)
		row = row + strings.Repeat(" ", gap) + modeTag
	}
	return StyleTabBar.Width(m.width).Render(row)
}

func (m *AppModel) renderBody() string {
	cw := m.contentWidth()
	ch := m.contentHeight()
	var content string
	switch m.activeTab {
	case TabDashboard:
		content = m.dashboard.view(cw, ch)
	case TabJobs:
		content = m.jobs.view(cw, ch)
	case TabCVMatch:
		content = m.cvMatch.view(cw, ch, m.cvMatching, m.cvElapsedSec)
	case TabOps:
		content = m.ops.view(cw, ch, m.adminStatus, m.crawlActive, m.opsAutoPoll, m.client.HasToken())
	}
	return lipgloss.NewStyle().
		Width(m.width).
		Height(ch).
		Padding(0, 1).
		Render(content)
}

func (m *AppModel) renderToastBar() string {
	if m.toastText == "" {
		return StyleDim.Width(m.width).Padding(0, 1).Render("API: " + m.client.BaseURL())
	}
	var st lipgloss.Style
	prefix := "ℹ "
	switch m.toastKind {
	case toastSuccess:
		st = StyleSuccess
		prefix = "✓ "
	case toastWarn:
		st = StyleWarning
		prefix = "⚠ "
	case toastError:
		st = StyleDanger
		prefix = "✗ "
	default:
		st = StyleSubtitle
	}
	return st.Width(m.width).Padding(0, 1).Render(Truncate(prefix+m.toastText, max(10, m.width-2)))
}

func (m *AppModel) renderFooter() string {
	m.syncKeyMapContext()
	m.help.ShowAll = false
	return StyleFooter.Width(m.width).Render(m.help.View(m.keys))
}

func (m *AppModel) renderModalOverlay() string {
	cw := m.contentWidth()
	ch := m.contentHeight()
	modalW := max(44, min(cw-4, 96))

	var title string
	var body string
	switch m.modal {
	case ModalHelp:
		title = StyleTitle.Render("Trợ giúp & Phím tắt") + StyleMuted.Render("  (↑/↓ cuộn · Esc/? đóng)")
		body = m.helpViewport.View()
	case ModalJobDetail:
		title = StyleTitle.Render("Chi tiết công việc (Metrics chuẩn hóa)") + StyleMuted.Render("  (x/1-9 mở link · y chép URL · Esc đóng)")
		if m.jobDetailLoading {
			body = m.spin.View() + " Đang tải từ /api/jobs/{id}..."
		} else {
			body = m.jobDetailViewport.View()
		}
	case ModalCrawlError:
		title = StyleTitle.Render("Chi tiết Crawl Run & Error Summary") + StyleMuted.Render("  (↑/↓ cuộn · Esc đóng)")
		body = m.crawlErrorViewport.View()
	case ModalConfirmCrawlAll:
		title = StyleWarning.Render("Xác nhận kích hoạt Crawl toàn bộ nguồn đang bật?")
		body = "\nHệ thống sẽ gọi POST /api/crawl/trigger cho tất cả nguồn đang bật.\n" +
			"Tiến trình chạy nền bất đồng bộ (202 Accepted).\n\n" +
			StyleSuccess.Render("[y / Enter]") + " Bắt đầu crawl    " + StyleDanger.Render("[n / Esc]") + " Hủy"
		box := StyleModal.Width(min(72, modalW)).Render(title + "\n" + body)
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}

	box := StyleModal.Width(modalW).Height(min(m.height-4, ch)).Render(title + "\n" + strings.Repeat("─", max(10, modalW-6)) + "\n" + body)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

func safeLinks(links []SourceLinkDTO) []SourceLinkDTO {
	out := make([]SourceLinkDTO, 0, len(links))
	for _, l := range links {
		if IsSafeExternalURL(l.URL) {
			out = append(out, l)
		}
	}
	return out
}
