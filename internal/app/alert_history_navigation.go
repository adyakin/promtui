package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
	"promtui/internal/alertmanager"
	"promtui/internal/api"
	"promtui/internal/query"
	"promtui/internal/ui"
)

type historicalAlertNavigation struct {
	serial uint64
	cancel context.CancelFunc
	status string
	picker *historicalRulePicker

	lastRule        *historicalRuleMatch
	lastFingerprint string
	lastConnection  string
}

type historicalAlertRequest struct {
	action     string
	incident   alerthistory.Incident
	start, end time.Time
}

type historicalRuleMatch struct {
	alertRuleMatch
	source int
	data   *api.Rules
}

type historicalRulesResolved struct {
	serial uint64
	historicalAlertRequest
	matches  []historicalRuleMatch
	failures int
}

type historicalScopedQuery struct {
	serial  uint64
	graph   query.AlertGraph
	window  time.Duration
	end     time.Time
	warning string
}

type historicalRulePicker struct {
	resolved historicalRulesResolved
	row      int
}

func (m *Model) beginHistoricalAlertNavigation(status string) context.Context {
	n := &m.historyNavigation
	ctx, cancel := context.WithTimeout(context.Background(), m.requestTimeout())
	n.serial++
	n.cancel, n.status = cancel, status
	return ctx
}

func (m *Model) cancelHistoricalAlertNavigation() {
	n := &m.historyNavigation
	n.serial++
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
	}
	if n.picker != nil {
		n.picker = nil
		m.mouseModal()
		m.mouse.last = mouseClick{}
	}
	n.status = ""
}

func (m *Model) navigateHistoricalAlert(action string, incident alerthistory.Incident, start, end time.Time) tea.Cmd {
	m.cancelHistoricalAlertNavigation()
	n := &m.historyNavigation
	if strings.TrimSpace(incident.Labels["alertname"]) == "" {
		n.status = "This incident has no alertname label to match a rule"
		return nil
	}
	ctx := m.beginHistoricalAlertNavigation("Looking up current alert rules…")
	serial, client := n.serial, m.connectionHTTP()
	sources := m.opt.Connection.RuleSources()
	request := historicalAlertRequest{action: action, incident: incident, start: start, end: end}
	return func() tea.Msg {
		result := historicalRulesResolved{serial: serial, historicalAlertRequest: request}
		data := make([]*api.Rules, len(sources))
		var pending sync.WaitGroup
		for i, source := range sources {
			pending.Go(func() {
				rules, err := (api.Client{Base: source.URL, HTTP: client}).Rules(ctx)
				if err == nil {
					data[i] = &rules
				}
			})
		}
		pending.Wait()
		for _, rules := range data {
			if rules == nil {
				result.failures++
			}
		}
		result.matches = matchHistoricalRules(data, incident)
		return result
	}
}

func matchHistoricalRules(sources []*api.Rules, incident alerthistory.Incident) []historicalRuleMatch {
	var matches, grouped []historicalRuleMatch
	name, group := incident.Labels["alertname"], incident.Labels["alertgroup"]
	for i, rules := range sources {
		if rules == nil {
			continue
		}
		for gi := range rules.Groups {
			g := &rules.Groups[gi]
			for ri := range g.Rules {
				r := &g.Rules[ri]
				if r.Type != api.AlertingRule || r.Name != name || !historicalRuleLabelsMatch(g, r, incident.Labels) {
					continue
				}
				match := historicalRuleMatch{alertRuleMatch: alertRuleMatch{group: g, rule: r}, source: i, data: rules}
				matches = append(matches, match)
				if group == g.Name {
					grouped = append(grouped, match)
				}
			}
		}
	}
	if len(grouped) != 0 {
		return grouped
	}
	return matches
}

func historicalRuleLabelsMatch(group *api.RuleGroup, rule *api.Rule, labels map[string]string) bool {
	for key, historical := range labels {
		if key == "alertname" || key == "alertgroup" || key == "alertstate" || key == "__name__" {
			continue
		}
		value, ok := rule.Labels[key]
		if !ok {
			value, ok = group.Labels[key]
		}
		if ok && value != historical && !strings.Contains(value, "{{") {
			return false
		}
	}
	return true
}

func (m *Model) takeHistoricalResponse(serial uint64) bool {
	n := &m.historyNavigation
	if n.serial != serial || n.cancel == nil || m.activeTab != alertsTab || m.pickingConnection || m.quitting {
		return false
	}
	n.cancel()
	n.cancel, n.status = nil, ""
	return true
}

func (m *Model) onHistoricalRulesResolved(msg historicalRulesResolved) tea.Cmd {
	if !m.takeHistoricalResponse(msg.serial) {
		return nil
	}
	n := &m.historyNavigation
	switch len(msg.matches) {
	case 0:
		n.status = joinAlertNotice("No matching current alert rule", historicalRuleWarning(msg.failures))
	case 1:
		return m.openHistoricalRuleMatch(msg, msg.matches[0])
	default:
		n.picker = &historicalRulePicker{resolved: msg}
		m.mouseModal()
		m.mouse.last = mouseClick{}
	}
	return nil
}

func historicalRuleWarning(failures int) string {
	if failures == 0 {
		return ""
	}
	return fmt.Sprintf("Rules API failed for %d source(s)", failures)
}

