package app

import (
	"fmt"
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"promtui/internal/alerthistory"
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

// historyTime formats a timestamp in UTC (app timezone convention). Zero→—.
func historyTime(t time.Time, dated bool) string {
	if t.IsZero() {
		return "—"
	}
	format := "15:04"
	if dated {
		format = "2006-01-02 15:04"
	}
	return t.UTC().Format(format)
}

// historyRangeSpan renders concrete selected range with dates when crossing midnight.
func (m *Model) historyRangeSpan() string {
	h := &m.alertHistory
	start, end := h.rangeStartEnd()
	if start.IsZero() {
		return h.rangeLabel()
	}
	day := "2006-01-02 15:04"
	if start.UTC().Format("2006-01-02") == end.UTC().Format("2006-01-02") {
		return start.UTC().Format(day) + " — " + end.UTC().Format("15:04") + " UTC"
	}
	return start.UTC().Format(day) + " — " + end.UTC().Format(day) + " UTC"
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
		if h.dataset.Availability == alerthistory.NoActivity || len(h.dataset.Incidents) == 0 {
			return "No alert activity in this range"
		}
	}
	return "No matching incidents in range"
}

func (m *Model) renderHistoryBody(body []string, width int, now time.Time) {
	h := &m.alertHistory
	dated := h.dated()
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
	body[headerRow-1] = historyTimelineHeader(width, dated)

	if len(events) == 0 {
		body[headerRow] = "  " + m.historyEmptyEvents()
		return
	}
	// scroll clamping
	h.clampHistoryScroll(tableRoom)
	first := h.historyScroll
	last := min(first+tableRoom, len(events))
	for i := first; i < last; i++ {
		ev := events[i]
		inc := h.filtered[ev.Incident]
		selected := i == h.historyRow
		row := historyTimelineRow(ev, inc, width, dated, selected)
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
	body[headerRow-1] = incidentTableHeader(width, dated)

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
		body[headerRow+i-first] = incidentRow(inc, width, dated, h.rangeEnd(), h.incidentTotalOccurrences(inc.Fingerprint), selected, h.showPending)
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

// incident table columns
func incidentTableHeader(width int, dated bool) string {
	cols := incidentColumns(width-2, dated)
	var line strings.Builder
	line.WriteString("  ")
	for i, c := range cols {
		if i > 0 {
			line.WriteByte(' ')
		}
		line.WriteString(alertColumn(c.title, c.width))
	}
	return title.Render(line.String())
}

type incidentColumn struct {
	title string
	width int
}

func incidentColumns(width int, dated bool) []incidentColumn {
	timeWidth := 5
	if dated {
		timeWidth = 9
		if width >= 85 {
			timeWidth = 16
		}
	}
	stateWidth := 7
	if width >= 95 {
		stateWidth = 20
	}
	cols := []incidentColumn{{"Start", timeWidth}, {"State", stateWidth}, {"Alert", 1}}
	left := width - timeWidth - stateWidth - 3
	for _, column := range []incidentColumn{{"Duration", 9}, {"Ended", timeWidth}, {"Instance", 14}, {"Severity", 8}, {"Occ", 3}} {
		if left-column.width >= 12 {
			cols = append(cols, column)
			left -= column.width + 1
		}
	}
	cols[2].width += max(0, left)
	return cols
}

func incidentRow(inc alerthistory.Incident, width int, dated bool, rangeEnd time.Time, occurrences int, selected, showPending bool) string {
	cols := incidentColumns(width-2, dated)
	formatTime := func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		if dated && cols[0].width == 9 {
			return t.UTC().Format(historyCompactTime)
		}
		return historyTime(t, dated)
	}
	state := incidentState(inc, showPending)
	if cols[1].width >= 20 {
		state = incidentStateLabel(inc, showPending)
	}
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
	values := map[string]string{
		"Start": formatTime(inc.Start(showPending)), "Ended": formatTime(inc.EndAt),
		"Alert": inc.Labels["alertname"], "Instance": inc.Labels["instance"], "Severity": inc.Labels["severity"],
		"Duration": durStr, "State": state, "Occ": fmt.Sprintf("%d", occurrences),
	}

	var line strings.Builder
	for i, c := range cols {
		if i > 0 {
			line.WriteByte(' ')
		}
		line.WriteString(alertColumn(alertValue(values[c.title]), c.width))
	}
	row := line.String()
	// truncate + pad to width
	row = timelineColumn(row, width-2)
	return renderStatusRow(width, selected, row, "", "", nil)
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
	return strings.Join(parts, " · ")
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
