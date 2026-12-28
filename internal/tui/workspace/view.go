package workspace

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/vishnuprasad2004/argus/internal/tui/layout"
	"github.com/vishnuprasad2004/argus/internal/tui/styles"
)

// RenderView assembles the full screen from a pre-built header.
// Decision: header is passed in so each screen controls its own source info
// without Core needing to know about Docker/process/file.
func (c *Core) RenderView(header string) string {
	if c.Width == 0 || c.LogViewer == nil {
		return "\n  " + styles.Muted.Render("initializing...")
	}

	thinkingStr := c.Thinking.View()
	queryStr := "\n" + c.QueryBar.View() + "\n"
	footer := c.renderFooter()

	insightsPadding := lipgloss.NewStyle().PaddingLeft(1)

	// insights content — constrained to contentWidth
	var insightsContent string

	metricsStr := ""
	if c.ShowMetrics {
		metricsStr = c.MetricsPanel.View() + "\n"
	}

	if len(c.AnswerContent) == 0 {
		insightsContent = metricsStr + "  " + insightsPadding.Render(styles.Muted.Render("Ask a question below..."))
	} else {
		insightsContent = metricsStr + insightsPadding.Render(c.AnswerVP.View())
	}
	if thinkingStr != "" {
		lines := strings.Split(thinkingStr, "\n")
		insightsContent += "\n" + strings.Join(lines[max(0, len(lines)-c.thinkingRows()):], "\n")
	}

	var b strings.Builder
	b.WriteString(header)

	if c.Dims.IsWide() {
		left := RenderPane(c.LogViewer.View(), c.Dims.LogPaneWidth, c.Dims.LogPaneHeight+1, c.FocusedPanel == 0)
		right := RenderPane(insightsContent, c.Dims.InsightsPaneWidth, c.Dims.InsightsPaneHeight+1, c.FocusedPanel == 1)
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right))
		b.WriteString("\n")
	} else {
		b.WriteString(layout.TabBar(c.Dims.PaneWidth, c.FocusedPanel))
		b.WriteString("\n")
		content := insightsContent
		if c.FocusedPanel == 0 {
			content = c.LogViewer.View()
		}
		b.WriteString(RenderPane(content, c.Dims.PaneWidth, c.Dims.PaneHeight+1, true))
		b.WriteString("\n")
	}

	b.WriteString(queryStr)
	b.WriteString(footer)
	return b.String()
}

// RenderPane reserves the same space for focused and unfocused panes.
func RenderPane(content string, width, height int, focused bool) string {
	if width < 3 {
		return content
	}
	color := styles.ColorSubtle
	if focused {
		color = styles.ColorPrimary
	}
	lines := strings.Split(content, "\n")
	lines = lines[:min(len(lines), height)]
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width-2, "…")
	}
	return lipgloss.NewStyle().Width(width - 2).Height(height).
		Border(lipgloss.RoundedBorder()).BorderForeground(color).
		Render(strings.Join(lines, "\n"))
}

func (c *Core) renderFooter() string {
	focused := map[int]string{0: "logs", 1: "answers"}[c.FocusedPanel]

	shortcuts := []struct{ key, desc string }{
		{"↑↓", "scroll"},
		{"ctrl+c", "cancel AI"},
		{"ctrl+f", "follow"},
		{"tab", "switch panel"},
		{"esc", "back"},
		{"/stats", "counts"},
		{"/clear", "clear"},
		{"/quit", "quit"},
	}

	var keys, descs strings.Builder
	for i, s := range shortcuts {
		keys.WriteString(styles.Brand.Render(s.key))
		descs.WriteString(styles.Muted.Render(s.desc))
		if i < len(shortcuts)-1 {
			keys.WriteString(styles.Muted.Render("  ·  "))
			descs.WriteString(styles.Muted.Render("  ·  "))
		}
	}

	return styles.HRuleStr(c.Width) + "\n" +
		"  " + keys.String() + "\n" +
		"  " + descs.String() + "\n" +
		"  " + styles.Muted.Render("panel: "+focused) + "\n"
}
