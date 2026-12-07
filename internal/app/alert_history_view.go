package app

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"promtui/internal/alerthistory"
	"promtui/internal/config"
	"promtui/internal/ui"
)

// incidentState renders a readable historical incident state. Not color-only.
func incidentState(inc alerthistory.Incident, showPending bool) string {
	firing := !inc.FiringAt.IsZero()
	open := inc.EndAt.IsZero()
	if !firing {
		// pending-only incident
		if open {
			return "PENDING"
		}
		if inc.UnknownEnd {
			return "UNKNOWN"
		}
		return "OK" // pending-only, recovered before firing
	}
	if open {
		return "FIRING" // active at range end
	}
	if inc.UnknownEnd {
		return "UNKNOWN"
	}
	return "OK"
}

func incidentOpen(inc alerthistory.Incident) bool { return inc.EndAt.IsZero() }

// incidentStateLabel gives a fuller label for the incident table/details.
func incidentStateLabel(inc alerthistory.Incident, showPending bool) string {
	if inc.EndAt.IsZero() {
		return incidentState(inc, showPending) + " AT RANGE END"
	}
	return incidentState(inc, showPending)
}

// historyRangeSpan renders concrete selected range with dates when crossing midnight.
func (m *Model) historyRangeSpan() string {
	h := &m.alertHistory
	start, end := h.rangeStartEnd()
	if start.IsZero() {
		return h.rangeLabel()
	}
	start, end = start.In(m.opt.Location), end.In(m.opt.Location)
	startFormat, endFormat := "2006-01-02 15:04", "15:04 MST"
	if h.dated(m.opt.Location) {
		endFormat = "2006-01-02 " + endFormat
	}
	if start.Format("-0700") != end.Format("-0700") {
		startFormat += " MST"
	}
	return start.Format(startFormat) + " — " + end.Format(endFormat)
}

// alertHistoryScreen renders History/Incidents modes (no layout reflow; overlays float).
func (m *Model) alertHistoryScreen(now time.Time) (string, *tea.Cursor) {
	h := &m.alertHistory
	width := m.width - 2
	body := make([]string, max(1, m.height-5))

	heading := m.alertsHeading()
	meta := ""

	switch {
	case h.err != nil && h.dataset == nil:
		renderPaneError(body, m.alertHistoryErrorRows(), 0)
		m.mouseRegion(image.Rect(1, 2, m.width-1, m.height-3), m.paneKey)
	case h.dataset == nil && h.loading:
		body[0] = "  Loading alert history…"
	case h.dataset == nil:
		copy(body, strings.Split(ansi.Wrap(m.alertHistoryEmptyText(), width-4, ""), "\n"))
		for i, row := range body {
			if row != "" {
				body[i] = "  " + row
			}
		}
	default:
		m.renderHistoryBody(body, width, now)
	}

	// summary line (counts) when data present
	if h.dataset != nil {
		summary := m.historySummary()
		if summary != "" {
			body[0] = "  " + summary
		}
	}
	status := m.alertHistoryStatus()
	base := strings.Join([]string{
		m.header(alertsTab), frame(heading, meta, body, m.width, true),
		lipgloss.NewStyle().Width(m.width).Render(ansi.Truncate(" "+status, m.width, "…")),
		m.footer(),
	}, "\n")

	// floating overlays (preserve underlying layout; capture focus)
	layers := []*lipgloss.Layer{lipgloss.NewLayer(base)}
	if h.detailsOpen {
		layers = append(layers, m.alertHistoryDetailsLayer(now))
	} else if h.rangeOpen {
		layers = append(layers, m.alertHistoryRangeLayer())
	} else if h.help {
		layers = append(layers, m.alertHistoryHelpLayer())
	}
	if len(layers) > 1 {
		return lipgloss.NewCompositor(layers...).Render(), nil
	}
	// historical search input cursor
	var cursor *tea.Cursor
	if h.input.Focused() && !h.detailsOpen && !h.rangeOpen && !h.help {
		cursor = h.historySearchCursor(width)
	}
	return base, cursor
}

