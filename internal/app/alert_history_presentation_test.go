package app

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
	"promtui/internal/config"
)

func TestHistoryHighlightsAndJumpsWithinOneIncident(t *testing.T) {
	m := New(Options{}, nil)
	m.resize(90, 12)
	m.activeTab = alertsTab
	h := &m.alertHistory
	h.mode = alertModeHistory
	at := time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC)
	h.dataset = &alerthistory.Dataset{Start: at, End: at.Add(time.Hour), Incidents: []alerthistory.Incident{
		{ID: "one", Fingerprint: "same", Labels: map[string]string{"alertname": "Repeat"}, FiringAt: at, EndAt: at.Add(15 * time.Minute)},
		{ID: "other", Labels: map[string]string{"alertname": "Overlap"}, FiringAt: at.Add(time.Minute), EndAt: at.Add(5 * time.Minute)},
		{ID: "two", Fingerprint: "same", Labels: map[string]string{"alertname": "Repeat"}, FiringAt: at.Add(30 * time.Minute)},
	}}
	h.rebuild()
	m.selectHistoryRow(0, false)

	// Use a taller viewport first to check the whole path and the reused lane.
	body := make([]string, 10)
	m.renderTimelineBody(body, 88, false, 10)
	for _, row := range []int{3, 6} {
		if !strings.Contains(body[row], "\x1b[1") {
			t.Errorf("matching event row %d lacks emphasis: %q", row, body[row])
		}
	}
	if !strings.Contains(body[4], "┃") || !strings.Contains(body[3], "◉") || !strings.Contains(body[6], "◎") ||
		strings.Contains(body[7], "◉") || strings.Contains(body[7], "┃") {
		t.Fatalf("path must highlight one incident, not its reused lane: %q", body)
	}

	press(m, ']')
	if h.historyRow != 3 || h.selectedIncident != "one" {
		t.Fatalf("jump selected another incident: row %d, %s", h.historyRow, h.selectedIncident)
	}
	m.View()
	if h.historyScroll == 0 {
		t.Fatal("jump did not scroll the end into view")
	}
	press(m, '[')
	if h.historyRow != 0 {
		t.Fatalf("jump back landed on row %d", h.historyRow)
	}
	m.selectHistoryRow(4, false)
	press(m, ']')
	if h.historyRow != 4 || !strings.Contains(m.historyNavigation.status, "no end event") {
		t.Fatal("open incident did not explain why it has no end row")
	}
	press(m, '/', ']', '[')
	if !h.input.Focused() || h.input.Value() != "][" {
		t.Fatalf("jump keys were intercepted while searching: %q", h.input.Value())
	}
	press(m, tea.KeyEsc)
}

func TestHistoryOverflowFocusDoesNotReplaceOtherEvent(t *testing.T) {
	event := historyEvent{lane: historyOverflowLane, kind: historyEventResolved}
	path := ansi.Strip(renderHistoryGraph(event, 6, historyRowFocus{lane: historyOverflowLane}))
	if !strings.HasSuffix(path, "+┃") {
		t.Fatalf("unrelated overflow event lost its marker: %q", path)
	}
	end := ansi.Strip(renderHistoryGraph(event, 6, historyRowFocus{lane: historyOverflowLane, related: true}))
	if !strings.HasSuffix(end, "◎ ") {
		t.Fatalf("selected overflow incident lost its end marker: %q", end)
	}
}

func TestHistoryCustomColumnsAndSemanticCells(t *testing.T) {
	service := config.Column{Field: "labels.servicename", Title: "Service", Width: 12}
	inc := alerthistory.Incident{FiringAt: time.Unix(1, 0), Labels: map[string]string{
		"servicename": "public-api", "instance": "not-displayed", "severity": "critical",
	}}
	timeline := historyTimelineColumns(96, false, []config.Column{service}, time.UTC)
	event := historyEvent{kind: historyEventFiring, At: inc.FiringAt}
	if !strings.Contains(timeline.header(), "Service") ||
		!strings.Contains(timeline.eventRow(event, inc, historyRowFocus{lane: -1}), "public-api") ||
		strings.Contains(timeline.header(), "Instance") {
		t.Fatal("timeline configuration did not replace the instance column")
	}
	cols := incidentColumns(85, false, []config.Column{
		{Field: "state"}, service, {Field: "labels.severity", Title: "Priority"},
	})
	for _, selected := range []bool{false, true} {
		row := incidentRow(inc, cols, 85, false, time.Unix(20, 0), 1, selected, false, time.UTC)
		text := ansi.Strip(row)
		if !strings.Contains(text, "FIRING AT RANGE END") || !strings.Contains(text, "public-api") || ansi.StringWidth(row) != 85 {
			t.Fatalf("incorrect incident row: %q", row)
		}
		for _, cell := range []string{"FIRING AT RANGE END", "critical"} {
			if !strings.Contains(row, strings.TrimRight(historyTableCell(cell, len(cell), selected, statusRed), " ")) {
				t.Fatalf("semantic tint missing from %s: %q", cell, row)
			}
		}
		if strings.Contains(row, historyTableCell("public-api", len("public-api"), selected, statusRed)) {
			t.Fatal("severity/state color leaked to another cell")
		}
	}
	inc.EndAt = time.Unix(5, 0)
	row := incidentRow(inc, cols, 85, false, time.Unix(20, 0), 1, false, false, time.UTC)
	if !strings.Contains(row, historyTableCell("OK", 2, false, statusGreen)) {
		t.Fatalf("recovered state is not green: %q", row)
	}
}
