package app

import (
	tea "charm.land/bubbletea/v2"

	"promtui/internal/alerthistory"
)

// historical troubleshooting actions passed to navigateHistoricalAlert.
const (
	historicalActionGraph    = "p"
	historicalActionOriginal = "P"
	historicalActionRule     = "r"
)

// alertHistoryKey handles keys in History/Incidents modes. Current alerts keys
// are untouched. Overlays capture focus; text input is not intercepted.
func (m *Model) alertHistoryKey(k tea.KeyPressMsg) tea.Cmd {
	h := &m.alertHistory
	key := k.String()
	if k.Keystroke() == "alt+s" {
		key = "alt+s"
	}

	// historical search input capture
	if h.input.Focused() && !h.detailsOpen && !h.rangeOpen && !h.help {
		switch key {
		case "enter":
			if h.input.Value() != h.filter {
				h.filter = h.input.Value()
				h.resetScrollsKeepSelection()
				m.cancelHistoricalAlertNavigation()
			}
			h.input.Blur()
			h.rebuild()
		case "esc":
			h.input.Blur()
			h.input.SetValue(h.filter)
			h.rebuild()
		default:
			return m.alertHistoryEdit(k)
		}
		return nil
	}

	// overlay capture
	if h.detailsOpen {
		return m.alertHistoryDetailsKey(key)
	}
	if h.rangeOpen {
		return m.alertHistoryRangeKey(key)
	}
	if h.help {
		switch key {
		case "esc", "?":
			h.help = false
			h.helpScroll = 0
		case "up":
			h.helpScroll = max(0, h.helpScroll-1)
		case "down":
			h.helpScroll++
		case "pgup":
			h.helpScroll = max(0, h.helpScroll-m.height/2)
		case "pgdown":
			h.helpScroll += m.height / 2
		case "q":
			return m.act("quit", "", 0)
		}
		return nil
	}

	switch key {
	// mode switching
	case "H", "shift+h":
		return m.cycleAlertMode()
	case "I", "shift+i":
		m.toggleIgnoredAlerts()
	case "v":
		// toggle History/Incidents without re-querying
		if h.mode == alertModeHistory {
			return m.switchAlertMode(alertModeIncidents)
		}
		if h.mode == alertModeIncidents {
			return m.switchAlertMode(alertModeHistory)
		}

	// historical range
	case "t":
		m.openHistoryRange()

	// pending toggle
	case "space", " ", "spacebar":
		return m.toggleAlertHistoryPending()

	// explicit historical refresh
	case "R", "shift+r":
		return m.refreshAlertHistory()

	// historical search
	case "/":
		h.filterAnchor = h.filter
		h.input.SetValue(h.filter)
		h.input.CursorEnd()
		return h.input.Focus()

	// historical troubleshooting (list + details)
	case "p":
		return m.navigateHistorical(historicalActionGraph)
	case "P", "shift+p":
		return m.navigateHistorical(historicalActionOriginal)
	case "r":
		// historical refresh is R; r resolves the corresponding rule.
		return m.navigateHistorical(historicalActionRule)

	// selection
	case "up":
		m.moveHistorySelection("up", 1)
	case "down":
		m.moveHistorySelection("down", 1)
	case "[", "]":
		return m.jumpHistoryEndpoint(key == "]")
	case "pgup":
		m.moveHistorySelection("pgup", m.alertPage())
	case "pgdown":
		m.moveHistorySelection("pgdown", m.alertPage())
	case "home":
		if h.mode == alertModeIncidents {
			h.incidentRow = 0
		} else {
			h.historyRow = 0
		}
		m.onSelectionChanged()
	case "end":
		// jump quickly to newest events / last row
		if h.mode == alertModeIncidents {
			h.incidentRow = max(0, len(h.incidentRows)-1)
		} else {
			h.historyRow = max(0, len(h.events)-1)
		}
		m.onSelectionChanged()

	// incident sorting (Incidents view; existing table convention)
	case "s":
		if h.mode == alertModeIncidents && len(h.incidentRows) > 0 {
			h.incidentSort = nextViewSort(historyIncidentSorts, h.incidentSort)
			h.sortIncidentRows()
			h.clampSelection()
		}

	// details
	case "enter":
		m.openAlertHistoryDetails()

	// label copy (existing label-copy functionality)
	case "y":
		if inc, ok := m.selectedHistoryIncident(); ok {
			return copyText(alertLabelText(inc.Labels))
		}

	// help
	case "?":
		h.help = true
		h.helpScroll = 0

	// cancel in-flight historical navigation; doesn't leave mode
	case "esc":
		m.cancelHistoricalAlertNavigation()

	case "q":
		return m.act("quit", "", 0)

	case "alt+s":
		// shell-level Alt+S handles Alerts status; harmless here.
	}

	return nil
}

