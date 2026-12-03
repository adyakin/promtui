package app

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"promtui/internal/api"
	"promtui/internal/editor"
	"promtui/internal/query"
)

type alertNavigation struct {
	serial uint64
	cancel context.CancelFunc
	row    alertRow
	picker *alertSourcePicker
}

type alertRuleMatch struct {
	group    *api.RuleGroup
	rule     *api.Rule
	activeAt time.Time
}

type alertNavigationDone struct {
	serial            uint64
	action            string
	row               alertRow
	source            int
	meta              api.VMAlert
	rules             *api.Rules
	exact, candidates []alertRuleMatch
	graph             query.AlertGraph
	notice            string
	err               error
}

func alertGeneratorExpression(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("No generator URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("Invalid generator URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		!strings.HasSuffix(u.Path, "/graph") {
		return "", errors.New("Not a Prometheus graph URL")
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", errors.New("Invalid generator URL query")
	}
	key := "g0.expr"
	if !params.Has(key) {
		key = "expr"
	}
	if !params.Has(key) {
		return "", errors.New("No PromQL in generator URL")
	}
	expression := params.Get(key)
	if strings.TrimSpace(expression) == "" {
		return "", errors.New("Generator query is empty")
	}
	return expression, nil
}

func (m *Model) navigateAlert(action string) tea.Cmd {
	m.cancelAlertNavigation()
	a := &m.alerts
	row := a.detail
	expression, err := alertGeneratorExpression(row.GeneratorURL)
	source := -1
	if err != nil {
		u, parseErr := url.Parse(row.GeneratorURL)
		if parseErr == nil && strings.HasSuffix(u.Path, "/alert") && (len(m.opt.Connection.VMAlert) != 0 || u.Query().Has("group_id") || u.Query().Has("alert_id")) {
			ref, refErr := api.ParseVMAlertRef(row.GeneratorURL)
			if refErr != nil {
				a.detailStatus = refErr.Error()
				return nil
			}
			return m.resolveAlertSources(action, row, ref)
		}
		a.detailStatus = err.Error()
		return nil
	} else if len(m.opt.Connection.VMAlert) == 0 {
		source = 0 // Prometheus rules are served by the current TSDB.
	}
	if action == "P" && expression != "" {
		return m.showAlertQuery(expression, "", time.Time{})
	}
	if action == "r" && source < 0 {
		a.detailStatus = "No Prometheus Rules source configured for this connection"
		return nil
	}

	return m.startAlertAction(alertNavigationDone{action: action, row: row, source: source,
		meta: api.VMAlert{Expression: expression}})
}

func (m *Model) beginAlertNavigation(row alertRow, status string) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	m.alertNavigation.cancel, m.alertNavigation.row = cancel, row
	m.alerts.detailStatus = status
	return ctx
}

func (m *Model) startAlertAction(msg alertNavigationDone) tea.Cmd {
	action, row := msg.action, msg.row
	ref := api.VMAlertRef{GroupID: msg.meta.GroupID, AlertID: msg.meta.ID}
	status := "Resolving alert query…"
	if action == "r" {
		status = "Resolving generating rule…"
	}
	ctx := m.beginAlertNavigation(row, status)
	msg.serial = m.alertNavigation.serial
	timeout := m.requestTimeout()
	httpClient := m.connectionHTTP()
	tsdb := api.Client{Base: m.opt.Connection.URL, HTTP: httpClient}
	var ruleAPI api.Client
	var cachedRules *api.Rules
	if msg.source >= 0 {
		s := &m.rules.sources[msg.source]
		ruleAPI = api.Client{Base: s.URL, HTTP: httpClient}
		cachedRules = s.data
	}
	return func() tea.Msg {
		data := cachedRules
		if action == "r" && data == nil {
			request, done := context.WithTimeout(ctx, timeout)
			fresh, fetchErr := ruleAPI.Rules(request)
			done()
			if fetchErr != nil {
				msg.err = fetchErr
				return msg
			}
			msg.rules, data = &fresh, &fresh
		}
		msg.exact, msg.candidates = matchAlertRules(data, row, msg.meta, ref)
		if action == "r" && msg.rules == nil && len(msg.exact) != 1 {
			// The cached snapshot may predate this alert's rule or instance.
			request, done := context.WithTimeout(ctx, timeout)
			fresh, fetchErr := ruleAPI.Rules(request)
			done()
			if fetchErr == nil {
				msg.rules = &fresh
				msg.exact, msg.candidates = matchAlertRules(msg.rules, row, msg.meta, ref)
			}
		}
		if action == "r" {
			if ref.AlertID != "" && len(msg.exact) != 1 {
				msg.err = errors.New("Exact generating rule unavailable in the selected vmalert source")
			}
			return msg
		}
		if strings.TrimSpace(msg.meta.Expression) == "" && len(msg.exact) == 1 {
			fallback := msg.exact[0]
			msg.meta.Expression = fallback.rule.Expression
			if msg.meta.ActiveAt.IsZero() {
				msg.meta.ActiveAt = fallback.activeAt
			}
		}
		if strings.TrimSpace(msg.meta.Expression) == "" {
			msg.err = errors.New("No alert expression available")
			return msg
		}
		if action == "p" {
			now := time.Now()
			at := alertActivation(msg.meta, row)
			if at.IsZero() || at.After(now) || at.Before(now.Add(-presets[len(presets)-1])) {
				at = now
			}
			request, done := context.WithTimeout(ctx, timeout)
			msg.graph = query.BuildAlertGraph(request, tsdb, msg.meta.Expression, alertScopeLabels(row, msg.meta.Labels, msg.exact), at, ref.AlertID != "")
			done()
		}
		return msg
	}
}

