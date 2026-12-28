package screens

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type selectorColumn struct {
	label string
	width int
}

func fitSelectorColumns(columns []selectorColumn, width int) []selectorColumn {
	// Keep the resource name and status on narrow terminals.
	if width >= 24 {
		columns[1].width = min(columns[1].width, (width-4)/2)
		columns[0].width = min(columns[0].width, width-4-columns[1].width)
	}
	remaining := max(1, width-2)
	count := 1
	remaining -= columns[0].width
	for count < len(columns) && remaining >= columns[count].width+2 {
		remaining -= columns[count].width + 2
		count++
	}
	columns = columns[:count]
	if columns[count-1].label == "Image" {
		// Images often need more space than container names.
		columns[count-1].width += remaining / 2
		remaining -= remaining / 2
	}
	columns[0].width += remaining
	return columns
}

func renderSelectorRow(columns []selectorColumn, cells []string, prefix, dot string) string {
	var row strings.Builder
	row.WriteString(prefix)
	for i, column := range columns {
		value := column.label
		if cells != nil {
			value = strings.Join(strings.Fields(ansi.Strip(cells[i])), " ")
			if value == "" {
				value = "—"
			}
		}
		if i == 1 && dot != "" && column.width >= 3 {
			value = strings.TrimSpace(dot) + " " + ansi.Truncate(value, column.width-2, "…")
		} else {
			value = ansi.Truncate(value, column.width, "…")
		}
		row.WriteString(value)
		row.WriteString(strings.Repeat(" ", column.width-ansi.StringWidth(value)))
		if i+1 < len(columns) {
			row.WriteString("  ")
		}
	}
	return row.String()
}
