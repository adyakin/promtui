package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/config"
)

func TestAlertHistoryRecoveredIncidentWorkflow(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	firing, recovered := now.Add(-95*time.Minute), now.Add(-75*time.Minute)
	var historyRequests, graphRequests atomic.Int32
	labels := map[string]string{
		"alertname": "FixtureRecovered", "alertstate": "firing",
		"severity": "warning", "instance": "worker-a", "proxy": "public",
	}
	outputLabels := map[string]string{"instance": "worker-a", "proxy": "public"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		write := func(data map[string]any) {
			if err := json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data}); err != nil {
				t.Error(err)
			}
		}
		switch r.URL.Path {
		case "/monitoring/api/v1/query_range":
			expr := r.FormValue("query")
			start, errStart := historyWorkflowTimestamp(r.FormValue("start"))
			end, errEnd := historyWorkflowTimestamp(r.FormValue("end"))
			if err := errors.Join(errStart, errEnd); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if strings.Contains(expr, "ALERTS") {
				historyRequests.Add(1)
				step := historyWorkflowStep(r.FormValue("step"))
				if step <= 0 {
					t.Errorf("invalid history step: %v", r.Form)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				points := make([][2]any, 0)
				for stamp := start; !stamp.After(end); stamp = stamp.Add(step) {
					if !stamp.Before(firing) && stamp.Before(recovered) {
						points = append(points, [2]any{stamp.UnixMilli() / 1000, "1"})
					}
					if !stamp.Before(recovered) && stamp.Before(recovered.Add(step)) {
						points = append(points, [2]any{stamp.UnixMilli() / 1000, "0"})
					}
				}
				result := []any{}
				if len(points) > 0 && !strings.Contains(expr, `alertstate="pending"`) {
					result = append(result, map[string]any{"metric": labels, "values": points})
				}
				write(map[string]any{"resultType": "matrix", "result": result})
				return
			}
			graphRequests.Add(1)
			if !strings.Contains(expr, `instance="worker-a"`) || !strings.Contains(expr, `proxy="public"`) ||
				strings.Contains(expr, "> 5") || !start.Before(firing) || !end.After(recovered) || !end.Before(now) {
				t.Errorf("query did not scope and surround the recovered incident: %v", r.Form)
			}
			write(map[string]any{"resultType": "matrix", "result": []any{
				map[string]any{"metric": outputLabels, "values": [][2]any{{start.Unix(), "1"}, {end.Unix(), "4"}}},
			}})
		case "/monitoring/api/v1/query":
			write(map[string]any{"resultType": "vector", "result": []any{
				map[string]any{"metric": outputLabels, "value": [2]any{firing.Unix(), "8"}},
			}})
		case "/monitoring/api/v1/rules":
			write(map[string]any{"groups": []any{map[string]any{
				"name": "history", "rules": []any{map[string]any{
					"type": "alerting", "name": "FixtureRecovered", "query": "demo_load > 5",
					"labels": map[string]string{"severity": "warning"},
				}},
			}}})
		default:
			t.Errorf("unexpected workflow request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	m := New(Options{Connection: config.Connection{URL: server.URL + "/monitoring"}, Timeout: 2 * time.Second, Limit: 20}, nil)
	m.resize(106, 28)
	press(m, '1')
	runHistoryWorkflowCommands(t, m, alertAction(m, 'H'))
	screen := ansi.Strip(m.View().Content)
	if !strings.Contains(screen, "FixtureRecovered") || historyRequests.Load() == 0 {
		t.Fatalf("recovered TSDB alert did not appear in History:\n%s", screen)
	}

	press(m, tea.KeyEnter)
	runHistoryWorkflowCommands(t, m, alertAction(m, 'p'))
	if m.activeTab != promQLTab || m.queryPhase != querySucceeded || !m.opt.Ranged || graphRequests.Load() != 1 {
		t.Fatalf("historical navigation did not execute a graph: %s (%d requests)", m.status, graphRequests.Load())
	}
	requests := historyRequests.Load()
	runHistoryWorkflowCommands(t, m, alertAction(m, '1'))
	if m.activeTab != alertsTab || !strings.Contains(ansi.Strip(m.View().Content), "FixtureRecovered") || historyRequests.Load() != requests {
		t.Fatal("returning to Alerts did not restore cached History")
	}
}

func historyWorkflowTimestamp(raw string) (time.Time, error) {
	if epoch, err := strconv.ParseFloat(raw, 64); err == nil {
		return time.UnixMilli(int64(epoch * 1000)), nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func historyWorkflowStep(raw string) time.Duration {
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
		return time.Duration(seconds * float64(time.Second))
	}
	step, _ := time.ParseDuration(raw)
	return step
}

func runHistoryWorkflowCommands(t *testing.T, model *Model, first tea.Cmd) {
	t.Helper()
	pending := []tea.Cmd{first}
	for i := 0; len(pending) > 0; i++ {
		if i >= 24 {
			t.Fatal("historical workflow did not settle")
		}
		cmd := pending[0]
		pending = pending[1:]
		if cmd == nil {
			continue
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			pending = append(pending, msg...)
		default:
			_, next := model.Update(msg)
			if next != nil {
				pending = append(pending, next)
			}
		}
	}
}