func sameAlertNavigation(a, b alertRow) bool {
	return a.id == b.id && a.GeneratorURL == b.GeneratorURL && a.StartsAt.Equal(b.StartsAt)
}

func (m *Model) alertNavigationVisible() bool {
	a := &m.alerts
	return m.activeTab == alertsTab && a.dialog == alertDetails && !a.help && !m.pickingConnection &&
		!m.silences.modal() && !m.quitting && sameAlertNavigation(a.detail, m.alertNavigation.row)
}

func (m *Model) cancelAlertNavigation() {
	n := &m.alertNavigation
	n.serial++
	if n.picker != nil {
		n.picker = nil
		m.mouseModal()
		m.mouse.last = mouseClick{}
		m.alerts.detailStatus = ""
	}
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
		m.alerts.detailStatus = ""
	}
}

func (m *Model) onAlertNavigation(msg alertNavigationDone) tea.Cmd {
	n := &m.alertNavigation
	if msg.serial != n.serial || n.cancel == nil || !m.alertNavigationVisible() {
		return nil
	}
	m.cancelAlertNavigation()
	if msg.err != nil {
		m.alerts.detailStatus = joinAlertNotice(msg.err.Error(), msg.notice)
		return nil
	}
	if msg.action == "r" {
		cmd := m.openAlertRule(msg)
		m.rules.notice = joinAlertNotice(msg.notice, m.rules.notice)
		return cmd
	}
	expression, notice := msg.meta.Expression, ""
	var at time.Time
	if msg.action == "p" {
		expression, notice = msg.graph.Expression, msg.graph.Notice
		at = alertActivation(msg.meta, msg.row)
	}
	cmd := m.showAlertQuery(expression, notice, at)
	if msg.notice != "" {
		switch {
		case m.activeTab == alertsTab:
			m.alerts.detailStatus = joinAlertNotice(m.alerts.detailStatus, msg.notice)
		case notice != "":
			m.notice = joinAlertNotice(msg.notice, notice)
			m.alertQueryNotice = m.notice
		default:
			m.notice = msg.notice
		}
	}
	return cmd
}

func joinAlertNotice(status, notice string) string {
	if status == "" {
		return notice
	}
	if notice == "" {
		return status
	}
	return status + " · " + notice
}

func alertActivation(meta api.VMAlert, row alertRow) time.Time {
	if !meta.ActiveAt.IsZero() {
		return meta.ActiveAt
	}
	return row.StartsAt
}

func alertGraphWindow(now, activeAt time.Time) time.Duration {
	needed := time.Hour
	if !activeAt.IsZero() && activeAt.Before(now) {
		needed += min(presets[len(presets)-1], now.Sub(activeAt).Truncate(time.Minute))
	}
	for _, window := range presets {
		if window >= needed {
			return window
		}
	}
	return presets[len(presets)-1]
}

func (m *Model) showAlertQuery(expression, notice string, at time.Time) tea.Cmd {
	cmd, err := m.loadPromQLExpression(expression)
	if err != nil {
		m.alerts.detailStatus = err.Error()
		return nil
	}
	m.alerts.closeAlertDetails()
	m.alerts.stop()
	if notice == "" {
		return cmd
	}
	m.setQueryMode(true)
	m.opt.Window, m.opt.End = alertGraphWindow(time.Now(), at), time.Time{}
	run := m.run()
	m.notice, m.alertQueryNotice = notice, notice
	m.editor.Blur()
	return run
}

func (m *Model) loadPromQLExpression(expression string) (tea.Cmd, error) {
	if strings.TrimSpace(expression) == "" {
		return nil, errors.New("No rule expression available")
	}
	next := m.editor
	next.SetExactValue(expression)
	// The textarea can normalize characters or truncate input; don't replace
	// the draft unless it can hold the exact decoded expression.
	if next.Value() != expression {
		return nil, errors.New("Query exceeds editor limits or contains unsupported characters")
	}

	m.switchTab(promQLTab)
	m.dismiss()
	m.panel = 0
	if m.resultFilter.input.Focused() {
		// Keep the current result filter applied while moving focus to the editor.
		m.act("finishFilter", "", filterKeys)
	}
	m.editor = next
	m.cursor = -1
	m.diagnostic = editor.Diagnostic(expression)
	return m.editor.Focus(), nil
}
