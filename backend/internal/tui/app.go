package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"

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
	clipboardTimeout   = 2 * time.Second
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

type clipboardResultMsg struct {
	url    string
	copied bool
}

// Run starts the Bubble Tea program on the alternate screen.
func Run(ctx context.Context, opts Options) error {
	m := NewApp(opts)
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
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
	healthy        bool
	healthChecked  bool
	healthErr      string
	adminStatus    adminState
	cvMatchEnabled bool

	// Global background activity indicators
	cvMatching      bool
	cvMatchStart    time.Time
	cvElapsedSec    int
	crawlActive     bool
	opsAutoPoll     bool
	opsAutoPollAuto bool
	opsPollPending  bool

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
		height:             35,
		activeTab:          TabDashboard,
		mode:               ModeNormal,
		modal:              ModalNone,
		adminStatus:        adm,
		cvMatchEnabled:     true,
		helpViewport:       viewport.New(60, 16),
		jobDetailViewport:  viewport.New(60, 16),
		crawlErrorViewport: viewport.New(60, 16),
		dashboard:          newDashboardState(),
		jobs:               newJobsState(),
		cvMatch:            newCVMatchState(),
		ops:                newOpsState(),
	}
	m.syncKeyMapContext()
	m.resizeComponents()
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
	m.toastText = strings.ReplaceAll(strings.ReplaceAll(msg, "\r", ""), "\n", " ")
	return tea.Tick(toastDuration, func(time.Time) tea.Msg {
		return toastClearMsg{id: id}
	})
}

func sanitizeControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' || r == '\x1b' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func sanitizeSingleLineText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		if r == '\x1b' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

func (m *AppModel) openURL(raw string) tea.Cmd {
	clean := sanitizeControlChars(strings.TrimSpace(raw))
	if !IsSafeExternalURL(clean) {
		return m.setToast(toastWarn, "URL không hợp lệ hoặc không an toàn (chỉ hỗ trợ http/https)")
	}
	cmd := exec.Command("xdg-open", clean)
	if err := cmd.Start(); err != nil {
		return m.setToast(toastInfo, "Mở thủ công: "+TruncateANSI(clean, max(20, m.width-20)))
	}
	go func() { _ = cmd.Wait() }()
	return m.setToast(toastSuccess, "Đã mở liên kết: "+TruncateANSI(clean, max(20, m.width-24)))
}

func (m *AppModel) copyOrShowURL(raw string) tea.Cmd {
	clean := sanitizeControlChars(strings.TrimSpace(raw))
	if !IsSafeExternalURL(clean) {
		return m.setToast(toastWarn, "Không có URL hợp lệ để sao chép")
	}
	return func() tea.Msg {
		for _, tool := range [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
		} {
			path, err := exec.LookPath(tool[0])
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
			cmd := exec.CommandContext(ctx, path, tool[1:]...)
			cmd.Stdin = strings.NewReader(clean)
			cmd.Stdout = nil
			cmd.Stderr = nil
			err = cmd.Run()
			cancel()
			if err == nil {
				return clipboardResultMsg{url: clean, copied: true}
			}
		}
		return clipboardResultMsg{url: clean, copied: false}
	}
}

func (m *AppModel) enabledTabs() []TabID {
	if m.cvMatchEnabled {
		return []TabID{TabDashboard, TabJobs, TabCVMatch, TabOps}
	}
	return []TabID{TabDashboard, TabJobs, TabOps}
}

func (m *AppModel) cycleTab(delta int) TabID {
	tabs := m.enabledTabs()
	idx := 0
	for i, t := range tabs {
		if t == m.activeTab {
			idx = i
			break
		}
	}
	next := (idx + delta + len(tabs)) % len(tabs)
	return tabs[next]
}

func (m *AppModel) switchTab(tab TabID) tea.Cmd {
	if tab == TabCVMatch && !m.cvMatchEnabled {
		return nil
	}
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
		m.jobs.resize(m.contentWidth(), m.contentHeight())
		if !m.jobs.loaded && !m.jobs.loading {
			return m.jobs.fetchCmd(m.client)
		}
	case TabCVMatch:
		m.cvMatch.resize(m.contentWidth(), m.contentHeight())
		if len(m.cvMatch.suggestions) == 0 {
			return m.cvMatch.discoverRecentCmd()
		}
	case TabOps:
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		var cmds []tea.Cmd
		if m.client.HasToken() && !m.ops.loaded && !m.ops.loading {
			cmds = append(cmds, m.ops.loadAllCmd(m.client))
		}
		if m.opsAutoPoll || m.crawlActive {
			cmds = append(cmds, m.ensureOpsPoll())
		}
		return tea.Batch(cmds...)
	}
	return nil
}

