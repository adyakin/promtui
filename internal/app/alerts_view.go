package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alertmanager"
	"promtui/internal/ui"
)

func (m *Model) alertsFooter() string {
	a := &m.alerts
	if m.alertHistory.mode != alertModeCurrent {
		return m.alertHistoryFooter()
	}
	if m.alertNavigation.picker != nil {
		return m.formatFooter([]string{"↑↓ Select", "Enter Confirm"}, "Esc Cancel", "   ")
	}
	if a.saved.mode != alertSavedClosed {
		return m.alertSavedFooter()
	}
	var hints []string
	back := ""
	switch {
	case a.help:
		hints, back = []string{"↑↓ Scroll"}, "Esc Close"
	case a.dialog == alertDetails:
		hints, back = []string{"p Graph", "P Original", "r Rule", "y Copy labels", "↑↓ Scroll", "? Help"}, "Esc Close"
		if m.width < 29 {
			hints = []string{"p Graph", "? Help"}
		}
		if m.opt.Connection.AlertmanagerURL != "" {
			hints = append([]string{"s Silence"}, hints...)
		}
		if len(a.detailRelations.links) > 0 {
			hints = append([]string{"i Related"}, hints...)
		}
		if len(a.detailTrail) > 0 {
			back = "Esc Back"
		}
		if webLink(a.detail.GeneratorURL) {
			hints = append([]string{"u Copy URL"}, hints...)
		}
		if m.alertNavigation.cancel != nil {
			hints = append([]string{"Ctrl+C Cancel"}, hints...)
		}
	case a.dialog == alertRelated:
		hints, back = []string{"Enter Open", "↑↓ Select", "? Help"}, "Esc Back"
	case a.dialog == alertStatusDialog:
		hints, back = []string{"↑↓ Scroll", "? Help"}, "Esc Close"
	case a.input.Focused():
		hints, back = []string{"Enter Apply", "Alt+S Status", "Alt+0–5 Tabs"}, "Esc Cancel"
		if len(a.suggestions.matches) > 0 {
			hints = append([]string{"↑↓ Suggestion"}, hints...)
		}
		if len(m.opt.Connections) > 0 {
			hints = append(hints, m.connectionHint())
		}
	default:
		if len(m.ignoredAlerts.names) > 0 {
			hints = append(hints, m.ignoredAlertsHint())
		}
		hints = append(hints, "H History", "m Matchers", "Ctrl+O Open")
		if len(m.opt.AlertViews) > 0 {
			hints = append(hints, "D Default view")
		}
		if a.structured.match != nil {
			hints = append(hints, "x Clear", "Ctrl+S Save")
		}
		if len(m.opt.Connections) > 0 {
			hints = append(hints, m.connectionHint())
		}
		if a.err != nil {
			if len(m.alertErrorRows()) > m.height-5 {
				hints = append(hints, "↑↓ Scroll")
			}
		} else {
			if len(a.visible) > 0 {
				hints = append(hints, "↑↓ Select", "Enter Details")
			}
			if !a.lastOK.IsZero() {
				hints = append(hints, "/ Filter")
			}
			if len(a.rows) > 0 {
				hints = append(hints, "s Sort")
			}
		}
		if m.opt.Connection.AlertmanagerURL != "" && a.cancel == nil {
			hints = append(hints, "r Refresh")
		}
		if a.cancel != nil {
			hints = append(hints, "Ctrl+C Cancel")
		}
		hints = append(hints, "? Help", "Alt+S Status", "0–5 Tabs", "q Quit")
	}
	return m.formatFooter(hints, back, "   ")
}

func (a *alertsState) status(loc *time.Location) string {
	if a.err != nil {
		text := "Refresh failed"
		switch {
		case errors.Is(a.err, alertmanager.ErrConfig):
			text = "Invalid alertmanager_url"
		case errors.Is(a.err, alertmanager.ErrAuth):
			text = "Authentication failed"
		case errors.Is(a.err, context.DeadlineExceeded):
			text = "Alertmanager timed out"
		case errors.Is(a.err, errAlertsCancelled):
			text = "Refresh cancelled"
		}
		if a.cancel != nil {
			text += " · retrying"
		}
		return text
	}
	if a.cancel != nil {
		return "Refreshing alerts…"
	}
	if a.refreshErr != nil {
		return "Refresh failed · showing cached alerts"
	}
	if !a.lastOK.IsZero() {
		return "Updated " + a.lastOK.In(loc).Format("15:04:05 MST")
	}
	return "Alertmanager not set"
}

