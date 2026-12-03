package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"promtui/internal/alerthistory"
	"promtui/internal/ui"
)

// openAlertHistoryDetails opens the floating historical details overlay.
func (m *Model) openAlertHistoryDetails() {
	h := &m.alertHistory
	inc, ok := m.selectedHistoryIncident()
	if !ok {
		return
	}
	h.details = inc
	h.detailsOpen = true
	h.detailsScroll = 0
	// opening overlay = disallowed context for in-flight historical navigation
	m.cancelHistoricalAlertNavigation()
	m.mouseModal()
	m.mouse.last = mouseClick{}
}

func (m *Model) closeAlertHistoryDetails() {
	h := &m.alertHistory
	h.detailsOpen = false
	h.detailsScroll = 0
	m.cancelHistoricalAlertNavigation()
	m.mouseModal()
	m.mouse.last = mouseClick{}
	// focus restored to underlying history view
}

func (m *Model) alertHistoryDetailsKey(key string) tea.Cmd {
	h := &m.alertHistory
	switch key {
	case "esc":
		m.closeAlertHistoryDetails()
	case "up":
		h.detailsScroll = max(0, h.detailsScroll-1)
	case "down":
		h.detailsScroll++
	case "pgup":
		h.detailsScroll = max(0, h.detailsScroll-m.height/2)
	case "pgdown":
		h.detailsScroll += m.height / 2
	case "home":
		h.detailsScroll = 0
	case "end":
		h.detailsScroll = 1 << 30
	// historical troubleshooting from details
	case "p":
		return m.navigateHistoricalDetail(historicalActionGraph)
	case "P", "shift+p":
		return m.navigateHistoricalDetail(historicalActionOriginal)
	case "r":
		return m.navigateHistoricalDetail(historicalActionRule)
	case "y":
		return copyText(alertLabelText(h.details.Labels))
	case "?":
		h.help = true
		h.helpScroll = 0
		h.detailsOpen = false
		m.cancelHistoricalAlertNavigation()
	case "q":
		return m.act("quit", "", 0)
	}
	return nil
}

func (m *Model) navigateHistoricalDetail(action string) tea.Cmd {
	h := &m.alertHistory
	start, end := h.rangeStartEnd()
	return m.navigateHistoricalAlert(action, h.details, start, end)
}

// alertHistoryDetailsLayer renders a floating details overlay reusing the
// current Alert Details styling. Historical fields only; nothing fabricated.
func (m *Model) alertHistoryDetailsLayer(now time.Time) *lipgloss.Layer {
	h := &m.alertHistory
	width := min(76, m.width-max(4, m.width/8))
	rowLimit := max(1, m.height-max(7, m.height/3))
	rows := m.alertHistoryDetailsRows(width)
	total := len(rows)
	start := min(h.detailsScroll, max(0, total-rowLimit))
	end := min(start+rowLimit, total)
	lines := make([]string, 0, rowLimit)
	for i := start; i < end; i++ {
		lines = append(lines, detailDialogRow(" "+rows[i]))
	}
	for len(lines) < min(rowLimit, total) {
		lines = append(lines, "")
	}
	meta := ""
	if rowLimit < total {
		meta = fmt.Sprintf("%d–%d/%d", start+1, end, total)
	}
	y := max(0, (m.height-rowLimit-3)/2)
	x := max(0, (m.width-width)/2)
	m.mouseDialog(x, y, width, len(lines), m.paneKey)
	return lipgloss.NewLayer(renderFrame("Alert history details", meta, lines, width, true, dialogSurface)).X(x).Y(y).Z(1)
}

