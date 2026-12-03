package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/api"
	"promtui/internal/config"
)

func alertAction(m *Model, key rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
	return cmd
}

func TestVMAlertNavigation(t *testing.T) {
	const original = "  up{job=\"nodes\"}\n\t== 0  "
	active := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	var alertRequests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/east/vmalert/api/v1/alert":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/west/vmalert/api/v1/alert":
			alertRequests.Add(1)
			fmt.Fprintf(w, `{"group_id":"2485214638202814937","id":"4564276932026302966","rule_id":"3452656140727507818","activeAt":%q,"expression":%q}`, active.Format(time.RFC3339), original)
		case "/west/vmalert/api/v1/rules":
			fmt.Fprint(w, `{"status":"success","data":{"groups":[{"id":"2485214638202814937","name":"nodes","rules":[
				{"type":"alerting","name":"NodeDown","id":"3452656140727507819","query":"up{job=\"nodes\"} == 0"},
				{"type":"alerting","name":"NodeDown","id":"3452656140727507818","query":"up{job=\"nodes\"} == 0","labels":{"severity":"critical","team":"oncall"}}
			]}]}}`)
		case "/select/0/prometheus/api/v1/query":
			if r.FormValue("time") != active.UTC().Format(time.RFC3339) || r.FormValue("query") != `up{job="nodes"}` {
				t.Errorf("wrong activation probe: %v", r.Form)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"nodes","instance":"node-1"},"value":[100,"0"]}]}}`)
		case "/select/0/prometheus/api/v1/query_range":
			start, err := time.Parse(time.RFC3339Nano, r.FormValue("start"))
			if err != nil || start.After(active.Add(-time.Hour)) || time.Since(start) > 24*time.Hour ||
				!strings.Contains(r.FormValue("query"), `instance="node-1"`) || strings.Contains(r.FormValue("query"), "==") {
				t.Errorf("wrong graph request: %v", r.Form)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"instance":"node-1"},"values":[[98,"1"],[100,"0"]]}]}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	m := New(Options{Graphics: true, Timeout: time.Second, Limit: 20, Connection: config.Connection{
		URL: srv.URL + "/select/0/prometheus", InsecureSkipVerify: true,
		VMAlert: []config.RuleSource{{Name: "east", URL: srv.URL + "/east/vmalert"}, {Name: "west", URL: srv.URL + "/west/vmalert"}},
	}}, nil)
	const ids = "?group_id=2485214638202814937&alert_id=4564276932026302966"
	press(m, '1')
	addAlertWithGenerator(m, "http://deb:6403/advertised/alert"+ids)
	row := &m.alerts.rows[0]
	row.Labels["instance"], row.Labels["job"] = "node-1", "nodes"
	m.alerts.filter = "NodeDown"
	m.alerts.rebuild(row.id, 0, time.Now())
	selection := m.alerts.selection()

	press(m, tea.KeyEnter)
	cmd := alertAction(m, 'p')
	if m.activeTab != alertsTab || m.alertNavigation.cancel == nil || alertRequests.Load() != 0 ||
		!strings.Contains(m.alerts.detailStatus, "Resolving") {
		t.Fatal("navigation did not defer network I/O")
	}
	_, cont := m.Update(cmd())
	if m.alertNavigation.picker != nil || cont == nil {
		t.Fatal("single match should continue without a picker")
	}
	_, run := m.Update(cont())
	if m.activeTab != promQLTab || !m.opt.Ranged || m.opt.Window != 6*time.Hour || m.queryPhase != queryRunning || !m.graphView() {
		t.Fatal("p did not start a historical graph on PromQL")
	}
	m.Update(run())
	if !m.chart.enabled || len(m.table.Rows) != 1 || m.table.Rows[0].Samples[0].Value != 1 ||
		!strings.Contains(m.notice, "Scoped by instance, job · Threshold removed") ||
		!strings.Contains(m.notice, "source unavailable") {
		t.Fatalf("graph did not retain healthy values or transformation feedback: %s", m.notice)
	}

	press(m, '1', tea.KeyEnter)
	if m.alerts.selection() != selection || m.alerts.filter != "NodeDown" {
		t.Fatal("navigation changed the alert selection or search")
	}
	_, cont = m.Update(alertAction(m, 'P')())
	m.Update(cont())
	if m.activeTab != promQLTab || m.editor.Value() != original || alertRequests.Load() != 2 || m.queryPhase != querySucceeded {
		t.Fatalf("P did not re-resolve and preserve the exact query: %q", m.editor.Value())
	}
	pressAlt(m, '1')
	press(m, tea.KeyEnter)
	_, cont = m.Update(alertAction(m, 'r')())
	m.Update(cont())
	node := m.rules.selection()
	if m.activeTab != rulesTab || node == nil || node.rule == nil || node.rule.ID != "3452656140727507818" || node.source.Name != "west" {
		t.Fatalf("not on the exact generating rule: %+v", node)
	}
}

func TestAlertNavigationIgnoresSupersededMessages(t *testing.T) {
	conn := config.Connection{Name: "one", URL: "https://unused.example"}
	next := config.Connection{Name: "two", URL: "https://other.example"}
	m := New(Options{Connection: conn, Connections: []config.Connection{conn, next}}, nil)
	press(m, '1')
	addAlertWithGenerator(m, "https://unused.example/graph?g0.expr=up")
	press(m, tea.KeyEnter)
	alertAction(m, 'p')
	stale := alertNavigationDone{serial: m.alertNavigation.serial, action: "P", meta: api.VMAlert{Expression: "stale"}}
	alertAction(m, 'p')
	m.Update(stale)
	if m.activeTab != alertsTab || m.alertNavigation.cancel == nil {
		t.Fatal("superseded response changed tabs or cancelled current navigation")
	}
	stale.serial = m.alertNavigation.serial
	press(m, 'c', tea.KeyDown, tea.KeyEnter)
	m.Update(stale)
	if m.opt.Connection.Name != "two" || m.activeTab != alertsTab || m.alertNavigation.cancel != nil || m.editor.Value() != "" {
		t.Fatal("response applied after connection switch")
	}
}

func TestUnresolvedVMAlertDoesNotUseCachedRuleInstance(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	m := New(Options{Connection: config.Connection{
		VMAlert: []config.RuleSource{{Name: "rules", URL: srv.URL + "/vmalert"}},
	}}, nil)
	press(m, '1')
	addAlertWithGenerator(m, srv.URL+"/vmalert/alert?group_id=2&alert_id=4")
	rule := api.Rule{Name: "NodeDown", Type: api.AlertingRule, Expression: "up == 0", Alerts: []api.RuleAlert{{ID: "4"}}}
	m.rules.sources[0].data = &api.Rules{Groups: []api.RuleGroup{{ID: "2", Rules: []api.Rule{rule}}}}
	press(m, tea.KeyEnter)
	m.Update(alertAction(m, 'P')())
	if m.activeTab != alertsTab || !strings.Contains(m.alerts.detailStatus, "alert not found") {
		t.Fatal("source without the alert unexpectedly opened a cached expression")
	}
}

func TestVMAlertSourcePicker(t *testing.T) {
	const ids = "?group_id=2&alert_id=4"
	for _, tc := range []struct {
		name, eastExpr, westExpr string
		key                      rune
		missingRule              bool
	}{
		{"identical expressions", "up", "up", 'P', false},
		{"original expression", "up", "west_metric == 0", 'P', false},
		{"scoped query", "up", "west_metric == 0", 'p', false},
		{"rule", "up", "west_metric == 0", 'r', false},
		{"missing rule", "up", "west_metric == 0", 'r', true},
		{"escape", "up", "up", tea.KeyEsc, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eastRequested, westRequested := make(chan struct{}), make(chan struct{})
			var generatorRequests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/east/api/v1/alert", "/west/api/v1/alert":
					if r.URL.RawQuery != "alert_id=4&group_id=2" {
						t.Errorf("unexpected IDs: %v", r.URL)
					}
					expression, rule := tc.eastExpr, "11"
					if strings.HasPrefix(r.URL.Path, "/east") {
						close(eastRequested)
						select {
						case <-westRequested:
						case <-r.Context().Done():
							t.Error("second source was not queried in parallel")
							return
						}
					} else {
						close(westRequested)
						select {
						case <-eastRequested:
						case <-r.Context().Done():
							t.Error("first source was not queried in parallel")
							return
						}
						expression, rule = tc.westExpr, "12"
					}
					fmt.Fprintf(w, `{"name":"NodeDown","group_id":"2","id":"4","rule_id":%q,"expression":%q}`, rule, expression)
				case "/west/api/v1/rules":
					if tc.missingRule {
						fmt.Fprint(w, `{"status":"success","data":{"groups":[]}}`)
						return
					}
					fmt.Fprintf(w, `{"status":"success","data":{"groups":[{"id":"2","name":"nodes","rules":[{"type":"alerting","name":"NodeDown","id":"12","query":%q}]}]}}`, tc.westExpr)
				case "/api/v1/query":
					fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
				default:
					generatorRequests.Add(1)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			m := New(Options{Mouse: true, Timeout: time.Second, Connection: config.Connection{
				URL: srv.URL, AlertmanagerURL: srv.URL,
				VMAlert: []config.RuleSource{{Name: "east", URL: srv.URL + "/east"}, {URL: srv.URL + "/west"}},
				Targets: []config.TargetSource{{Name: "not vmalert", URL: srv.URL + "/vmagent"}},
			}}, nil)
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
			press(m, '1')
			generator := srv.URL + "/unconfigured/alert" + ids
			if tc.key == 'r' {
				generator = srv.URL + "/east/alert" + ids // Matching the first source must still query the second.
			}
			addAlertWithGenerator(m, generator)
			press(m, tea.KeyEnter, tea.KeyDown)
			detail, offset := m.alerts.detail, m.alerts.offset
			action := tc.key
			if action == tea.KeyEsc {
				action = 'P'
			}
			m.Update(alertAction(m, action)())
			p := m.alertNavigation.picker
			screen := ansi.Strip(m.View().Content)
			east, west := strings.Index(screen, "NodeDown · east"), strings.Index(screen, "NodeDown · "+srv.URL+"/west")
			if p == nil || !strings.Contains(screen, "Select vmalert source") || east < 0 || west <= east ||
				p.result.matches[0].index != 0 || p.result.matches[1].index != 1 || generatorRequests.Load() != 0 {
				t.Fatalf("unexpected picker or request:\n%s", screen)
			}
			press(m, '0', 'P')
			if m.activeTab != alertsTab || m.alertNavigation.picker != p {
				t.Fatal("shortcut escaped the picker")
			}
			if tc.key == tea.KeyEsc {
				press(m, tea.KeyEsc)
				if m.alertNavigation.picker != nil || m.alerts.dialog != alertDetails ||
					!sameAlertNavigation(m.alerts.detail, detail) || m.alerts.offset != offset {
					t.Fatal("Escape did not restore Alert Details")
				}
				return
			}
			var next tea.Cmd
			if tc.key == 'r' {
				for _, hit := range m.mouse.hits {
					if hit.id == (mouseID{"vmalert sources", "1"}) {
						click := clickAt(hit.box.Min.X, hit.box.Min.Y)
						m.Update(click)
						_, next = m.Update(click)
						break
					}
				}
			} else {
				press(m, tea.KeyDown)
				_, next = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			if m.alertNavigation.picker != nil || next == nil {
				t.Fatal("selection did not continue navigation")
			}
			m.Update(next())
			switch tc.key {
			case 'r':
				if tc.missingRule {
					if m.activeTab != alertsTab || !strings.Contains(m.alerts.detailStatus, "Exact generating rule unavailable") {
						t.Fatalf("missing rule lost its source context: %q", m.alerts.detailStatus)
					}
					return
				}
				node := m.rules.selection()
				if m.activeTab != rulesTab || node == nil || node.rule == nil || node.rule.ID != "12" || node.source.URL != srv.URL+"/west" {
					t.Fatalf("not on the selected source's generating rule: %+v", node)
				}
			case 'P':
				if m.activeTab != promQLTab || m.editor.Value() != tc.westExpr {
					t.Fatalf("unexpected original expression: %q", m.editor.Value())
				}
			case 'p':
				if m.activeTab != promQLTab || !m.opt.Ranged || !strings.Contains(m.editor.Value(), "west_metric") {
					t.Fatalf("unexpected graph expression: %q", m.editor.Value())
				}
			}
		})
	}
}

func TestVMAlertWaitsForTimedOutSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow/api/v1/alert":
			<-r.Context().Done()
		case "/healthy/api/v1/alert":
			fmt.Fprint(w, `{"group_id":"2","id":"4","rule_id":"12","expression":"up"}`)
		default:
			t.Errorf("unexpected request: %v", r.URL)
		}
	}))
	defer srv.Close()
	m := New(Options{Timeout: 250 * time.Millisecond, Connection: config.Connection{
		VMAlert: []config.RuleSource{{URL: srv.URL + "/slow"}, {URL: srv.URL + "/healthy"}},
	}}, nil)
	press(m, '1')
	addAlertWithGenerator(m, "http://deb:6403/alert?group_id=2&alert_id=4")
	press(m, tea.KeyEnter)
	_, cont := m.Update(alertAction(m, 'P')())
	if m.alertNavigation.picker != nil || cont == nil {
		t.Fatal("resolution did not retain the match after a timeout")
	}
	m.Update(cont())
	if m.activeTab != promQLTab || m.editor.Value() != "up" || !strings.Contains(m.notice, "request timed out") {
		t.Fatalf("navigation lost the healthy result or timeout feedback: %q", m.notice)
	}
}

func TestVMAlertResolutionCancellationAndMissingSources(t *testing.T) {
	conn := config.Connection{
		URL: "https://unused.example", VMAlert: []config.RuleSource{{URL: "https://vmalert.example"}},
	}
	next := config.Connection{Name: "other", URL: "https://other.example"}
	m := New(Options{Connection: conn, Connections: []config.Connection{conn, next}}, nil)
	press(m, '1')
	const generator = "http://deb:6403/vmalert/alert?group_id=2&alert_id=4"
	addAlertWithGenerator(m, generator)
	press(m, tea.KeyEnter)
	alertAction(m, 'P')
	stale := alertSourcesResolved{
		serial: m.alertNavigation.serial, action: "P", row: m.alerts.detail,
		matches: []alertSourceMatch{{meta: api.VMAlert{ID: "4", GroupID: "2", Expression: "up"}}},
	}
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m.Update(stale)
	if m.alertNavigation.cancel != nil || m.activeTab != alertsTab || !strings.Contains(m.alerts.detailStatus, "cancelled") {
		t.Fatal("cancelled resolution applied a stale response")
	}
	alertAction(m, 'P')
	m.Update(stale)
	if m.alertNavigation.cancel == nil || m.activeTab != alertsTab {
		t.Fatal("superseded vmalert resolution applied a stale response")
	}
	stale.serial = m.alertNavigation.serial
	press(m, 'c', tea.KeyDown, tea.KeyEnter)
	m.Update(stale)
	addAlertWithGenerator(m, generator)
	press(m, tea.KeyEnter)
	if cmd := alertAction(m, 'P'); cmd != nil || !strings.Contains(m.alerts.detailStatus, "No vmalert sources configured") {
		t.Fatal("missing vmalert sources did not report an error")
	}
}

func TestPrometheusAlertRuleUsesInstanceNotName(t *testing.T) {
	row := newAlertRow("alertmanager", testAlert("node", "NodeDown", "critical", "active", time.Now()))
	row.Labels["instance"] = "wanted"
	expression := "up == 0"
	other := api.Rule{Name: "NodeDown", Type: api.AlertingRule, Expression: expression,
		Alerts: []api.RuleAlert{{Labels: map[string]string{"instance": "other"}}}}
	wanted := other
	wanted.Alerts = []api.RuleAlert{{Labels: map[string]string{"instance": "wanted"}}}
	data := &api.Rules{Groups: []api.RuleGroup{{Rules: []api.Rule{other, wanted}}}}
	exact, _ := matchAlertRules(data, row, api.VMAlert{Expression: expression}, api.VMAlertRef{})
	if len(exact) != 1 || exact[0].rule != &data.Groups[0].Rules[1] {
		t.Fatalf("unexpected matches: %+v", exact)
	}
	wanted.Alerts = nil
	data.Groups[0].Rules[1] = wanted
	exact, candidates := matchAlertRules(data, row, api.VMAlert{Expression: expression}, api.VMAlertRef{})
	if len(exact) != 0 || len(candidates) != 2 {
		t.Fatalf("duplicate rules should be search candidates: %+v %+v", exact, candidates)
	}
}