func (m *Model) alertPage() int { return max(1, m.height-8) }

func (m *Model) alertErrorRows() []string {
	return paneErrorRows(m.width-4, m.alerts.status(m.opt.Location), m.alerts.err.Error())
}

func (m *Model) alertsScreen(now time.Time) (string, *tea.Cursor) {
	if m.alertHistory.mode != alertModeCurrent {
		return m.alertHistoryScreen(now)
	}
	a := &m.alerts
	width := m.width - 2
	body := make([]string, m.height-5)
	var cursor *tea.Cursor
	meta := ""
	switch {
	case a.err != nil:
		meta = renderPaneError(body, m.alertErrorRows(), a.errorOffset)
		m.mouseRegion(image.Rect(1, 2, m.width-1, m.height-3), m.paneKey)
	case m.opt.Connection.AlertmanagerURL == "":
		copy(body, strings.Split(ansi.Wrap("Set alertmanager_url in this connection’s configuration to load alerts.", width-4, ""), "\n"))
		for i, row := range body {
			if row != "" {
				body[i] = "  " + row
			}
		}
	case a.lastOK.IsZero():
		body[0] = "  Loading from Alertmanager…"
	default:
		c := a.counts
		body[0] = fmt.Sprintf("  %d total · %d active · %d silenced · %d inhibited", c.total, c.active, c.silenced, c.inhibited)
		if ansi.StringWidth(body[0]) > width {
			body[0] = fmt.Sprintf(" %d total %d act %d sil %d inh", c.total, c.active, c.silenced, c.inhibited)
		}
		if ansi.StringWidth(body[0]) > width {
			body[0] = fmt.Sprintf(" %dT %dA %dS %dI", c.total, c.active, c.silenced, c.inhibited)
		}
		ignored := m.ignoredAlertsSummary(a.ignoredCount)
		if ansi.StringWidth(body[0]+ignored) > width {
			body[0] = fmt.Sprintf(" %dT %dA %dS %dI", c.total, c.active, c.silenced, c.inhibited)
		}
		body[0] += ignored
		switch {
		case a.input.Focused():
			body[1] = a.input.View()
			if c := a.input.Cursor(); c != nil && !m.quitting {
				cursor = nativeCursor(min(m.width-2, 1+c.X), 3)
			}
		default:
			body[1] = "  Sort: " + viewSortTitle(a.sorts, a.sort)
			if a.filter != "" {
				body[1] = "  Filter: " + ui.Plain(a.filter) + " · " + strings.TrimSpace(body[1])
			}
		}
		switch {
		case len(a.rows) == 0:
			body[2] = "  No active alerts"
		case a.counts.total == 0:
			body[2] = "  All alerts ignored · I to show"
		case len(a.visible) == 0:
			body[2] = "  No matching alerts"
		default:
			room := m.alertPage()
			first := dialogStart(a.row, len(a.visible), room)
			last := min(first+room, len(a.visible))
			m.mouseTable("alerts", first, last, func(i int) string { return a.visible[i].id }, a.moveTo, !a.input.Focused(), func(key string) tea.Cmd {
				a.moveTo(targetNavigate(key, a.row, len(a.visible), room))
				return nil
			})
			table := a.tableForWidth(width, now)
			body[2] = table.header()
			for i := first; i < last; i++ {
				body[tableDataStart+i-first] = table.row(i == a.row, a.visible[i], now)
			}
		}
	}
	status := a.status(m.opt.Location)
	if a.structured.params != "" {
		status += " · Matcher parameters: " + ui.Plain(a.structured.params)
	}
	if a.silenceNotice != "" {
		status = a.silenceNotice + " · " + status
	}
	if a.detailStatus != "" && !a.help && a.dialog == alertDetails {
		status = a.detailStatus + " · " + status
	}
	if m.showURLFeedback && !a.help && a.dialog == alertDetails {
		status = "URL sent to clipboard · " + status
	}
	if a.err == nil && len(a.visible) > 0 {
		meta = fmt.Sprintf("%d/%d", a.row+1, len(a.visible))
	}
	heading := m.alertsHeading()
	base := strings.Join([]string{m.header(alertsTab), frame(heading, meta, body, m.width, a.saved.mode == alertSavedClosed),
		lipgloss.NewStyle().Width(m.width).Render(ansi.Truncate(" "+status, m.width, "…")), m.footer()}, "\n")
	if (a.help || a.dialog != alertNoDialog) && m.silences.editor == nil {
		layers := []*lipgloss.Layer{lipgloss.NewLayer(base), m.alertDialogLayer(now)}
		if m.alertNavigation.picker != nil {
			layers = append(layers, m.alertSourceLayer())
		}
		return lipgloss.NewCompositor(layers...).Render(), nil
	}
	return base, cursor
}