func (m *AppModel) contentWidth() int {
	return max(40, m.width-2)
}

func (m *AppModel) contentHeight() int {
	// Line 1: Header + Line 2: TabBar + Line 3: Divider + Line H-1: Toast + Line H: Footer = 5 chrome lines
	return max(1, m.height-5)
}

func (m *AppModel) resizeComponents() {
	cw := m.contentWidth()
	ch := m.contentHeight()

	modalW := min(max(40, m.width-2), max(44, min(cw-4, 96)))
	modalH := min(max(8, m.height-2), max(10, ch))
	modalInnerW := max(20, modalW-6)

	m.help.Width = modalInnerW
	m.helpViewport.Width = modalInnerW
	m.helpViewport.Height = max(4, modalH-5)
	m.jobDetailViewport.Width = modalInnerW
	m.jobDetailViewport.Height = max(4, modalH-5)
	m.crawlErrorViewport.Width = modalInnerW
	m.crawlErrorViewport.Height = max(4, modalH-5)

	m.jobs.resize(cw, ch)
	m.cvMatch.resize(cw, ch)
	m.ops.lastAdm = m.adminStatus
	m.ops.lastHasToken = m.client.HasToken()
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

	case clipboardResultMsg:
		if msg.copied {
			return m, m.setToast(toastSuccess, "Đã chép URL: "+TruncateANSI(msg.url, max(20, m.width-20)))
		}
		return m, m.setToast(toastInfo, "URL: "+msg.url)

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
			if msg.resp.Features != nil {
				m.cvMatchEnabled = msg.resp.Features.CVMatch
				if !m.cvMatchEnabled && m.activeTab == TabCVMatch {
					m.activeTab = TabDashboard
					m.mode = ModeNormal
					m.syncKeyMapContext()
				}
			}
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
		m.cvMatch.clampSelectedIdx()
		if len(msg.resp.Items) > 0 {
			m.cvMatch.focus = cvFocusList
		}
		m.cvMatch.syncDetailViewport()
		return m, m.setToast(toastSuccess, fmt.Sprintf("Đối chiếu xong: %d job phù hợp nhất", len(msg.resp.Items)))

	// Tab 4 messages
	case opsLoadedMsg:
		cmd := m.handleOpsLoaded(msg)
		return m, cmd

	case sourcePatchedMsg:
		if msg.err != nil {
			m.classifyAdminErr(msg.err)
			m.ops.syncLayout(m.adminStatus, m.client.HasToken())
			return m, m.setToast(toastError, "Cập nhật nguồn thất bại: "+msg.err.Error())
		}
		m.adminStatus = adminOK
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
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
			m.ops.syncLayout(m.adminStatus, m.client.HasToken())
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
		m.opsAutoPollAuto = true
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		return m, tea.Batch(
			m.setToast(toastSuccess, fmt.Sprintf("Đã khởi chạy crawl (%s)", strings.Join(msg.resp.Sources, ", "))),
			m.ops.loadAllCmd(m.client),
			m.ensureOpsPoll(),
		)

	case retryDeadDoneMsg:
		if msg.err != nil {
			m.classifyAdminErr(msg.err)
			m.ops.syncLayout(m.adminStatus, m.client.HasToken())
			return m, m.setToast(toastError, "Retry dead thất bại: "+msg.err.Error())
		}
		m.adminStatus = adminOK
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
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
			if !m.cvMatchEnabled {
				return m, nil
			}
			return m, m.switchTab(TabCVMatch)
		case key.Matches(msg, m.keys.Tab4):
			return m, m.switchTab(TabOps)
		case key.Matches(msg, m.keys.NextTab):
			return m, m.switchTab(m.cycleTab(1))
		case key.Matches(msg, m.keys.PrevTab):
			return m, m.switchTab(m.cycleTab(-1))
		case key.Matches(msg, m.keys.Refresh):
			return m, m.refreshActiveTab()
		}

		// Delegate ModeNormal keys to active tab
		return m, m.updateActiveTab(msg)
	}

	// Non-key messages (e.g. cursor.BlinkMsg, filepicker readDirMsg) must reach active inputs.
	if m.mode == ModeInput {
		switch m.activeTab {
		case TabJobs:
			return m, m.jobs.updateNonKey(msg)
		case TabCVMatch:
			return m, m.cvMatch.updateNonKey(msg)
		case TabOps:
			return m, m.ops.updateNonKey(msg)
		}
	}
	if m.activeTab == TabCVMatch && m.cvMatch.pickingFile {
		return m, m.cvMatch.updateNonKey(msg)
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
	modalInnerW := max(20, m.helpViewport.Width)
	m.help.Width = modalInnerW
	content := strings.Join([]string{
		StyleTitle.Render("HƯỚNG DẪN PHÍM TẮT JML TUI"),
		"",
		m.help.FullHelpView(m.keys.FullHelp()),
		"",
		StyleMuted.Render("Ghi chú chế độ nhập liệu:"),
		WrapText("  • Khi gõ tìm kiếm (/), đường dẫn CV (e), token (t) hoặc chọn file (Ctrl+O), tất cả phím ký tự đi thẳng vào ô nhập; nhấn Esc để quay lại điều hướng.", modalInnerW),
		WrapText("  • Ctrl+C luôn thoát an toàn ở mọi màn hình.", modalInnerW),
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
	if run.ErrorSummary != nil {
		if clean := sanitizeSingleLineText(*run.ErrorSummary); clean != "" {
			errText = clean
		}
	}
	header := fmt.Sprintf("Crawl Run #%d · %s · %s\nBắt đầu: %s\nFetched: %d | New: %d | Updated: %d | Skipped: %d | Failed: %d\n\n",
		run.ID, run.Source, run.Status, run.StartedAt.Format("2006-01-02 15:04:05"),
		run.FetchedCount, run.NewCount, run.UpdatedCount, run.SkippedCount, run.FailedCount)
	m.crawlErrorViewport.SetContent(header + WrapText(errText, max(24, m.crawlErrorViewport.Width)))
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
		m.ops.syncLayout(m.adminStatus, m.client.HasToken())
		if IsUnauthorized(msg.err) && !m.client.HasToken() {
			return nil
		}
		return m.setToast(toastError, "Lỗi Ops: "+msg.err.Error())
	}
	m.ops.lastErr = ""
	m.ops.loaded = true
	m.adminStatus = adminOK
	m.ops.pipeline = msg.pipeline
	m.ops.sources = msg.sources
	m.ops.runs = msg.runs
	m.ops.syncLayout(m.adminStatus, m.client.HasToken())
	m.ops.syncTables()

	crawlActive := msg.pipeline.Crawl.Active || msg.pipeline.Progress.Active
	if !crawlActive {
		for _, r := range msg.runs {
			if strings.EqualFold(r.Status, "running") {
				crawlActive = true
				break
			}
		}
	}
	m.crawlActive = crawlActive

	hasWork := crawlActive || msg.pipeline.Pending > 0 || msg.pipeline.Processing > 0 || msg.pipeline.Progress.DedupPending > 0
	if hasWork && !m.opsAutoPoll {
		m.opsAutoPoll = true
		m.opsAutoPollAuto = true
	} else if !hasWork && m.opsAutoPoll && m.opsAutoPollAuto {
		m.opsAutoPoll = false
		m.opsAutoPollAuto = false
	}
	return m.ensureOpsPoll()
}

// View renders the full terminal UI while strictly enforcing frame width & height budgets.
func (m *AppModel) View() string {
	w := max(1, m.width)
	h := max(1, m.height)

	if w < minTermWidth || h < minTermHeight {
		warn := StyleModal.MaxWidth(w).Render(
			StyleWarning.Render("⚠ Cửa sổ terminal quá nhỏ") + "\n\n" +
				fmt.Sprintf("Hiện tại: %dx%d\nTối thiểu: %dx%d\n\nPhóng to terminal để dùng JML TUI.\n(Ctrl+C hoặc q thoát)",
					m.width, m.height, minTermWidth, minTermHeight),
		)
		placed := lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, warn)
		return fitFrame(placed, w, h)
	}

	if m.mode == ModeModal && m.modal != ModalNone {
		return fitFrame(m.renderModalOverlay(), w, h)
	}

	header := TruncateANSI(m.renderHeader(), w)
	tabs := TruncateANSI(m.renderTabBar(), w)
	divider := lipgloss.NewStyle().Foreground(ColorBorder).Render(strings.Repeat("─", w))

	bodyH := m.contentHeight()
	bodyLines := m.renderBodyLines(bodyH)

	toast := TruncateANSI(m.renderToastBar(), w)
	footer := TruncateANSI(m.renderFooter(), w)

	frame := make([]string, 0, h)
	frame = append(frame, header, tabs, divider)
	frame = append(frame, bodyLines...)
	frame = append(frame, toast, footer)
	return fitFrame(strings.Join(frame, "\n"), w, h)
}