func (m *Model) jumpHistoryEndpoint(end bool) tea.Cmd {
	h := &m.alertHistory
	if h.mode != alertModeHistory || h.historyRow >= len(h.events) {
		return nil
	}
	event := h.events[h.historyRow]
	span := h.eventSpans[event.Incident]
	if end {
		if !h.events[span.last].kind.isEnd() {
			m.historyNavigation.status = "This incident has no end event in the selected range"
			return nil
		}
		return m.selectHistoryRow(span.last, false)
	}
	return m.selectHistoryRow(span.first, false)
}

func (h *alertHistoryState) resetScrollsKeepSelection() {
	h.historyScroll = 0
	h.incidentScroll = 0
	h.historyRow = 0
	h.incidentRow = 0
}

func (m *Model) alertHistoryEdit(msg tea.Msg) tea.Cmd {
	h := &m.alertHistory
	before := h.input.Value()
	input, cmd := h.input.Update(msg)
	h.input = input
	if h.input.Value() != before {
		// live filtering; recompute layout once per change (not per render)
		h.rebuild()
		m.cancelHistoricalAlertNavigation()
	}
	return cmd
}

func (m *Model) navigateHistorical(action string) tea.Cmd {
	inc, ok := m.selectedHistoryIncident()
	if !ok {
		return nil
	}
	start, end := m.alertHistory.rangeStartEnd()
	return m.navigateHistoricalAlert(action, inc, start, end)
}

func (m *Model) selectedHistoryIncident() (alerthistory.Incident, bool) {
	h := &m.alertHistory
	// prefer explicit shared selection, fall back to current row
	if h.selectedIncident != "" {
		if idx := incidentIndexByID(h.incidentRows, h.selectedIncident); idx >= 0 {
			return h.incidentRows[idx], true
		}
	}
	if h.mode == alertModeIncidents {
		if h.incidentRow >= 0 && h.incidentRow < len(h.incidentRows) {
			return h.incidentRows[h.incidentRow], true
		}
	} else {
		if h.historyRow >= 0 && h.historyRow < len(h.events) {
			ev := h.events[h.historyRow]
			if ev.Incident >= 0 && ev.Incident < len(h.filtered) {
				return h.filtered[ev.Incident], true
			}
		}
	}
	// fall back to filtered-set incident ID match
	if h.selectedIncident != "" {
		for _, inc := range h.filtered {
			if inc.ID == h.selectedIncident {
				return inc, true
			}
		}
	}
	return alerthistory.Incident{}, false
}

// mouse selection helpers
func (m *Model) selectHistoryRow(i int, open bool) tea.Cmd {
	h := &m.alertHistory
	if i < 0 || i >= len(h.events) {
		return nil
	}
	h.historyRow = i
	m.onSelectionChanged()
	if open {
		m.openAlertHistoryDetails()
	}
	return nil
}

func (m *Model) selectIncidentRow(i int, open bool) tea.Cmd {
	h := &m.alertHistory
	if i < 0 || i >= len(h.incidentRows) {
		return nil
	}
	h.incidentRow = i
	h.selectedIncident = h.incidentRows[i].ID
	m.onSelectionChanged()
	if open {
		m.openAlertHistoryDetails()
	}
	return nil
}

func (m *Model) moveHistorySelection(key string, page int) {
	h := &m.alertHistory
	if h.mode == alertModeIncidents {
		h.moveIncidents(key, page)
	} else {
		h.moveHistory(key, page)
	}
	m.onSelectionChanged()
}

func (m *Model) onSelectionChanged() {
	h := &m.alertHistory
	if h.mode == alertModeHistory {
		h.syncSelectedFromEvent()
	} else if h.mode == alertModeIncidents && h.incidentRow >= 0 && h.incidentRow < len(h.incidentRows) {
		h.selectedIncident = h.incidentRows[h.incidentRow].ID
	}
	// selection changed → cancel in-flight historical navigation
	m.cancelHistoricalAlertNavigation()
}

func (h *alertHistoryState) moveHistory(key string, page int) {
	n := len(h.events)
	switch key {
	case "up":
		h.historyRow = max(0, h.historyRow-1)
	case "down":
		h.historyRow = min(n-1, h.historyRow+1)
	case "pgup":
		h.historyRow = max(0, h.historyRow-page)
	case "pgdown":
		h.historyRow = min(n-1, h.historyRow+page)
	case "home":
		h.historyRow = 0
	case "end":
		h.historyRow = max(0, n-1)
	}
	if h.historyRow < 0 {
		h.historyRow = 0
	}
}

func (h *alertHistoryState) moveIncidents(key string, page int) {
	n := len(h.incidentRows)
	switch key {
	case "up":
		h.incidentRow = max(0, h.incidentRow-1)
	case "down":
		h.incidentRow = min(n-1, h.incidentRow+1)
	case "pgup":
		h.incidentRow = max(0, h.incidentRow-page)
	case "pgdown":
		h.incidentRow = min(n-1, h.incidentRow+page)
	}
	if h.incidentRow < 0 {
		h.incidentRow = 0
	}
}