func (m *Model) alertsHeading() string {
	if m.alertHistory.mode != alertModeCurrent {
		return m.alertHistoryHeading()
	}
	view := ui.Plain(m.alertViewName())
	a := &m.alerts
	filter := ""
	if a.structured.match != nil {
		switch {
		case a.structured.name == "":
			filter = "Unsaved label filter"
		case !a.structured.searchEdited && a.currentFilter() == a.filter:
			filter = "Search: " + ui.Plain(a.structured.name)
		}
	}
	if view == "" {
		if filter != "" {
			return "Alerts | " + filter
		}
		return "Alerts"
	}
	heading := "Alerts | View: " + view
	if filter == "" {
		return heading
	}
	const compact, full, separator = "Alerts | ", "Alerts | View: ", " | "
	prefix := full
	// Shorten the view label first so the saved search stays identifiable.
	if ansi.StringWidth(heading+separator+filter) > m.width-7 {
		prefix = compact
	}
	room := m.width - 7 - len(prefix) - len(separator)
	filterWidth := ansi.StringWidth(filter)
	const filterMinWidth = len("Search: ") + 2 // Label, one character of the name, and ellipsis.
	if room < min(filterWidth, filterMinWidth)+1 {
		return compact + filter
	}
	viewWidth := min(ansi.StringWidth(view), room-min(filterWidth, filterMinWidth))
	return prefix + ansi.Truncate(view, viewWidth, "…") + separator + ansi.Truncate(filter, room-viewWidth, "…")
}

func alertSeverityTint(severity string) color.Color {
	switch strings.ToLower(severity) {
	case "critical":
		return statusRed
	case "high":
		return statusYellow
	default:
		return nil
	}
}

func alertColumn(s string, width int) string {
	s = ansi.Truncate(ui.Plain(s), width, "…")
	return s + strings.Repeat(" ", width-ansi.StringWidth(s))
}

func alertValue(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func alertTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(loc).Format("2006-01-02 15:04:05 MST")
}

func alertDetailOverview(a alertRow, loc *time.Location) []string {
	return []string{
		"Overview",
		"Alert: " + alertValue(a.Labels["alertname"]),
		"Severity: " + alertValue(a.Labels["severity"]),
		"State: " + a.state(),
		"Active since: " + alertTime(a.StartsAt, loc),
	}
}