func fitFrame(rendered string, width, height int) string {
	lines := strings.Split(rendered, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		if i < len(lines) {
			out[i] = TruncateANSI(strings.ReplaceAll(lines[i], "\r", ""), width)
		} else {
			out[i] = ""
		}
	}
	return strings.Join(out, "\n")
}

func (m *AppModel) renderHeader() string {
	brand := StyleBrand.Render("◆ JML")
	if m.width >= 96 {
		brand += StyleDim.Render(" · Vietnam IT Job Market")
	}

	var bgParts []string
	if m.cvMatching {
		bgParts = append(bgParts, RenderBadge(fmt.Sprintf("%s CV %ds", m.spin.View(), m.cvElapsedSec), ColorBg, ColorCyan))
	}
	if m.crawlActive {
		lbl := "Đang Crawl/Xử lý"
		if m.width < 90 {
			lbl = "Crawling"
		}
		bgParts = append(bgParts, RenderBadge(fmt.Sprintf("%s %s", m.spin.View(), lbl), ColorBg, ColorPrimary))
	}

	healthBadge := RenderBadge("● Check", ColorTextMuted, ColorSurfaceElev)
	if m.width >= 90 && !m.healthChecked {
		healthBadge = RenderBadge("● Đang kiểm tra", ColorTextMuted, ColorSurfaceElev)
	}
	if m.healthChecked {
		if m.healthy {
			if m.width < 90 {
				healthBadge = RenderBadge("● Online", ColorBg, ColorSuccess)
			} else {
				healthBadge = RenderBadge("● API Online", ColorBg, ColorSuccess)
			}
		} else {
			if m.width < 90 {
				healthBadge = RenderBadge("● Offline", ColorBg, ColorDanger)
			} else {
				healthBadge = RenderBadge("● API Offline", ColorBg, ColorDanger)
			}
		}
	}

	var admBadge string
	switch m.adminStatus {
	case adminOK:
		admBadge = RenderBadge("🔒 Admin", ColorSuccess, ColorSurfaceElev)
	case adminUnauthorized:
		if m.width < 90 {
			admBadge = RenderBadge("🔑 401", ColorBg, ColorWarning)
		} else {
			admBadge = RenderBadge("🔑 Token sai (401)", ColorBg, ColorWarning)
		}
	case adminDisabled:
		if m.width < 90 {
			admBadge = RenderBadge("⊘ 503", ColorBg, ColorDanger)
		} else {
			admBadge = RenderBadge("⊘ Admin Disabled 503", ColorBg, ColorDanger)
		}
	default:
		if m.width < 90 {
			admBadge = RenderBadge("🔑 No Token", ColorTextMuted, ColorSurfaceElev)
		} else {
			admBadge = RenderBadge("🔑 Chưa nhập Token", ColorTextMuted, ColorSurfaceElev)
		}
	}

	right := strings.Join(append(bgParts, healthBadge, admBadge), " ")
	left := " " + brand
	rightPadded := right + " "
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(rightPadded)
	if gap < 1 {
		// Drop subtitle / compact right side if still too wide
		return TruncateANSI(left+" "+rightPadded, m.width)
	}
	return left + strings.Repeat(" ", gap) + rightPadded
}

