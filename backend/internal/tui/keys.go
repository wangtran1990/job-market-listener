package tui

import "github.com/charmbracelet/bubbles/key"

// KeyMap defines all global and per-tab keybindings and implements help.KeyMap.
type KeyMap struct {
	// Active state used to tailor ShortHelp().
	ActiveTab TabID
	Mode      InputMode
	Modal     ModalKind

	// Global bindings
	Tab1    key.Binding
	Tab2    key.Binding
	Tab3    key.Binding
	Tab4    key.Binding
	NextTab key.Binding
	PrevTab key.Binding
	Refresh key.Binding
	Help    key.Binding
	Quit    key.Binding
	ForceQ  key.Binding
	Esc     key.Binding

	// Navigation
	Up       key.Binding
	Down     key.Binding
	Left     key.Binding
	Right    key.Binding
	Enter    key.Binding
	PageNext key.Binding
	PagePrev key.Binding

	// Tab 1: Dashboard
	PeriodW key.Binding
	PeriodM key.Binding
	PeriodY key.Binding
	ToggleV key.Binding
	SortS   key.Binding

	// Tab 2: Jobs
	Search     key.Binding
	ToggleFilt key.Binding
	CycleSort  key.Binding
	ClearFilt  key.Binding
	OpenLink   key.Binding
	CopyLink   key.Binding

	// Tab 3: CV Match
	EditCVPath key.Binding
	OpenPicker key.Binding
	CycleQuick key.Binding
	RunMatch   key.Binding

	// Tab 4: Ops
	SetToken    key.Binding
	ToggleSrc   key.Binding
	CrawlOne    key.Binding
	CrawlAll    key.Binding
	RetryDead   key.Binding
	ToggleUsage key.Binding
	TogglePoll  key.Binding
}

// DefaultKeyMap returns the canonical JML TUI keybindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Tab1:    key.NewBinding(key.WithKeys("1"), key.WithHelp("1", "Tổng quan")),
		Tab2:    key.NewBinding(key.WithKeys("2"), key.WithHelp("2", "Khám phá Job")),
		Tab3:    key.NewBinding(key.WithKeys("3"), key.WithHelp("3", "Đối chiếu CV")),
		Tab4:    key.NewBinding(key.WithKeys("4"), key.WithHelp("4", "Vận hành")),
		NextTab: key.NewBinding(key.WithKeys("]"), key.WithHelp("]", "Tab sau")),
		PrevTab: key.NewBinding(key.WithKeys("["), key.WithHelp("[", "Tab trước")),
		Refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "Làm mới")),
		Help:    key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "Trợ giúp")),
		Quit:    key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "Thoát")),
		ForceQ:  key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("Ctrl+C", "Thoát ngay")),
		Esc:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("Esc", "Đóng / Thoát nhập")),

		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "Lên")),
		Down:     key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "Xuống")),
		Left:     key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←", "Trái")),
		Right:    key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("→", "Phải")),
		Enter:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("Enter", "Chọn / Chi tiết")),
		PageNext: key.NewBinding(key.WithKeys("n", "pgdown"), key.WithHelp("n/PgDn", "Trang sau")),
		PagePrev: key.NewBinding(key.WithKeys("p", "pgup"), key.WithHelp("p/PgUp", "Trang trước")),

		PeriodW: key.NewBinding(key.WithKeys("w"), key.WithHelp("w/m/y", "Tuần/Tháng/Năm")),
		PeriodM: key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "Tháng")),
		PeriodY: key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "Năm")),
		ToggleV: key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "Đổi Job/Lương")),
		SortS:   key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "Đổi xếp hạng skill")),

		Search:     key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "Tìm kiếm")),
		ToggleFilt: key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "Bộ lọc")),
		CycleSort:  key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "Sắp xếp")),
		ClearFilt:  key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "Xóa lọc")),
		OpenLink:   key.NewBinding(key.WithKeys("x"), key.WithHelp("x/1-9", "Mở link gốc")),
		CopyLink:   key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "Chép/Xem URL")),

		EditCVPath: key.NewBinding(key.WithKeys("e", "/"), key.WithHelp("e", "Nhập đường dẫn CV")),
		OpenPicker: key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("Ctrl+O", "Chọn file CV")),
		CycleQuick: key.NewBinding(key.WithKeys("g"), key.WithHelp("g", "Gợi ý CV nhanh")),
		RunMatch:   key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("Ctrl+R", "Đối chiếu CV")),

		SetToken:    key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "Nhập Token")),
		ToggleSrc:   key.NewBinding(key.WithKeys(" "), key.WithHelp("Space", "Bật/Tắt nguồn")),
		CrawlOne:    key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "Crawl nguồn chọn")),
		CrawlAll:    key.NewBinding(key.WithKeys("C"), key.WithHelp("C", "Crawl tất cả")),
		RetryDead:   key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "Retry dead")),
		ToggleUsage: key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "Runs / LLM Usage")),
		TogglePoll:  key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "Auto-poll 3s")),
	}
}

// ShortHelp implements help.KeyMap dynamically based on current tab and input mode.
func (k KeyMap) ShortHelp() []key.Binding {
	if k.Mode == ModeInput {
		return []key.Binding{k.Enter, k.Esc, k.ForceQ}
	}
	if k.Mode == ModeModal {
		if k.Modal == ModalJobDetail {
			return []key.Binding{k.Up, k.Down, k.OpenLink, k.CopyLink, k.Esc}
		}
		if k.Modal == ModalConfirmCrawlAll {
			return []key.Binding{
				key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "Xác nhận Crawl")),
				key.NewBinding(key.WithKeys("n", "esc"), key.WithHelp("n/Esc", "Hủy")),
			}
		}
		return []key.Binding{k.Up, k.Down, k.Esc}
	}

	switch k.ActiveTab {
	case TabDashboard:
		return []key.Binding{k.PeriodW, k.ToggleV, k.SortS, k.Up, k.Enter, k.Refresh, k.Help, k.Quit}
	case TabJobs:
		return []key.Binding{k.Search, k.ToggleFilt, k.CycleSort, k.ClearFilt, k.PageNext, k.Enter, k.Help, k.Quit}
	case TabCVMatch:
		return []key.Binding{k.EditCVPath, k.OpenPicker, k.CycleQuick, k.ToggleFilt, k.RunMatch, k.OpenLink, k.Help, k.Quit}
	case TabOps:
		return []key.Binding{k.SetToken, k.ToggleSrc, k.CrawlOne, k.CrawlAll, k.RetryDead, k.ToggleUsage, k.TogglePoll, k.Help}
	default:
		return []key.Binding{k.Tab1, k.Tab2, k.Tab3, k.Tab4, k.Refresh, k.Help, k.Quit}
	}
}

// FullHelp implements help.KeyMap for the Help Overlay Modal (`?`).
func (k KeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Tab1, k.Tab2, k.Tab3, k.Tab4, k.NextTab, k.PrevTab, k.Refresh, k.Help, k.Quit, k.ForceQ},
		{k.PeriodW, k.ToggleV, k.SortS, k.Search, k.ToggleFilt, k.CycleSort, k.ClearFilt, k.PageNext, k.PagePrev},
		{k.EditCVPath, k.OpenPicker, k.CycleQuick, k.RunMatch, k.OpenLink, k.CopyLink},
		{k.SetToken, k.ToggleSrc, k.CrawlOne, k.CrawlAll, k.RetryDead, k.ToggleUsage, k.TogglePoll},
	}
}