func alertDetailBody(a alertRow, inhibition []string, loc *time.Location) []string {
	lines := []string{detailField("Last update", ": ", alertTime(a.UpdatedAt, loc), true)}
	if value := a.Annotations["value"]; value != "" {
		lines = append(lines, detailField("Evaluation value (annotation)", ": ", value, false))
	}
	for _, line := range inhibition {
		if line == "Inhibition" || strings.HasPrefix(line, "Inhibits (") {
			lines = append(lines, title.Render(detailText(line)))
		} else {
			lines = append(lines, detailLine(line, false))
		}
	}
	lines = append(lines, "", title.Render("Annotations"))
	if len(a.Annotations) == 0 {
		lines = append(lines, detailMissing.Render("—"))
	}
	for _, key := range []string{"summary", "description"} {
		if value, ok := a.Annotations[key]; ok {
			lines = append(lines, detailField(key, ": ", value, false))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(a.Annotations)) {
		if key != "summary" && key != "description" {
			lines = append(lines, detailField(key, ": ", a.Annotations[key], false))
		}
	}
	lines = append(lines, "", title.Render("Labels"))
	if len(a.Labels) == 0 {
		lines = append(lines, detailMissing.Render("—"))
	}
	for _, key := range slices.Sorted(maps.Keys(a.Labels)) {
		lines = append(lines, detailField(key, ": ", a.Labels[key], false))
	}
	var receivers []string
	for _, receiver := range a.Receivers {
		receivers = append(receivers, receiver.Name)
	}
	lines = append(lines, "", title.Render("Alertmanager"),
		detailField("Receivers", ": ", strings.Join(receivers, ", "), false),
		detailField("Silence IDs", ": ", strings.Join(a.Status.SilencedBy, ", "), false),
		detailField("Inhibited by", ": ", strings.Join(a.Status.InhibitedBy, ", "), false))
	if a.GeneratorURL != "" {
		lines = append(lines, detailField("Generator URL", ": ", a.GeneratorURL, true))
	}
	return lines
}

type alertDetailWrap struct {
	width                   int
	duration                string
	durationAt, durationLen int
	rows                    []string
}

func (a *alertsState) wrappedAlertDetails(now time.Time, width int, loc *time.Location) []string {
	c := &a.detailWrap
	duration := "Duration: " + alertDuration(a.detail.StartsAt, now)
	if c.rows == nil || c.width != width {
		rows := wrapDetails(alertDetailOverview(a.detail, loc), width-4, false, "Overview")
		at := len(rows)
		wrapped := wrapDetails([]string{duration}, width-4, false)
		rows = append(rows, wrapped...)
		for _, line := range alertDetailBody(a.detail, a.detailRelations.lines, loc) {
			rows = append(rows, wrappedStyled(line, width-4, false)...)
		}
		*c = alertDetailWrap{
			width: width, duration: duration, durationAt: at,
			durationLen: len(wrapped), rows: rows,
		}
	} else if c.duration != duration {
		wrapped := wrapDetails([]string{duration}, width-4, false)
		start, end := c.durationAt, c.durationAt+c.durationLen
		c.rows = slices.Replace(c.rows, start, end, wrapped...)
		c.duration, c.durationLen = duration, len(wrapped)
	}
	return c.rows
}

func (m *Model) alertDialog(now time.Time) (name string, rows []string, width, room int) {
	a := &m.alerts
	width = min(76, m.width-max(4, m.width/8))
	rowLimit := max(0, m.height-max(7, m.height/3))
	var lines []string
	switch {
	case a.help:
		name = "Alerts help"
		switch a.dialog {
		case alertDetails:
			lines = []string{"↑ / ↓ and PgUp / PgDn: scroll details", "p: run a scoped historical graph", "P: open the original expression without running", "r: find the generating rule", "y: copy all labels", "Esc or ?: return to details"}
			lines = append(lines, "Ctrl+C: cancel alert navigation in progress")
			if webLink(a.detail.GeneratorURL) {
				lines = append(lines, "u: copy the generator URL")
			}
			if len(a.detailRelations.links) > 0 {
				lines = append(lines, "i: choose a related alert", "Esc in details: go back to the previous alert, or close")
			}
			if m.opt.Connection.AlertmanagerURL != "" {
				lines = append(lines, "s: create a silence from this alert’s labels")
			}
		case alertRelated:
			lines = []string{"↑ / ↓ and PgUp / PgDn: select a related alert", "Enter: open selected alert details", "Esc or ?: return to related alerts"}
		case alertStatusDialog:
			lines = []string{"↑ / ↓ and PgUp / PgDn: scroll status", "Esc or ?: return to status"}
		default:
			lines = []string{"↑ / ↓: select an alert", "PgUp / PgDn: move one page", "Home / End: first / last alert",
				"Enter: open details", "/: filter by terms or field:value (↑/↓: suggest, Enter: apply, Esc: cancel)",
				"m: edit label matchers · x: clear label matchers · I: toggle ignored alerts",
				"Ctrl+O: open filters or views · Ctrl+S: save active matchers",
				"D: restore the connection's default view",
				"s: cycle sort modes", "r: refresh now (auto-refresh every 30s)",
				"Alt+S: show request status", "0–5 or Alt+0–5: switch tabs", "q: quit"}
			if a.err != nil {
				lines = append([]string{"↑ / ↓ and PgUp / PgDn: scroll the error"}, lines...)
			}
		}
	case a.dialog == alertDetails:
		rows = a.wrappedAlertDetails(now, width, m.opt.Location)
		if a.detailStatus != "" {
			rows = appendAlertDialogRows(append([]string(nil), rows...), []string{"", a.detailStatus}, width)
		}
		return "Alert details", rows, width, min(len(rows), rowLimit)
	case a.dialog == alertRelated:
		return "Related alerts", nil, width, m.alertRelatedRoom()
	case a.dialog == alertStatusDialog:
		name, lines = "Alerts status", []string{a.status(m.opt.Location)}
		if a.err != nil {
			lines = append(lines, a.err.Error())
		} else if a.refreshErr != nil {
			lines = append(lines, a.refreshErr.Error())
		}
		if !a.lastOK.IsZero() {
			lines = append(lines, "Last successful refresh: "+alertTime(a.lastOK, m.opt.Location))
		}
	}
	rows = appendAlertDialogRows(nil, lines, width)
	room = min(len(rows), rowLimit)
	return
}

func appendAlertDialogRows(rows, lines []string, width int) []string {
	for _, line := range lines {
		for _, paragraph := range strings.Split(strings.ReplaceAll(line, "\r\n", "\n"), "\n") {
			wrapped := strings.Split(ansi.Wrap(ui.Plain(paragraph), width-4, ""), "\n")
			if line == "Inhibition" || strings.HasPrefix(line, "Inhibits (") {
				for i, text := range wrapped {
					wrapped[i] = dialogSurface.Bold(true).Foreground(statusYellow).Render(text)
				}
			}
			rows = append(rows, wrapped...)
		}
	}
	return rows
}

func (m *Model) scrollAlertDialog(key string) {
	if m.width < minWidth || m.height < minHeight {
		return
	}
	_, rows, _, room := m.alertDialog(time.Now())
	offset := &m.alerts.offset
	if m.alerts.help {
		offset = &m.alerts.helpOffset
	}
	last := max(0, len(rows)-room)
	step := 1
	if key == "pgup" || key == "pgdown" {
		step = room
	}
	if key == "up" || key == "pgup" {
		step = -step
	}
	*offset = max(0, min(min(*offset, last)+step, last))
}

func (m *Model) alertDialogLayer(now time.Time) *lipgloss.Layer {
	name, rows, width, room := m.alertDialog(now)
	start := m.alerts.offset
	if m.alerts.help {
		start = m.alerts.helpOffset
	}
	total := len(rows)
	related := !m.alerts.help && m.alerts.dialog == alertRelated
	if related {
		total = len(m.alerts.detailRelations.links)
		start = max(0, m.alerts.relatedRow-room/2)
	}
	start = min(start, total-room)
	meta := ""
	if room < total {
		meta = fmt.Sprintf("%d–%d/%d", start+1, start+room, total)
	}
	lines := make([]string, room)
	for i := range lines {
		if related {
			n := start + i
			text := ui.Plain(m.alerts.relatedAlertName(m.alerts.detailRelations.links[n]))
			line := renderStatusRow(width-2, n == m.alerts.relatedRow, "", ansi.Truncate(text, width-4, "…"), "", nil)
			lines[i] = dialogSurface.Render(line)
		} else {
			lines[i] = detailDialogRow(" " + rows[start+i])
		}
	}
	y := (m.height - room - 3) / 2
	x := (m.width - width) / 2
	m.mouseDialog(x, y, width, room, m.paneKey)
	if related {
		m.mouseRows(x+1, y+1, width-2, start, start+room, "related alerts",
			func(i int) string { return m.alerts.detailInhibition.rows[m.alerts.detailRelations.links[i].index].id },
			func(i int) tea.Cmd { m.alerts.relatedRow = i; return nil }, m.mousePaneEnter)
	} else if !m.alerts.help && m.alerts.dialog == alertDetails {
		m.mouseLinks(x+2, y+1, rows[start:start+room])
	}
	return lipgloss.NewLayer(renderFrame(name, meta, lines, width, true, dialogSurface)).X(x).Y(y).Z(1)
}