func (m *Model) openHistoricalRuleMatch(result historicalRulesResolved, match historicalRuleMatch) tea.Cmd {
	n := &m.historyNavigation
	n.lastRule, n.lastFingerprint, n.lastConnection = &match, result.incident.Fingerprint, m.opt.Connection.Name
	row := alertRow{id: result.incident.ID, Alert: alertmanager.Alert{Labels: result.incident.Labels}}
	warning := historicalRuleWarning(result.failures)
	expression := match.rule.Expression
	switch result.action {
	case "r":
		cmd := m.openAlertRule(alertNavigationDone{
			row: row, source: match.source, rules: match.data, exact: []alertRuleMatch{match.alertRuleMatch},
		})
		m.rules.notice = joinAlertNotice(m.rules.notice, warning)
		return cmd
	case "P":
		cmd, err := m.loadPromQLExpression(expression)
		if err != nil {
			n.status = err.Error()
		} else if warning != "" {
			m.notice = warning
		}
		return cmd
	case "p":
		if strings.TrimSpace(expression) == "" {
			n.status = "The current alert rule has no expression"
			return nil
		}
		ctx := m.beginHistoricalAlertNavigation("Preparing historical graph…")
		serial := n.serial
		client := api.Client{Base: m.opt.Connection.URL, HTTP: m.connectionHTTP()}
		scope := alertScopeLabels(row, nil, []alertRuleMatch{match.alertRuleMatch})
		window, end := historicalGraphRange(result.incident, result.start, result.end)
		at := result.incident.Start(false)
		if at.IsZero() || at.Before(result.start) {
			at = result.start
		}
		return func() tea.Msg {
			graph := query.BuildAlertGraph(ctx, client, expression, scope, at, true)
			return historicalScopedQuery{serial: serial, graph: graph, window: window, end: end, warning: warning}
		}
	default:
		return nil
	}
}

func historicalGraphRange(incident alerthistory.Incident, rangeStart, rangeEnd time.Time) (time.Duration, time.Time) {
	const context = 30 * time.Minute
	start := incident.Start(false)
	if start.IsZero() || start.Before(rangeStart) {
		start = rangeStart
	}
	end := incident.EndAt
	if end.IsZero() {
		end = rangeEnd
	} else {
		end = end.Add(context)
	}
	return max(time.Hour, end.Sub(start.Add(-context))), end
}

func (m *Model) onHistoricalScopedQuery(msg historicalScopedQuery) tea.Cmd {
	if !m.takeHistoricalResponse(msg.serial) {
		return nil
	}
	if _, err := m.loadPromQLExpression(msg.graph.Expression); err != nil {
		m.historyNavigation.status = err.Error()
		return nil
	}
	m.setQueryMode(true)
	m.opt.Window, m.opt.End = msg.window, msg.end
	cmd := m.run()
	m.notice = joinAlertNotice(msg.graph.Notice, msg.warning)
	m.alertQueryNotice = m.notice
	m.editor.Blur()
	return cmd
}

func (m *Model) cachedHistoricalRule(incident alerthistory.Incident) *historicalRuleMatch {
	n := &m.historyNavigation
	if n.lastRule != nil && n.lastConnection == m.opt.Connection.Name && n.lastFingerprint == incident.Fingerprint {
		return n.lastRule
	}
	snapshots := make([]*api.Rules, len(m.rules.sources))
	for i, source := range m.rules.sources {
		snapshots[i] = source.data
	}
	matches := matchHistoricalRules(snapshots, incident)
	if len(matches) == 1 {
		return &matches[0]
	}
	return nil
}

func (m *Model) historicalNavigationKey(key string) tea.Cmd {
	p := m.historyNavigation.picker
	if p == nil {
		return nil
	}
	switch key {
	case "up", "k":
		p.row = max(0, p.row-1)
	case "down", "j":
		p.row = min(len(p.resolved.matches)-1, p.row+1)
	case "home":
		p.row = 0
	case "end":
		p.row = len(p.resolved.matches) - 1
	case "enter":
		match := p.resolved.matches[p.row]
		m.cancelHistoricalAlertNavigation()
		return m.openHistoricalRuleMatch(p.resolved, match)
	case "esc", "ctrl+c":
		m.cancelHistoricalAlertNavigation()
	}
	return nil
}

func (m *Model) historicalNavigationLayer() *lipgloss.Layer {
	p := m.historyNavigation.picker
	width := min(78, m.width-2)
	room := min(len(p.resolved.matches), m.height-7)
	x, y := (m.width-width)/2, (m.height-room-4)/2
	first := dialogStart(p.row, len(p.resolved.matches), room)
	heading := "Choose a rule for " + ui.Plain(p.resolved.incident.Labels["alertname"])
	lines := []string{detailDialogRow(" " + ansi.Truncate(heading, width-3, "…"))}
	m.mouseDialog(x, y, width, room+len(lines), m.historicalNavigationKey)
	m.mouseRows(x+1, y+1+len(lines), width-2, first, first+room, "historical rules", strconv.Itoa,
		func(i int) tea.Cmd { p.row = i; return nil }, m.mousePaneEnter)
	sources := m.opt.Connection.RuleSources()
	for i, match := range p.resolved.matches[first : first+room] {
		name := alertSourceName(sources[match.source])
		group := ui.Plain(match.group.Name)
		expression := ui.Plain(match.rule.Expression)
		room := max(1, (width-10)/3)
		fields := []string{ansi.Truncate(name, room, "…"), ansi.Truncate(group, room, "…"), expression}
		fields = slices.DeleteFunc(fields, func(s string) bool { return s == "" })
		lines = append(lines, dialogRow(strings.Join(fields, " · "), "", width-2, first+i == p.row))
	}
	return lipgloss.NewLayer(renderFrame("Select current rule", historicalRuleWarning(p.resolved.failures),
		lines, width, true, dialogSurface)).X(x).Y(y).Z(3)
}
