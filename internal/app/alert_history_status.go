package app

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"promtui/internal/alerthistory"
	"promtui/internal/ui"
)

func (m *Model) alertHistoryBase() string {
	h := &m.alertHistory
	parts := []string{}
	if h.showPending {
		parts = append(parts, "Pending: on")
	} else {
		parts = append(parts, "Pending: off")
	}
	if h.dataset != nil {
		parts = append(parts, "Range: "+m.historyRangeSpan())
	} else {
		parts = append(parts, "Range: "+h.rangeLabel())
	}
	if !h.loadedAt.IsZero() {
		parts = append(parts, "updated "+h.loadedAt.In(m.opt.Location).Format("15:04:05 MST"))
	}
	if h.mode == alertModeHistory {
		parts = append(parts, "H to switch")
	}
	return strings.Join(parts, " · ")
}

func (m *Model) alertHistoryErrorStatus() string {
	h := &m.alertHistory
	if h.err == nil {
		return ""
	}
	kind := "History query failed"
	switch h.errKind {
	case historyErrTransport:
		kind = "Historical data unavailable (backend unreachable or timed out)"
	case historyErrAPI:
		kind = "Historical query failed (backend returned an error)"
	}
	msg := kind + ": " + h.err.Error()
	if h.dataset != nil {
		msg += " · showing previously loaded data"
	}
	if strings.Contains(h.err.Error(), context.Canceled.Error()) {
		return "History request cancelled"
	}
	return ui.Plain(msg)
}

func (m *Model) alertHistoryErrorRows() []string {
	return paneErrorRows(m.width-4, m.alertHistoryErrorStatus(), "")
}

// alertHistoryEmptyText distinguishes no-activity from insufficient/unavailable data.
func (m *Model) alertHistoryEmptyText() string {
	h := &m.alertHistory
	if h.dataset == nil {
		if h.err != nil {
			return m.alertHistoryErrorStatus()
		}
		return "No historical data loaded."
	}
	switch h.dataset.Availability {
	case alerthistory.InsufficientData:
		return "Historical metrics are unavailable or insufficient to establish activity in this range. " +
			"This does not mean no incidents occurred."
	case alerthistory.NoActivity:
		return "No alert activity in this range."
	default:
		if len(h.filtered) == 0 {
			return "No matching incidents in range."
		}
		return "No alert activity in this range."
	}
}

func (h *alertHistoryState) historySearchCursor(width int) *tea.Cursor {
	if c := h.input.Cursor(); c != nil {
		return nativeCursor(1+c.X, 3)
	}
	return nil
}

func (m *Model) alertHistoryHeading() string {
	h := &m.alertHistory
	mode := "History"
	if h.mode == alertModeIncidents {
		mode = "Incidents"
	}
	pending := "off"
	if h.showPending {
		pending = "on"
	}
	rangeStr := h.rangeLabel()
	// include date when range crosses midnight / multi-day
	if h.dataset != nil {
		rangeStr = m.historyRangeSpan()
	}
	parts := []string{"Alerts", mode, "Range: " + rangeStr, "Pending: " + pending}
	if h.filter != "" {
		parts = append(parts, "Filter: "+ui.Plain(h.filter))
	}
	return strings.Join(parts, " | ")
}

func (m *Model) alertHistoryFooter() string {
	h := &m.alertHistory
	back := "Esc Cancel"
	switch {
	case h.detailsOpen:
		hints := []string{"p Graph", "P Original", "r Rule", "y Copy labels", "↑↓ Scroll"}
		return m.formatFooter(hints, "Esc Close", "   ")
	case h.rangeOpen && h.customMode:
		return m.formatFooter([]string{"Type time", "Tab Field", "Enter Apply", "Esc Back"}, "", "  ")
	case h.rangeOpen:
		return m.formatFooter([]string{"↑↓ Select", "Enter Apply"}, "Esc Cancel", "   ")
	case h.help:
		return m.formatFooter([]string{"↑↓ Scroll"}, "Esc Close", "   ")
	case h.input.Focused():
		hints := []string{"Enter Apply", "Esc Cancel"}
		return m.formatFooter(hints, back, "   ")
	}
	hints := []string{"H Mode", "v View", "t Range", "space Pending", "R Refresh", "/ Filter", "Enter Details", "p Graph", "P Original", "r Rule"}
	if len(m.ignoredAlerts.names) > 0 {
		hints = append([]string{m.ignoredAlertsHint()}, hints...)
	}
	if h.mode == alertModeIncidents {
		hints = append(hints, "s Sort")
	} else {
		hints = append([]string{"[ Start", "] End"}, hints...)
	}
	hints = append(hints, "y Copy", "? Help", "q Quit")
	return m.formatFooter(hints, "", "   ")
}
