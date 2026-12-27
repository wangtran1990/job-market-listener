package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Palette synchronized 1:1 with the Web Dashboard theme.
var (
	ColorPrimary     = lipgloss.Color("#8b5cf6")
	ColorCyan        = lipgloss.Color("#22d3ee")
	ColorSuccess     = lipgloss.Color("#34d399")
	ColorWarning     = lipgloss.Color("#fbbf24")
	ColorDanger      = lipgloss.Color("#f87171")
	ColorBg          = lipgloss.Color("#0b1020")
	ColorSurface     = lipgloss.Color("#131a2b")
	ColorSurfaceElev = lipgloss.Color("#1c2740")
	ColorBorder      = lipgloss.Color("#27324a")
	ColorText        = lipgloss.Color("#e8eaf2")
	ColorTextMuted   = lipgloss.Color("#94a3b8")
	ColorTextDim     = lipgloss.Color("#64748b")
)

var sparkBlocks = []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// Shared lipgloss styles. Cards and chrome omit Background colors to stay
// transparent and prevent ragged background artifacts after inner SGR resets.
var (
	StyleHeader = lipgloss.NewStyle().
			Foreground(ColorText).
			Padding(0, 1)

	StyleBrand = lipgloss.NewStyle().
			Foreground(ColorPrimary).
			Bold(true)

	StyleTabActive = lipgloss.NewStyle().
			Background(ColorPrimary).
			Foreground(ColorText).
			Bold(true).
			Padding(0, 1)

	StyleTabInactive = lipgloss.NewStyle().
				Background(ColorSurfaceElev).
				Foreground(ColorTextMuted).
				Padding(0, 1)

	StyleTabBar = lipgloss.NewStyle().
			Foreground(ColorText)

	StyleCard = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorder).
			Padding(0, 1)

	StyleCardActive = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorPrimary).
			Padding(0, 1)

	StyleModal = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorPrimary).
			Padding(1, 2)

	StyleTitle = lipgloss.NewStyle().
			Foreground(ColorText).
			Bold(true)

	StyleSubtitle = lipgloss.NewStyle().
			Foreground(ColorCyan).
			Bold(true)

	StyleMuted = lipgloss.NewStyle().
			Foreground(ColorTextMuted)

	StyleDim = lipgloss.NewStyle().
			Foreground(ColorTextDim)

	StyleSuccess = lipgloss.NewStyle().
			Foreground(ColorSuccess).
			Bold(true)

	StyleWarning = lipgloss.NewStyle().
			Foreground(ColorWarning).
			Bold(true)

	StyleDanger = lipgloss.NewStyle().
			Foreground(ColorDanger).
			Bold(true)

	StyleFooter = lipgloss.NewStyle().
			Foreground(ColorTextMuted)
)

// RenderBadge renders a compact pill badge.
func RenderBadge(text string, fg, bg lipgloss.Color) string {
	return lipgloss.NewStyle().
		Foreground(fg).
		Background(bg).
		Bold(true).
		Padding(0, 1).
		Render(text)
}

// TruncateANSI trims a single-line string to at most maxCols display columns
// while preserving ANSI CSI/SGR sequences, accounting for wide graphemes, and
// ensuring any active ANSI styling is cleanly terminated with \x1b[0m.
func TruncateANSI(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxCols {
		return s
	}
	cut := ansi.Truncate(s, maxCols, "…")
	if strings.Contains(cut, "\x1b[") && !strings.HasSuffix(cut, "\x1b[0m") {
		cut += "\x1b[0m"
	}
	return cut
}

// PadRightANSI truncates s to targetW display columns if needed and pads with
// spaces on the right to reach exact targetW columns.
func PadRightANSI(s string, targetW int) string {
	if targetW <= 0 {
		return ""
	}
	t := TruncateANSI(s, targetW)
	w := lipgloss.Width(t)
	if w < targetW {
		return t + strings.Repeat(" ", targetW-w)
	}
	return t
}

// RenderCard renders a bordered card whose outer dimensions are strictly
// <= outerW columns wide and <= outerH lines tall.
func RenderCard(title string, bodyLines []string, outerW, outerH int, active bool) string {
	if outerW < 4 {
		outerW = 4
	}
	if outerH < 3 {
		outerH = 3
	}
	innerW := max(1, outerW-4)
	innerH := max(1, outerH-2)

	lines := make([]string, 0, innerH)
	if title != "" {
		cleanTitle := strings.ReplaceAll(strings.ReplaceAll(title, "\r", ""), "\n", " ")
		lines = append(lines, TruncateANSI(cleanTitle, innerW))
	}
	for _, raw := range bodyLines {
		clean := strings.ReplaceAll(raw, "\r", "")
		for _, part := range strings.Split(clean, "\n") {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, TruncateANSI(part, innerW))
		}
		if len(lines) >= innerH {
			break
		}
	}
	for len(lines) < innerH {
		lines = append(lines, "")
	}

	style := StyleCard
	if active {
		style = StyleCardActive
	}
	return style.
		Width(outerW - 2).
		MaxWidth(outerW).
		Height(innerH).
		MaxHeight(outerH).
		Render(strings.Join(lines, "\n"))
}

