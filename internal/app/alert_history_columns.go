package app

import (
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"promtui/internal/config"
	"promtui/internal/ui"
)

func historyColumnTitle(column config.Column) string {
	if column.Title != "" {
		return ui.Plain(column.Title)
	}
	switch column.Field {
	case "start":
		return "Start"
	case "end":
		return "Ended"
	case "occurrences":
		return "Occ"
	}
	return columnTitle(config.AlertsView, column)
}

func historyColumnHeadings(columns []alertTableColumn) string {
	var line strings.Builder
	for i, col := range columns {
		if i > 0 {
			line.WriteByte(' ')
		}
		line.WriteString(alertColumn(col.Title, col.width))
	}
	return line.String()
}

func layoutHistoryColumns(columns []config.Column, width int) []alertTableColumn {
	// Respect configured order and leave usable cells for leading columns
	// when the terminal is too narrow to show everything.
	columns = columns[:min(len(columns), max(1, (width+1)/4))]
	columns = columns[:min(len(columns), max(0, width))]
	if len(columns) == 0 {
		return nil
	}
	room := width - (2*len(columns) - 1)
	layout := make([]alertTableColumn, len(columns))
	for i, column := range columns {
		column.Title = historyColumnTitle(column)
		c := alertTableColumn{Column: column, width: 1, minimum: min(8, max(3, ansi.StringWidth(column.Title)))}
		if column.Width > 0 {
			c.minimum = min(c.minimum, column.Width)
			c.preferred = column.Width
		} else {
			c.weight = float64(max(1, column.Weight))
		}
		layout[i] = c
	}
	room = growAlertTableColumns(layout, room, func(c alertTableColumn) int { return c.minimum })
	room = growAlertTableColumns(layout, room, func(c alertTableColumn) int { return c.preferred })
	shareAlertTableSpace(layout, room)
	return layout
}

func historyLabelsValue(labels map[string]string, field string) string {
	if label, ok := config.LabelName(field); ok {
		field = label
	}
	return labels[field]
}

func historyCellValue(column config.Column, value string) string {
	if column.Extract != nil && value != "" {
		match := column.Extract.FindStringSubmatch(value)
		value = ""
		if len(match) > 1 {
			value = match[1]
		}
	}
	return alertValue(value)
}

func historySeverityCellTint(field, severity string) color.Color {
	if field != "severity" && field != "labels.severity" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "emergency", "fatal", "error", "page":
		return statusRed
	case "warning", "warn", "high":
		return statusYellow
	case "info", "informational", "notice", "low":
		return ansi.Cyan
	default:
		return nil
	}
}

func historyTableCell(text string, width int, selected bool, tint color.Color) string {
	if width == 0 {
		return ""
	}
	cell := alertColumn(text, width)
	if tint == nil {
		if selected {
			return selectedRowStyle.Render(cell)
		}
		return cell
	}
	label := strings.TrimRight(cell, " ")
	padding := cell[len(label):]
	if selected {
		label = selectedRowStyle.Background(tint).Render(label)
		if padding != "" {
			label += selectedRowStyle.Render(padding)
		}
		return label
	}
	return detailKey.Foreground(tint).Render(label) + padding
}