func (m *AppModel) renderTabBar() string {
	type tabDef struct {
		id      TabID
		full    string
		compact string
	}
	defs := make([]tabDef, 0, 4)
	defs = append(defs,
		tabDef{TabDashboard, "[1] Tổng quan", "[1] Tổng quan"},
		tabDef{TabJobs, "[2] Khám phá Job", "[2] Jobs"},
	)
	if m.cvMatchEnabled {
		defs = append(defs, tabDef{TabCVMatch, "[3] Đối chiếu CV", "[3] CV Match"})
	}
	defs = append(defs, tabDef{TabOps, "[4] Vận hành (Ops)", "[4] Ops"})

	compact := m.width < 95
	parts := make([]string, len(defs))
	for i, t := range defs {
		lbl := t.full
		if compact {
			lbl = t.compact
		}
		if t.id == m.activeTab {
			parts[i] = StyleTabActive.Render(lbl)
		} else {
			parts[i] = StyleTabInactive.Render(lbl)
		}
	}
	row := " " + strings.Join(parts, " ")
	modeTag := ""
	switch m.mode {
	case ModeInput:
		if m.width < 88 {
			modeTag = RenderBadge("INPUT", ColorBg, ColorWarning)
		} else {
			modeTag = RenderBadge("INPUT (Esc thoát)", ColorBg, ColorWarning)
		}
	case ModeModal:
		if m.width < 88 {
			modeTag = RenderBadge("MODAL", ColorBg, ColorCyan)
		} else {
			modeTag = RenderBadge("MODAL (Esc đóng)", ColorBg, ColorCyan)
		}
	}
	if modeTag != "" {
		gap := m.width - lipgloss.Width(row) - lipgloss.Width(modeTag) - 1
		if gap < 1 {
			gap = 1
		}
		row = row + strings.Repeat(" ", gap) + modeTag
	}
	return StyleTabBar.Render(row)
}