func (m *Model) historyEmptyEvents() string {
	h := &m.alertHistory
	if h.filter != "" || h.input.Value() != "" {
		return "No matching incidents in range"
	}
	if h.dataset != nil {
		if h.dataset.Availability == alerthistory.InsufficientData {
			return "Historical metrics unavailable or insufficient; cannot establish activity"
		}
		if h.ignoredCount > 0 {
			return "No visible incidents · I to show ignored"
		}
		if h.dataset.Availability == alerthistory.NoActivity || len(h.dataset.Incidents) == 0 {
			return "No alert activity in this range"
		}
	}
	return "No matching incidents in range"
}

func (m *Model) renderHistoryBody(body []string, width int, now time.Time) {
	h := &m.alertHistory
	dated := h.dated(m.opt.Location)
	room := len(body) - 3 // summary + header rows reserved
	if room < 1 {
		room = 1
	}

	// search input row
	switch {
	case h.input.Focused():
		body[1] = h.input.View()
	default:
		body[1] = "  Filter: " + ui.Plain(h.filter)
		if h.filter == "" {
			body[1] = "  " + viewSortTitle(historyIncidentSorts, h.incidentSort)
			if h.mode == alertModeIncidents {
				body[1] = "  Sort: " + viewSortTitle(historyIncidentSorts, h.incidentSort)
			} else {
				body[1] = "  History timeline"
			}
		}
	}

	if h.mode == alertModeIncidents {
		m.renderIncidentsBody(body, width, dated, room)
		return
	}
	m.renderTimelineBody(body, width, dated, room)
}

func (m *Model) renderTimelineBody(body []string, width int, dated bool, room int) {
	h := &m.alertHistory
	events := h.events
	// reserve one header row
	tableRoom := max(1, room-1)
	headerRow := 3
	layout := historyTimelineColumns(width, dated, m.opt.Connection.AlertHistory.Timeline, m.opt.Location)
	body[headerRow-1] = layout.header()

	if len(events) == 0 {
		body[headerRow] = "  " + m.historyEmptyEvents()
		return
	}
	// scroll clamping
	h.clampHistoryScroll(tableRoom)
	first := h.historyScroll
	last := min(first+tableRoom, len(events))
	active := events[h.historyRow]
	span := h.eventSpans[active.Incident]
	focusEnd := span.last
	if !events[span.last].kind.isEnd() {
		focusEnd = len(events) - 1
	}
	for i := first; i < last; i++ {
		ev := events[i]
		inc := h.filtered[ev.Incident]
		selected := i == h.historyRow
		focus := historyRowFocus{selected: selected, related: ev.Incident == active.Incident, lane: -1}
		if i >= span.first && i <= focusEnd {
			focus.lane = active.lane
		}
		row := layout.eventRow(ev, inc, focus)
		body[headerRow+i-first] = row
		m.mouseItem(image.Rect(1, headerRow+i-first+2, m.width-1, headerRow+i-first+3),
			mouseID{"history", historyEventKey(ev, inc)},
			func() tea.Cmd { return m.selectHistoryRow(i, false) },
			func() tea.Cmd { return m.selectHistoryRow(i, true) })
	}
	// wheel scroll region for timeline
	m.mouseRegion(image.Rect(1, headerRow+2, m.width-1, headerRow+tableRoom+2), func(key string) tea.Cmd {
		m.moveHistorySelection(key, m.alertPage())
		return nil
	})
}

func historyEventKey(ev historyEvent, inc alerthistory.Incident) string {
	return inc.ID + "\x00" + ev.At.UTC().Format(time.RFC3339Nano)
}

