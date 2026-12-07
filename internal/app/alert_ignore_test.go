package app

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"promtui/internal/alerthistory"
	"promtui/internal/config"
)

func TestIgnoredAlertNamesAcrossAlertModes(t *testing.T) {
	const noisy = "PostgresqlHighRollbackRate"
	m := New(Options{Connection: config.Connection{AlertmanagerURL: "http://example.test"}, IgnoredAlertNames: []string{noisy}}, nil)
	m.activeTab = alertsTab
	now := time.Now()
	a, h := &m.alerts, &m.alertHistory
	for _, name := range []string{noisy, noisy + "Extra", "Other"} {
		a.rows = append(a.rows, newAlertRow("demo", testAlert(name, name, "warning", "active", now)))
	}
	a.lastOK = now
	a.filter, h.filter = "Postgresql", "Postgresql"
	h.dataset = &alerthistory.Dataset{Start: now.Add(-time.Hour), End: now, Incidents: []alerthistory.Incident{
		{ID: "ignored", Labels: map[string]string{"alertname": noisy}, FiringAt: now.Add(-time.Minute), EndAt: now},
		{ID: "visible", Labels: map[string]string{"alertname": noisy + "Extra"}, FiringAt: now.Add(-time.Minute)},
		{ID: "other", Labels: map[string]string{"alertname": "Other"}, FiringAt: now.Add(-time.Minute)},
	}}
	a.rebuild("", 0, now)
	h.rebuild()
	if len(h.events) != 1 || len(h.incidentRows) != 1 || h.incidentRows[0].ID != "visible" ||
		len(a.visible) != 1 || a.visible[0].Labels["alertname"] != noisy+"Extra" || a.counts.total != 2 {
		t.Fatal("exact ignore list should hide only the exact name and its complete lifecycle")
	}
	current := m.View().Content
	if !strings.Contains(current, "1 ignored") || !strings.Contains(current, "Show ignored") {
		t.Fatalf("missing ignore status or shortcut: %s", current)
	}
	dataset := h.dataset
	currentID, historyID := a.requestID, h.requestID
	press(m, 'I')
	if !m.ignoredAlerts.show || len(a.visible) != 2 || len(h.incidentRows) != 2 || len(h.events) != 3 {
		t.Fatal("toggle should reveal ignored rows while retaining both searches")
	}
	press(m, 'H', 'v', 'I')
	if m.ignoredAlerts.show || len(a.visible) != 1 || len(h.incidentRows) != 1 || len(h.events) != 1 ||
		h.dataset != dataset || a.requestID != currentID || h.requestID != historyID {
		t.Fatal("Incidents toggle did not share the filter and reuse loaded snapshots")
	}
	press(m, '/', 'I')
	if m.ignoredAlerts.show || !strings.HasSuffix(h.input.Value(), "I") {
		t.Fatal("toggle intercepted text input")
	}
	press(m, tea.KeyEsc)
}
