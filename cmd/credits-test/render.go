package main

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

var (
	accentColor = lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C4B5FD"}
	cyanColor   = lipgloss.AdaptiveColor{Light: "#0E7490", Dark: "#67E8F9"}
	greenColor  = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"}
	yellowColor = lipgloss.AdaptiveColor{Light: "#A16207", Dark: "#FDE047"}
	redColor    = lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#FCA5A5"}
	textColor   = lipgloss.AdaptiveColor{Light: "#1F2937", Dark: "#E5E7EB"}
	mutedColor  = lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"}
	borderColor = lipgloss.AdaptiveColor{Light: "#D1D5DB", Dark: "#4B5563"}
)

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	labelStyle  = lipgloss.NewStyle().Bold(true).Foreground(mutedColor)
	valueStyle  = lipgloss.NewStyle().Foreground(textColor)
	mutedStyle  = lipgloss.NewStyle().Foreground(mutedColor)
	accentStyle = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	greenStyle  = lipgloss.NewStyle().Bold(true).Foreground(greenColor)
	yellowStyle = lipgloss.NewStyle().Bold(true).Foreground(yellowColor)
	redStyle    = lipgloss.NewStyle().Bold(true).Foreground(redColor)
	cyanStyle   = lipgloss.NewStyle().Bold(true).Foreground(cyanColor)
)

func renderHeader(m uiModel, width int) string {
	line1 := titleStyle.Render("◆ go-usdt-monitor") + "  " + accentStyle.Render("CREDITS LAB")
	names := strings.Join(m.chainNames, " · ")
	if names == "" {
		names = fmt.Sprintf("%d chains", len(m.chainNames))
	}
	line2Text := fmt.Sprintf("%s · poll %s · refresh %s · ts %s · log %s",
		names, m.poll, m.refresh, m.timestamp, levelLabel(m.logLevel))
	line2 := mutedStyle.Render(truncatePlain(line2Text, maxInt(20, width-8)))
	content := line1 + "\n" + line2
	return panelStyle(width).BorderForeground(accentColor).Render(content)
}

func renderMain(m uiModel, width int) string {
	if width < 96 {
		return lipgloss.JoinVertical(lipgloss.Left,
			renderBucketPanel(m, width),
			renderMetricsPanel(m, width),
		)
	}
	leftWidth := 42
	rightWidth := width - leftWidth - 3
	return lipgloss.JoinHorizontal(lipgloss.Top,
		renderBucketPanel(m, leftWidth),
		" ",
		renderMetricsPanel(m, rightWidth),
	)
}

func renderBucketPanel(m uiModel, width int) string {
	stats := m.primaryStats()
	available := stats.AvailableCredits
	limit := stats.WindowLimit
	used := stats.WindowCredits
	if limit == 0 {
		body := mutedStyle.Render("No credit limiter configured.")
		return panelStyle(width).BorderForeground(borderColor).Render(labelStyle.Render("TOKEN BUCKET") + "\n" + body)
	}

	ratio := float64(available) / float64(limit)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	rows := 5
	inner := minInt(28, width-8)
	if inner < 12 {
		inner = 12
	}
	filled := int(math.Round(ratio * float64(rows)))

	fillStyle := greenStyle
	switch {
	case ratio < 0.25:
		fillStyle = redStyle
	case ratio < 0.55:
		fillStyle = yellowStyle
	}
	emptyStyle := lipgloss.NewStyle().Foreground(borderColor)

	lines := make([]string, 0, rows+5)
	lines = append(lines, mutedStyle.Render("╭"+strings.Repeat("─", inner)+"╮"))
	for row := 0; row < rows; row++ {
		fromBottom := rows - row
		if fromBottom <= filled {
			lines = append(lines, mutedStyle.Render("│")+fillStyle.Render(strings.Repeat("█", inner))+mutedStyle.Render("│"))
		} else {
			lines = append(lines, mutedStyle.Render("│")+emptyStyle.Render(strings.Repeat("░", inner))+mutedStyle.Render("│"))
		}
	}
	lines = append(lines,
		mutedStyle.Render("╰"+strings.Repeat("─", inner/2)+"┬"+strings.Repeat("─", inner-inner/2-1)+"╯"),
		mutedStyle.Render(strings.Repeat(" ", inner/2)+"╱"),
		mutedStyle.Render(strings.Repeat(" ", inner/2)+"╱"),
	)
	bucket := strings.Join(lines, "\n")

	availableLine := fmt.Sprintf("%s  %s / %s credits", labelStyle.Render("AVAILABLE"), cyanStyle.Render(formatInt(int64(available))), valueStyle.Render(formatInt(int64(limit))))
	usedLine := mutedStyle.Render(fmt.Sprintf("in use %s · refill window %s", formatInt(int64(used)), m.window))
	legend := mutedStyle.Render("█ available   ░ consumed")
	body := labelStyle.Render("TOKEN BUCKET") + "\n" + bucket + "\n" + legend + "\n" + availableLine + "\n" + usedLine
	return panelStyle(width).BorderForeground(accentColor).Render(body)
}

