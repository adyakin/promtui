package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
	"promtui/internal/api"
	"promtui/internal/config"
)

func TestHistoricalRuleMatchUsesHistoricalLabels(t *testing.T) {
	first := &api.Rules{Groups: []api.RuleGroup{
		{Name: "other", Rules: []api.Rule{{Name: "Down", Type: api.AlertingRule, Expression: "other"}}},
		{Name: "nodes", Rules: []api.Rule{
			{Name: "Down", Type: api.RecordingRule, Expression: "recording"},
			{Name: "Down", Type: api.AlertingRule, Expression: "other_tenant", Labels: map[string]string{"tenant": "red"}},
		}},
	}}
	second := &api.Rules{Groups: []api.RuleGroup{
		{Name: "nodes", Labels: map[string]string{"tenant": "red"}, Rules: []api.Rule{
			{Name: "Down", Type: api.AlertingRule, Expression: "target", Labels: map[string]string{"tenant": "blue", "site": "{{ $labels.site }}"}},
		}},
	}}
	incident := alerthistory.Incident{Labels: map[string]string{
		"alertname": "Down", "alertgroup": "nodes", "tenant": "blue", "site": "test",
	}}
	got := matchHistoricalRules([]*api.Rules{first, second}, incident)
	if len(got) != 1 || got[0].source != 1 || got[0].rule.Expression != "target" {
		t.Fatalf("want current rule without requiring an active instance, got %+v", got)
	}
}

func TestHistoricalRulePickerAndCancelledLookup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var expression string
		switch r.URL.Path {
		case "/east/api/v1/rules":
			expression = "  east > 4  "
		case "/west/api/v1/rules":
			expression = "  west > 9  "
		default:
			t.Errorf("unexpected Rules API path: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := fmt.Fprintf(w, `{"status":"success","data":{"groups":[{"name":"nodes","rules":[{"name":"Down","type":"alerting","query":%q}]}]}}`, expression); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	m := New(Options{Mouse: true, Connection: config.Connection{Name: "cluster", URL: server.URL, VMAlert: []config.RuleSource{
		{Name: "east region", URL: server.URL + "/east"},
		{Name: "west region", URL: server.URL + "/west"},
	}}}, nil)
	m.resize(98, 25)
	m.activeTab = alertsTab
	start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	incident := alerthistory.Incident{
		Fingerprint: "down", Labels: map[string]string{"alertname": "Down"}, FiringAt: start, EndAt: end,
	}

	stale := m.navigateHistoricalAlert("P", incident, start, end)()
	m.cancelHistoricalAlertNavigation()
	m.Update(stale)
	if m.historyNavigation.picker != nil {
		t.Fatal("cancelled lookup opened a picker")
	}

	m.Update(m.navigateHistoricalAlert("P", incident, start, end)())
	if m.historyNavigation.picker == nil {
		t.Fatal("multiple rules did not prompt for a choice")
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "east region") || !strings.Contains(view, "west region") {
		t.Fatalf("picker does not display configured sources:\n%s", view)
	}
	for _, hit := range m.mouse.hits {
		if hit.id.list == "historical rules" && hit.id.item == "1" {
			mouse := tea.MouseClickMsg{X: hit.box.Min.X, Y: hit.box.Min.Y, Button: tea.MouseLeft}
			m.Update(mouse)
			m.Update(mouse)
			break
		}
	}
	if m.activeTab != promQLTab || m.editor.Value() != "  west > 9  " || m.queryPhase != queryReady {
		t.Fatalf("source chooser did not load the exact chosen expression without running: %q", m.editor.Value())
	}

	m.activeTab = alertsTab
	m.Update(m.navigateHistoricalAlert("r", incident, start, end)())
	press(m, tea.KeyDown, tea.KeyEnter)
	selected := m.rules.selection()
	if m.activeTab != rulesTab || selected == nil || selected.rule == nil || selected.source.Name != "west region" {
		t.Fatalf("Rules navigation did not select the chosen source: %+v", selected)
	}
}

func TestHistoricalGraphRangeUsesIncidentAndHistoricalEnd(t *testing.T) {
	start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	firing := start.Add(3 * time.Hour)
	end := firing.Add(25 * time.Minute)
	incident := alerthistory.Incident{FiringAt: firing, EndAt: end}
	window, graphEnd := historicalGraphRange(incident, start, start.Add(8*time.Hour))
	if window != 85*time.Minute || !graphEnd.Equal(end.Add(30*time.Minute)) {
		t.Fatalf("recovered window: %s ending %s", window, graphEnd)
	}
	incident.EndAt = time.Time{}
	window, graphEnd = historicalGraphRange(incident, start, end)
	if window != time.Hour || !graphEnd.Equal(end) {
		t.Fatalf("open incident extended past its historical range: %s ending %s", window, graphEnd)
	}
}