func (m *Model) alertHistoryDetailsRows(width int) []string {
	h := &m.alertHistory
	inc := h.details
	start, end := h.rangeStartEnd()
	dated := start.UTC().Format("2006-01-02") != end.UTC().Format("2006-01-02")
	showPending := h.showPending

	var lines []string
	add := func(s string) { lines = append(lines, s) }

	// Overview
	add(title.Render("Overview"))
	add(detailField("Alert", ": ", alertValue(inc.Labels["alertname"]), true))
	add(detailField("Severity", ": ", alertValue(inc.Labels["severity"]), true))
	add(detailField("Current historical incident state", ": ", incidentStateLabel(inc, showPending), true))
	add(detailField("Pending start time", ": ", historyTime(inc.PendingAt, dated), false))
	add(detailField("Firing start time", ": ", historyTime(inc.FiringAt, dated), false))
	if inc.UnknownEnd {
		add(detailField("First uncertain observation", ": ", historyTime(inc.EndAt, dated), false))
	} else {
		add(detailField("Recovery time", ": ", historyTime(inc.EndAt, dated), false))
	}
	add(detailField("Pending duration", ": ", formatPendingDuration(inc, end, showPending), false))
	add(detailField("Firing duration", ": ", formatFiringDuration(inc, end), false))
	add(detailField("Began before selected range", ": ", boolStr(inc.StartedBeforeRange), false))
	add(detailField("Start uncertain (data gap)", ": ", boolStr(inc.UnknownStart), false))
	add(detailField("Active at end of range", ": ", boolStr(inc.EndAt.IsZero()), false))
	add(detailField("Unknown end / incomplete data", ": ", boolStr(inc.UnknownEnd), false))

	// Repeated occurrences
	occ := h.occurrenceCount(inc.Fingerprint)
	add("")
	add(title.Render("Repeated incidents"))
	add(detailField("Occurrences in range", ": ", fmt.Sprintf("%d", occ.total()), false))
	add(detailField("Firing incidents", ": ", fmt.Sprintf("%d", occ.firing), false))
	add(detailField("Pending-only incidents", ": ", fmt.Sprintf("%d", occ.pendingOnly), false))
	if occ.total() > 1 {
		add(detailMissing.Render(ui.Plain(inc.Labels["alertname"]) + " · " + fmt.Sprintf("%d occurrences in %s", occ.total(), m.historyRangeSpan())))
	}

	// Labels
	add("")
	add(title.Render("Labels"))
	if len(inc.Labels) == 0 {
		add(detailMissing.Render("—"))
	}
	for _, key := range slices.Sorted(maps.Keys(inc.Labels)) {
		add(detailField(key, ": ", inc.Labels[key], false))
	}

	// Historical context
	add("")
	add(title.Render("Historical context"))
	add(detailField("Selected historical range", ": ", m.historyRangeSpan(), false))
	add(detailField("Range start", ": ", alertTime(start), false))
	add(detailField("Range end", ": ", alertTime(end), false))
	add(detailField("Reconstruction resolution", ": ", resolutionText(h.datasetStep()), false))
	if h.dataset != nil {
		add(detailField("Dataset availability", ": ", availabilityText(h.dataset.Availability), false))
		for _, w := range h.dataset.Warnings {
			if strings.TrimSpace(w) != "" {
				add(detailWarning.Render("  " + ui.Plain(w)))
			}
		}
	}
	add(detailMissing.Render("Reconstructed transitions are observed/inferred from sampled data, not necessarily exact original evaluation timestamps."))

	// Rule information — only current rule info, never fabricated historical metadata.
	add("")
	add(title.Render("Rule information"))
	if match := m.cachedHistoricalRule(inc); match != nil {
		source := m.opt.Connection.RuleSources()[match.source]
		add(detailField("Current rule", ": ", match.rule.Name+" · "+match.group.Name+" · "+alertSourceName(source), false))
		add(detailField("Current expression", ": ", match.rule.Expression, false))
	} else {
		add(detailField("Current rule", ": ", "press r to look up the current rule", false))
	}
	add(detailMissing.Render("Historical ALERTS metrics do not carry annotations, receivers, generator URLs, or silence metadata."))
	add(detailField("Troubleshooting", ": ", "p scoped graph · P original expression · r current rule", false))

	var wrapped []string
	for _, line := range lines {
		wrapped = append(wrapped, wrappedStyled(line, width-4, true)...)
	}
	return wrapped
}

func boolStr(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func resolutionText(step time.Duration) string {
	if step <= 0 {
		return "—"
	}
	return formatDuration(step)
}

func availabilityText(a alerthistory.Availability) string {
	switch a {
	case alerthistory.NoActivity:
		return "no alert activity"
	case alerthistory.InsufficientData:
		return "historical metrics unavailable or insufficient"
	default:
		return "observed"
	}
}

func formatPendingDuration(inc alerthistory.Incident, rangeEnd time.Time, showPending bool) string {
	if !showPending || inc.PendingAt.IsZero() {
		return "—"
	}
	end := inc.FiringAt
	if end.IsZero() {
		end = inc.EndAt
	}
	if end.IsZero() {
		end = rangeEnd
	}
	duration := formatDuration(end.Sub(inc.PendingAt))
	if inc.StartBeforeRange(true) || inc.StartUncertain(true) {
		duration = "≥" + duration
	}
	if inc.FiringAt.IsZero() && inc.UnknownEnd {
		duration += "?"
	}
	return duration
}

func formatFiringDuration(inc alerthistory.Incident, rangeEnd time.Time) string {
	start := inc.FiringAt
	if start.IsZero() {
		return "—"
	}
	end := inc.EndAt
	if end.IsZero() {
		end = rangeEnd
	}
	var d string
	if end.After(start) {
		d = formatDuration(end.Sub(start))
	} else {
		d = formatDuration(0)
	}
	if inc.StartBeforeRange(false) || inc.StartUncertain(false) {
		d = "≥" + d
	}
	if inc.UnknownEnd {
		d += "?"
	}
	return d
}

func (h *alertHistoryState) datasetStep() time.Duration {
	if h.dataset == nil {
		return 0
	}
	return h.dataset.Step
}