func renderMetricsPanel(m uiModel, width int) string {
	stats := m.primaryStats()
	percentUsed := 0
	if stats.WindowLimit > 0 {
		percentUsed = int(math.Round(100 * float64(stats.WindowCredits) / float64(stats.WindowLimit)))
	}

	config := fmt.Sprintf("%s %s   %s %s   %s %s",
		labelStyle.Render("LIMIT"), valueStyle.Render(fmt.Sprintf("%s/s", formatInt(int64(stats.CreditsPerSecond)))),
		labelStyle.Render("SAFETY"), valueStyle.Render(fmt.Sprintf("%.0f%%", stats.CreditSafetyFactor*100)),
		labelStyle.Render("EFFECTIVE"), accentStyle.Render(fmt.Sprintf("%s/s", formatInt(int64(stats.EffectiveCreditsPerSecond)))),
	)
	usage := fmt.Sprintf("%s  %s / %s  (%d%%)",
		labelStyle.Render("WINDOW USED"),
		redOrGreen(float64(stats.WindowCredits)/maxFloat(1, float64(stats.WindowLimit)), fmt.Sprintf("%s", formatInt(int64(stats.WindowCredits)))),
		valueStyle.Render(formatInt(int64(stats.WindowLimit))),
		percentUsed,
	)
	barWidth := maxInt(10, width-6)
	usageBar := renderUsageBar(stats.WindowCredits, stats.WindowLimit, barWidth)

	col1 := strings.Join([]string{
		fmt.Sprintf("%s %s", labelStyle.Render("REQUESTS"), valueStyle.Render(formatInt(stats.TotalRequests))),
		fmt.Sprintf("%s %s", labelStyle.Render("WAITS"), valueStyle.Render(formatInt(stats.Waits))),
		fmt.Sprintf("%s %s", labelStyle.Render("TOTAL CREDITS"), valueStyle.Render(formatInt(stats.TotalCredits))),
	}, "\n")
	col2 := strings.Join([]string{
		fmt.Sprintf("%s %s", labelStyle.Render("TRANSFERS"), greenStyle.Render(formatInt(m.transfers.Load()))),
		fmt.Sprintf("%s %s", labelStyle.Render("429s"), rateLimitCountStyle(stats.RateLimitEvents)),
		fmt.Sprintf("%s %s", labelStyle.Render("LAST WAIT"), valueStyle.Render(stats.LastWait.String())),
	}, "\n")

	breakdown := fmt.Sprintf("%s %s\n%s %s\n%s %s",
		labelStyle.Render("BY CHAIN"), valueStyle.Render(formatChainMap(stats.WindowByChain)),
		labelStyle.Render("BY METHOD"), valueStyle.Render(formatMethodMap(stats.WindowByMethod)),
		labelStyle.Render("BY CALLS"), valueStyle.Render(formatMethodCallMap(stats.WindowCallsByMethod)),
	)
	if len(stats.WindowByMethod) == 0 {
		breakdown = labelStyle.Render("No credits consumed in the current window.")
	}

	body := config + "\n" + usage + "\n" + usageBar + "\n\n" +
		lipgloss.JoinHorizontal(lipgloss.Top, col1, "    ", col2) + "\n\n" + breakdown

	if stats.RateLimitEvents > 0 {
		body += "\n\n" + renderRateLimitAlert(stats, width)
	}
	return panelStyle(width).BorderForeground(borderColor).Render(labelStyle.Render("CREDIT METER") + "\n" + body)
}

func renderRateLimitAlert(stats rpc.Stats, width int) string {
	head := fmt.Sprintf("%s  %s  chain %d · %s",
		redStyle.Render("⚠ 429"),
		valueStyle.Render(plural(stats.RateLimitEvents, "response")),
		stats.LastRateLimitChainID,
		stats.LastRateLimitMethod,
	)
	when := mutedStyle.Render(fmt.Sprintf("last %s · local window %d/%d",
		stats.LastRateLimitAt.Format("15:04:05"),
		stats.LastRateLimitWindowCredits,
		stats.LastRateLimitWindowLimit,
	))
	diagnosis := redStyle.Render(wrapPlain(rateLimitDiagnosis(stats), maxInt(20, width-8)))
	return head + "\n" + when + "\n" + diagnosis
}

func renderLogPanel(m uiModel, width, height int) string {
	n := 5
	switch {
	case height >= 38:
		n = 10
	case height >= 32:
		n = 7
	case height < 24:
		n = 3
	}

	visible := n
	if len(m.logs) < visible {
		visible = len(m.logs)
	}
	title := fmt.Sprintf("%s  %s", labelStyle.Render("LIVE LOG"), mutedStyle.Render(fmt.Sprintf("last %d", visible)))
	if len(m.logs) == 0 {
		return panelStyle(width).BorderForeground(borderColor).Render(title + "\n" + mutedStyle.Render("waiting for SDK diagnostics..."))
	}
	start := len(m.logs) - n
	if start < 0 {
		start = 0
	}
	lines := make([]string, 0, n)
	for _, entry := range m.logs[start:] {
		lines = append(lines, renderLogLine(entry, width-4))
	}
	return panelStyle(width).BorderForeground(borderColor).Render(title + "\n" + strings.Join(lines, "\n"))
}