func (m *AppModel) renderBodyLines(bodyH int) []string {
	cw := m.contentWidth()
	var content string
	switch m.activeTab {
	case TabDashboard:
		content = m.dashboard.view(cw, bodyH)
	case TabJobs:
		content = m.jobs.view(cw, bodyH)
	case TabCVMatch:
		content = m.cvMatch.view(cw, bodyH, m.cvMatching, m.cvElapsedSec)
	case TabOps:
		content = m.ops.view(cw, bodyH, m.adminStatus, m.crawlActive, m.opsAutoPoll, m.client.HasToken())
	}

	rawLines := strings.Split(content, "\n")
	out := make([]string, bodyH)
	for i := 0; i < bodyH; i++ {
		if i < len(rawLines) {
			line := " " + TruncateANSI(strings.ReplaceAll(rawLines[i], "\r", ""), cw)
			out[i] = TruncateANSI(line, m.width)
		} else {
			out[i] = ""
		}
	}
	return out
}

func (m *AppModel) renderToastBar() string {
	if m.toastText == "" {
		return " " + StyleDim.Render("API: "+m.client.BaseURL())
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
	return " " + st.Render(TruncateANSI(prefix+m.toastText, max(10, m.width-2)))
}

func (m *AppModel) renderFooter() string {
	m.syncKeyMapContext()
	m.help.ShowAll = false
	m.help.Width = max(20, m.width-2)
	rendered := m.help.View(m.keys)
	firstLine := strings.Split(rendered, "\n")[0]
	return " " + StyleFooter.Render(firstLine)
}

func (m *AppModel) renderModalOverlay() string {
	cw := m.contentWidth()
	ch := m.contentHeight()
	modalW := min(max(40, m.width-2), max(44, min(cw-4, 96)))
	modalH := min(max(8, m.height-2), max(10, ch))
	innerW := max(20, modalW-6)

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
		boxW := min(72, modalW)
		box := StyleModal.Width(boxW - 2).MaxWidth(boxW).MaxHeight(modalH).Render(TruncateANSI(title, boxW-6) + "\n" + body)
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}

	content := TruncateANSI(title, innerW) + "\n" + strings.Repeat("─", innerW) + "\n" + body
	box := StyleModal.
		Width(modalW - 2).
		MaxWidth(modalW).
		Height(modalH - 2).
		MaxHeight(modalH).
		Render(content)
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