func (m *Model) renderIncidentsBody(body []string, width int, dated bool, room int) {
	h := &m.alertHistory
	rows := h.incidentRows
	tableRoom := max(1, room-1)
	headerRow := 3
	layout := incidentColumns(width, dated, m.opt.Connection.AlertHistory.Incidents)
	body[headerRow-1] = title.Render("  " + historyColumnHeadings(layout))

	if len(rows) == 0 {
		body[headerRow] = "  " + m.historyEmptyEvents()
		return
	}
	h.clampIncidentScroll(tableRoom)
	first := h.incidentScroll
	last := min(first+tableRoom, len(rows))
	for i := first; i < last; i++ {
		inc := rows[i]
		selected := i == h.incidentRow
		body[headerRow+i-first] = incidentRow(inc, layout, width, dated, h.rangeEnd(), h.incidentTotalOccurrences(inc.Fingerprint), selected, h.showPending, m.opt.Location)
		m.mouseItem(image.Rect(1, headerRow+i-first+2, m.width-1, headerRow+i-first+3),
			mouseID{"incidents", inc.ID},
			func() tea.Cmd { return m.selectIncidentRow(i, false) },
			func() tea.Cmd { return m.selectIncidentRow(i, true) })
	}
	m.mouseRegion(image.Rect(1, headerRow+2, m.width-1, headerRow+tableRoom+2), func(key string) tea.Cmd {
		m.moveHistorySelection(key, m.alertPage())
		return nil
	})
}

func (h *alertHistoryState) rangeEnd() time.Time {
	_, end := h.rangeStartEnd()
	return end
}

func (h *alertHistoryState) clampHistoryScroll(room int) {
	if h.historyRow < h.historyScroll {
		h.historyScroll = h.historyRow
	}
	if h.historyRow >= h.historyScroll+room {
		h.historyScroll = h.historyRow - room + 1
	}
	maxScroll := max(0, len(h.events)-room)
	h.historyScroll = max(0, min(h.historyScroll, maxScroll))
}

func (h *alertHistoryState) clampIncidentScroll(room int) {
	if h.incidentRow < h.incidentScroll {
		h.incidentScroll = h.incidentRow
	}
	if h.incidentRow >= h.incidentScroll+room {
		h.incidentScroll = h.incidentRow - room + 1
	}
	maxScroll := max(0, len(h.incidentRows)-room)
	h.incidentScroll = max(0, min(h.incidentScroll, maxScroll))
}

func incidentColumns(width int, dated bool, configured []config.Column) []alertTableColumn {
	width -= 2 // selection marker
	timeWidth := 5
	if dated {
		timeWidth = 9
		if width >= 85 {
			timeWidth = 16
		}
	}
	if len(configured) > 0 {
		columns := append([]config.Column(nil), configured...)
		for i := range columns {
			c := &columns[i]
			if c.Width != 0 || c.Weight != 0 {
				continue
			}
			switch c.Field {
			case "start", "end":
				c.Width = timeWidth
			case "state":
				c.Width = len("PENDING AT RANGE END")
			case "duration":
				c.Width = 9
			case "severity", "labels.severity":
				c.Width = 8
			}
		}
		return layoutHistoryColumns(columns, width)
	}
	stateWidth := 7
	if width >= 95 {
		stateWidth = 20
	}
	column := func(field string, width int) alertTableColumn {
		c := config.Column{Field: field}
		c.Title = historyColumnTitle(c)
		return alertTableColumn{Column: c, width: width}
	}
	cols := []alertTableColumn{column("start", timeWidth), column("state", stateWidth), column("alertname", 1)}
	left := width - timeWidth - stateWidth - 3
	for _, column := range []alertTableColumn{column("duration", 9), column("end", timeWidth),
		column("severity", 8), column("instance", 14), column("occurrences", 3)} {
		if left-column.width >= 12 {
			cols = append(cols, column)
			left -= column.width + 1
		}
	}
	cols[2].width += max(0, left)
	return cols
}