// RenderSparkline renders a Unicode sparkline (▁▂▃▄▅▆▇█) up to `width` columns.
func RenderSparkline(values []float64, width int) string {
	if len(values) == 0 || width <= 0 {
		return ""
	}
	pts := values
	if len(pts) > width {
		pts = pts[len(pts)-width:]
	}
	minV, maxV := pts[0], pts[0]
	for _, v := range pts[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := maxV - minV
	var sb strings.Builder
	sb.Grow(len(pts) * 3)
	for _, v := range pts {
		idx := 0
		if span > 0 {
			norm := (v - minV) / span
			idx = int(math.Round(norm * float64(len(sparkBlocks)-1)))
			if idx < 0 {
				idx = 0
			} else if idx >= len(sparkBlocks) {
				idx = len(sparkBlocks) - 1
			}
		} else if maxV > 0 {
			idx = len(sparkBlocks) / 2
		}
		sb.WriteRune(sparkBlocks[idx])
	}
	return lipgloss.NewStyle().Foreground(ColorCyan).Render(sb.String())
}

// RenderHBar renders a colored Unicode horizontal bar of the specified total width.
func RenderHBar(value, maxVal float64, width int, color lipgloss.Color) string {
	if width <= 0 {
		return ""
	}
	ratio := 0.0
	if maxVal > 0 && value > 0 {
		ratio = value / maxVal
		if ratio > 1 {
			ratio = 1
		}
	}
	filled := int(math.Round(ratio * float64(width)))
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	empty := width - filled
	bar := lipgloss.NewStyle().Foreground(color).Render(strings.Repeat("█", filled))
	if empty > 0 {
		bar += lipgloss.NewStyle().Foreground(ColorBorder).Render(strings.Repeat("░", empty))
	}
	return bar
}

// RenderScoreBar renders a 0..100% match score bar with semantic color.
func RenderScoreBar(score int, width int) string {
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	col := ColorDanger
	switch {
	case score >= 75:
		col = ColorSuccess
	case score >= 50:
		col = ColorCyan
	case score >= 30:
		col = ColorWarning
	}
	bar := RenderHBar(float64(score), 100, width, col)
	pct := lipgloss.NewStyle().Foreground(col).Bold(true).Render(fmt.Sprintf("%3d%%", score))
	if bar == "" {
		return pct
	}
	return bar + " " + pct
}

// FormatVND formats a VND salary value concisely (e.g. 35M, 35.5M, 950K).
func FormatVND(amount int64) string {
	if amount <= 0 {
		return "0"
	}
	if amount >= 1_000_000 {
		m := float64(amount) / 1_000_000.0
		if math.Abs(m-math.Round(m)) < 0.05 {
			return fmt.Sprintf("%.0fM", math.Round(m))
		}
		return fmt.Sprintf("%.1fM", m)
	}
	if amount >= 1_000 {
		return fmt.Sprintf("%.0fK", float64(amount)/1_000.0)
	}
	return strconv.FormatInt(amount, 10)
}

// FormatSalaryRange formats normalized VND min/max and negotiable flag.
func FormatSalaryRange(minVND, maxVND *int64, negotiable bool) string {
	hasMin := minVND != nil && *minVND > 0
	hasMax := maxVND != nil && *maxVND > 0
	switch {
	case hasMin && hasMax:
		if *minVND == *maxVND {
			return FormatVND(*minVND)
		}
		return FormatVND(*minVND) + " – " + FormatVND(*maxVND)
	case hasMin:
		return "Từ " + FormatVND(*minVND)
	case hasMax:
		return "Đến " + FormatVND(*maxVND)
	case negotiable:
		return "Thương lượng"
	default:
		return "Thương lượng"
	}
}

// ShortSource abbreviates source slugs compactly for table columns.
func ShortSource(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "vietnamworks":
		return "vnw"
	case "topdev":
		return "tdev"
	case "itviec":
		return "itv"
	case "greenhouse":
		return "gh"
	case "smartrecruiters":
		return "sr"
	case "ashby":
		return "ashby"
	default:
		return TruncateANSI(src, 6)
	}
}

// ShortSources joins abbreviated source names.
func ShortSources(sources []string) string {
	if len(sources) == 0 {
		return "-"
	}
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = ShortSource(s)
	}
	return strings.Join(out, ",")
}

// WrapText wraps text cleanly to the given display column width using lipgloss.Width.
func WrapText(s string, width int) string {
	if width <= 4 {
		return s
	}
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := ""
		for _, w := range words {
			if lipgloss.Width(w) > width {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				chunks := breakLongWord(w, width)
				out = append(out, chunks[:len(chunks)-1]...)
				line = chunks[len(chunks)-1]
				continue
			}
			if line == "" {
				line = w
				continue
			}
			if lipgloss.Width(line)+1+lipgloss.Width(w) <= width {
				line += " " + w
			} else {
				out = append(out, line)
				line = w
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func breakLongWord(word string, width int) []string {
	if width <= 0 || lipgloss.Width(word) <= width {
		return []string{word}
	}
	var chunks []string
	var cur strings.Builder
	curW := 0
	for _, r := range word {
		rs := string(r)
		rw := lipgloss.Width(rs)
		if curW > 0 && curW+rw > width {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	if len(chunks) == 0 {
		return []string{""}
	}
	return chunks
}

// ParseSalaryShortcut parses shortcuts like "25m", "25.5M", "500k", or "25000000" into VND.
func ParseSalaryShortcut(raw string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, true
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "_", "")
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "tr"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "tr")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return int64(math.Round(v * mult)), true
}

func derefStr(p *string, fallback string) string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return fallback
	}
	return *p
}

func formatDeltaPct(pct *float64) string {
	if pct == nil {
		return StyleMuted.Render("–")
	}
	v := *pct
	switch {
	case v > 0.05:
		return StyleSuccess.Render(fmt.Sprintf("▲ +%.1f%%", v))
	case v < -0.05:
		return StyleDanger.Render(fmt.Sprintf("▼ %.1f%%", v))
	default:
		return StyleMuted.Render("● 0.0%")
	}
}