func renderLogLine(entry logEntry, width int) string {
	level := levelLabel(entry.Level)
	levelText := level
	switch {
	case entry.Level >= slog.LevelError:
		levelText = redStyle.Render(level)
	case entry.Level >= slog.LevelWarn:
		levelText = yellowStyle.Render(level)
	case entry.Level >= slog.LevelInfo:
		levelText = cyanStyle.Render(level)
	default:
		levelText = mutedStyle.Render(level)
	}
	prefix := mutedStyle.Render(entry.At.Format("15:04:05")) + " " + levelText + " "
	textWidth := width - lipgloss.Width(prefix)
	if textWidth < 10 {
		textWidth = 10
	}
	text := entry.Message
	if entry.Fields != "" {
		text += "  " + entry.Fields
	}
	return prefix + mutedStyle.Render(truncatePlain(text, textWidth))
}

func renderFooter(m uiModel, width int) string {
	left := mutedStyle.Render("q quit · r refresh · window " + m.refresh.String())
	right := mutedStyle.Render(fmt.Sprintf("credits/s %d → %d effective", m.primaryStats().CreditsPerSecond, int64(m.primaryStats().EffectiveCreditsPerSecond)))
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m uiModel) View() string {
	width := m.width
	if width <= 0 {
		width = 110
	}
	width = maxInt(58, minInt(width, 128))
	height := m.height
	if height <= 0 {
		height = 32
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		renderHeader(m, width),
		renderMain(m, width),
		renderLogPanel(m, width, height),
		renderFooter(m, width),
	)
}

func (m uiModel) primaryStats() rpc.Stats {
	if stats, ok := m.stats["infura"]; ok {
		return stats
	}
	keys := make([]string, 0, len(m.stats))
	for key := range m.stats {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return m.stats[keys[0]]
	}
	return rpc.Stats{}
}

func panelStyle(width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Padding(0, 1).
		Width(maxInt(20, width-4))
}

func renderUsageBar(used, limit, width int) string {
	if width < 4 {
		width = 4
	}
	ratio := 0.0
	if limit > 0 {
		ratio = float64(used) / float64(limit)
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(math.Round(ratio * float64(width)))
	if filled > width {
		filled = width
	}
	fill := greenStyle
	switch {
	case ratio >= 0.9:
		fill = redStyle
	case ratio >= 0.7:
		fill = yellowStyle
	}
	empty := lipgloss.NewStyle().Foreground(borderColor)
	return fill.Render(strings.Repeat("█", filled)) + empty.Render(strings.Repeat("░", width-filled))
}

func rateLimitCountStyle(count int64) string {
	if count > 0 {
		return redStyle.Render(formatInt(count))
	}
	return greenStyle.Render("0")
}

func redOrGreen(ratio float64, text string) string {
	if ratio >= 0.9 {
		return redStyle.Render(text)
	}
	if ratio >= 0.7 {
		return yellowStyle.Render(text)
	}
	return greenStyle.Render(text)
}

func rateLimitDiagnosis(stats rpc.Stats) string {
	if stats.LastRateLimitWindowLimit == 0 {
		return "No local credit snapshot. Check whether the API key is used by another process or has a Dashboard per-second limit."
	}
	percent := 100 * float64(stats.LastRateLimitWindowCredits) / float64(stats.LastRateLimitWindowLimit)
	switch {
	case percent >= 100:
		return "Local window was saturated at 429 time. Check whether the real plan/key limit is below the configured rate, or another process shares the key."
	case percent >= 80:
		return "Local window was near its configured limit. Lower -credits or -safety, or check for a shared key."
	default:
		return "Local window was below the configured budget. 429 likely comes from another process using the same key, a Dashboard per-second limit, or a lower plan quota."
	}
}

func formatChainMap(values map[uint64]int) string {
	keys := make([]uint64, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%d=%s", key, formatInt(int64(values[key]))))
	}
	return strings.Join(parts, "  ")
}

func formatMethodMap(values map[string]int) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", key, formatInt(int64(values[key]))))
	}
	return strings.Join(parts, "  ")
}

func formatMethodCallMap(values map[string]int) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, values[key]))
	}
	return strings.Join(parts, "  ")
}

func formatInt(value int64) string {
	negative := value < 0
	if negative {
		value = -value
	}
	digits := strconv.FormatInt(value, 10)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	if negative {
		return "-" + digits
	}
	return digits
}

func truncatePlain(value string, width int) string {
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width <= 1 {
		return string(runes[:width])
	}
	return string(runes[:width-1]) + "…"
}

func wrapPlain(value string, width int) string {
	if width <= 20 {
		return truncatePlain(value, width)
	}
	words := strings.Fields(value)
	if len(words) == 0 {
		return ""
	}
	var lines []string
	line := words[0]
	for _, word := range words[1:] {
		if len([]rune(line))+1+len([]rune(word)) > width {
			lines = append(lines, line)
			line = word
			continue
		}
		line += " " + word
	}
	lines = append(lines, line)
	return strings.Join(lines, "\n  ")
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func plural(count int64, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%s %ss", formatInt(count), noun)
}