func incidentRow(inc alerthistory.Incident, cols []alertTableColumn, width int, dated bool, rangeEnd time.Time, occurrences int, selected, showPending bool, loc *time.Location) string {
	formatTime := func(t time.Time, cellWidth int) string {
		if t.IsZero() {
			return "—"
		}
		format := historyTimeFormat
		if dated {
			format = historyDatedTimeFormat
			if cellWidth < len(format) {
				format = historyCompactTime
			}
		}
		return t.In(loc).Format(format)
	}
	state := incidentState(inc, showPending)
	dur, ok := incidentDuration(inc, rangeEnd)
	durStr := "—"
	if ok {
		durStr = formatDuration(dur)
		if inc.StartBeforeRange(false) || inc.StartUncertain(false) {
			durStr = "≥" + durStr
		}
		if inc.UnknownEnd {
			durStr += "?"
		}
	}
	var line strings.Builder
	marker := "  "
	if selected {
		marker = "› "
	}
	line.WriteString(historyTableCell(marker, 2, selected, nil))
	for i, c := range cols {
		if i > 0 {
			line.WriteString(historyTableCell(" ", 1, selected, nil))
		}
		value := historyLabelsValue(inc.Labels, c.Field)
		tint := historySeverityCellTint(c.Field, value)
		switch c.Field {
		case "start":
			value = formatTime(inc.Start(showPending), c.width)
		case "end":
			value = formatTime(inc.EndAt, c.width)
		case "state":
			value, tint = state, incidentStateTint(state)
			if c.width >= len("PENDING AT RANGE END") {
				value = incidentStateLabel(inc, showPending)
			}
		case "duration":
			value = durStr
		case "occurrences":
			value = fmt.Sprintf("%d", occurrences)
		}
		line.WriteString(historyTableCell(historyCellValue(c.Column, value), c.width, selected, tint))
	}
	row := line.String()
	return row + historyTableCell("", max(0, width-ansi.StringWidth(row)), selected, nil)
}

func incidentStateTint(state string) color.Color {
	switch state {
	case "FIRING":
		return statusRed
	case "OK":
		return statusGreen
	case "PENDING":
		return statusYellow
	default:
		return nil
	}
}

// formatDuration renders a duration like alertDuration without re-deriving now.
func formatDuration(d time.Duration) string {
	seconds := int64(max(0, d) / time.Second)
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm%ds", seconds/60, seconds%60)
	}
	if seconds < 86400 {
		return fmt.Sprintf("%dh%dm", seconds/3600, seconds/60%60)
	}
	return fmt.Sprintf("%dd%dh", seconds/86400, seconds/3600%24)
}

// historySummary renders "N incidents · M recovered · K open" style summary.
func (m *Model) historySummary() string {
	h := &m.alertHistory
	if h.dataset == nil {
		return ""
	}
	var recovered, open, pendingOnly int
	incidents := len(h.incidentRows)
	// counts over filtered set
	for _, inc := range h.incidentRows {
		if inc.FiringAt.IsZero() {
			pendingOnly++
		} else if inc.EndAt.IsZero() {
			open++
		} else {
			recovered++
		}
	}
	// pending-only aren't in incidentRows when hidden; count separately for display
	parts := []string{fmt.Sprintf("%d incidents", incidents)}
	if recovered > 0 {
		parts = append(parts, fmt.Sprintf("%d recovered", recovered))
	}
	if open > 0 {
		parts = append(parts, fmt.Sprintf("%d open", open))
	}
	if pendingOnly > 0 {
		parts = append(parts, fmt.Sprintf("%d pending-only", pendingOnly))
	}
	return strings.Join(parts, " · ") + m.ignoredAlertsSummary(h.ignoredCount)
}

// alertHistoryStatus renders loading/availability/error + pending + resolution.
func (m *Model) alertHistoryStatus() string {
	h := &m.alertHistory
	var parts []string
	if status := m.historyNavigation.status; status != "" {
		parts = append(parts, ui.Plain(status))
	}
	switch {
	case h.err != nil:
		parts = append(parts, m.alertHistoryErrorStatus())
	case h.loading && h.dataset != nil:
		parts = append(parts, "Refreshing history… showing cached")
	case h.loading:
		parts = append(parts, "Loading alert history…")
	}
	if h.dataset != nil {
		if h.dataset.Availability == alerthistory.InsufficientData {
			parts = append(parts, "historical data insufficient; reconstruction may be incomplete")
		}
		for _, w := range h.dataset.Warnings {
			if strings.TrimSpace(w) != "" {
				parts = append(parts, ui.Plain(w))
			}
		}
		if step := h.dataset.Step; step > 0 {
			parts = append(parts, "resolution "+formatDuration(step))
		}
	}
	parts = append(parts, m.alertHistoryBase())
	return strings.Join(parts, " · ")
}
