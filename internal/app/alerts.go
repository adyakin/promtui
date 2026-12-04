package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"promtui/internal/alertmanager"
	"promtui/internal/config"
)

var errAlertsCancelled = errors.New("Alertmanager refresh cancelled")

const (
	sortAlertDefault = "state/severity"
	sortAlertNewest  = "newest"
)

var defaultAlertSorts = []viewSort{{sortAlertDefault, sortAlertDefault}, {sortAlertNewest, sortAlertNewest}}

type alertDialog uint8

const (
	alertNoDialog alertDialog = iota
	alertDetails
	alertRelated
	alertStatusDialog
)

type alertsCompleted struct {
	id            uint64
	rows          []alertmanager.Alert
	err           error
	inhibition    *alertmanager.Inhibition
	inhibitionErr error
}
type alertLabelsCopied struct{ err error }

type alertsState struct {
	rows, visible []alertRow
	counts        alertCounts
	ignore        *alertIgnoreFilter
	ignoredCount  int
	row           int
	view          config.TableView
	cachedTable   alertTable
	sort          string
	sorts         []viewSort
	filter        string
	search        parsedSearch
	input         textinput.Model
	suggestions   alertSearchSuggestions
	filterAnchor  string
	filterRow     int
	structured    alertMatcherFilter
	saved         alertFiltersDialog

	dialog             alertDialog
	detail             alertRow // Snapshot so refresh cannot move or replace the open details.
	offset, helpOffset int
	help               bool
	detailStatus       string
	silenceNotice      string
	inhibition         alertInhibitionSnapshot
	detailInhibition   alertInhibitionSnapshot
	detailRelations    alertRelations
	detailWrap         alertDetailWrap
	detailTrail        []alertDetailVisit
	relatedRow         int

	requestID   uint64
	cancel      context.CancelFunc
	background  bool
	lastOK      time.Time
	lastDone    time.Time
	err         error
	refreshErr  error
	errorOffset int
}

func newAlertsState(view config.TableView) alertsState {
	input := textinput.New()
	input.Prompt = "  Filter: "
	input.Placeholder = "terms or field:value"
	if view.Search != nil {
		input.Placeholder = "configured fields or field:value"
	}
	input.CharLimit = 4096
	input.SetVirtualCursor(false)
	return alertsState{input: input, view: view, sort: sortAlertDefault, sorts: alertViewSorts(view.Columns)}
}

func (a *alertsState) currentFilter() string {
	if a.input.Focused() {
		return a.input.Value()
	}
	return a.filter
}

func (a *alertsState) selection() string {
	if len(a.visible) > 0 {
		return a.visible[a.row].id
	}
	return ""
}

func (a *alertsState) rebuild(id string, row int, now time.Time) {
	a.search.update(a.currentFilter())
	// Preserve the default one-term scope. In a compound search, a bare
	// term can also supply context from a label or annotation.
	searchExtra := a.view.Search == nil && len(a.search.terms) > 1
	a.visible = a.visible[:0]
	a.counts, a.ignoredCount = alertCounts{}, 0
	for _, item := range a.rows {
		if a.ignore.hides(item.Labels) {
			a.ignoredCount++
			continue
		}
		a.counts.add(item)
		if (a.structured.match != nil && !a.structured.match(item.Labels)) ||
			!a.search.matches(func(f fuzzyFilter) bool {
				return a.matches(item, f, now) || searchExtra &&
					a.matchAlertValues(item, now, func(value string) bool { return f.matches(value) })
			},
				func(field string) string { return item.searchField(field, now) }) {
			continue
		}
		a.visible = append(a.visible, item)
	}
	slices.SortFunc(a.visible, func(x, y alertRow) int {
		if a.sort != sortAlertDefault && a.sort != sortAlertNewest {
			if n := compareAlertField(x, y, a.sort, now); n != 0 {
				return n
			}
		}
		return compareAlertRows(x, y, a.sort == sortAlertNewest)
	})
	a.moveTo(row)
	for i, item := range a.visible {
		if item.id == id {
			a.row = i
			break
		}
	}
}

func (a *alertsState) matches(row alertRow, filter fuzzyFilter, now time.Time) bool {
	if a.view.Search != nil {
		return matchesFields(filter, a.view.Search, func(field string) string { return row.field(field, now) })
	}
	return matchesFields(filter, defaultAlertFields[:], func(field string) string { return alertValue(row.field(field, now)) })
}

// Non-column values are also available for suggestions in multi-term searches.
func (a *alertsState) matchAlertValues(row alertRow, now time.Time, match func(string) bool) bool {
	if a.view.Search != nil {
		for _, field := range a.view.Search {
			if match(row.field(field, now)) {
				return true
			}
		}
		return false
	}
	for _, values := range []map[string]string{row.Labels, row.Annotations} {
		for _, value := range values {
			if match(value) {
				return true
			}
		}
	}
	return false
}

func (a *alertsState) moveTo(row int) { a.row = max(0, min(row, len(a.visible)-1)) }

func (a *alertsState) stop() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
		a.requestID++
	}
}

func (m *Model) refreshAlerts() tea.Cmd {
	if m.activeTab != alertsTab {
		return nil
	}
	return m.fetchAlerts()
}

func (m *Model) fetchAlerts() tea.Cmd {
	a := &m.alerts
	base := m.opt.Connection.AlertmanagerURL
	if m.quitting || base == "" || a.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.requestTimeout())
	a.cancel = cancel
	a.background = false
	a.requestID++
	id := a.requestID
	client := alertmanager.Client{Base: base, HTTP: m.connectionHTTP()}
	return func() tea.Msg {
		defer cancel()
		type rulesResult struct {
			rules []alertmanager.InhibitRule
			err   error
		}
		status := make(chan rulesResult, 1)
		go func() {
			rules, err := client.InhibitRules(ctx)
			status <- rulesResult{rules, err}
		}()
		rows, err := client.Alerts(ctx)
		if err != nil {
			cancel()
			<-status
			return alertsCompleted{id: id, err: err}
		}
		result := <-status
		return alertsCompleted{
			id: id, rows: rows, inhibitionErr: result.err,
			inhibition: alertmanager.IndexInhibition(rows, result.rules, time.Now()),
		}
	}
}

func (m *Model) alertsOnEntry(now time.Time) tea.Cmd {
	if h := &m.alertHistory; h.mode != alertModeCurrent {
		if h.dataset == nil && !h.loading && h.err == nil {
			return m.startAlertHistoryLoad(historyLoadOptions{})
		}
		return nil
	}
	a := &m.alerts
	if a.lastOK.IsZero() {
		return m.refreshAlerts()
	}
	return m.onAlertsTick(now)
}

func (m *Model) scheduleAlertsTick(now time.Time) tea.Cmd {
	if m.alertHistory.mode != alertModeCurrent {
		return nil
	}
	a := &m.alerts
	var due time.Time
	if a.cancel == nil && !errors.Is(a.err, alertmanager.ErrConfig) {
		due = refreshDeadline(a.lastDone, m.opt.AutoRefresh.Alerts)
	}
	return m.schedulePaneTick(alertsTab, due, now)
}

func (m *Model) onAlertsTick(now time.Time) tea.Cmd {
	if m.alertHistory.mode != alertModeCurrent {
		return nil
	}
	a := &m.alerts
	if refreshDue(refreshDeadline(a.lastDone, m.opt.AutoRefresh.Alerts), now) && !errors.Is(a.err, alertmanager.ErrConfig) {
		cmd := m.refreshAlerts()
		if cmd != nil {
			a.background = true
		}
		return cmd
	}
	return m.scheduleAlertsTick(now)
}

func (m *Model) onAlertsCompleted(v alertsCompleted, now time.Time) tea.Cmd {
	a := &m.alerts
	if v.id != a.requestID || a.cancel == nil {
		return nil
	}
	a.cancel = nil
	a.lastDone = now
	if a.background && v.err != nil && !a.lastOK.IsZero() && a.err == nil {
		// Keep the previous list, relations and open details usable.
		a.refreshErr = v.err
		return m.scheduleAlertsTick(now)
	}
	a.refreshErr = nil
	a.setError(v.err, m.silences.editor != nil && m.silences.editor.fromAlert)
	if v.err == nil {
		id, row := a.selection(), a.row
		a.lastOK = now
		a.rows = make([]alertRow, 0, len(v.rows))
		a.cachedTable = alertTable{}
		for i, alert := range v.rows {
			row := newAlertRow(m.opt.Connection.AlertmanagerURL, alert)
			row.snapshotIndex = i
			a.rows = append(a.rows, row)
		}
		a.inhibition = alertInhibitionSnapshot{a.rows, v.inhibition, v.inhibitionErr}
		a.refreshAlertNames()
		a.rebuild(id, row, now)
	}
	return m.scheduleAlertsTick(now)
}

func (a *alertsState) edit(msg tea.Msg) tea.Cmd {
	before, pos := a.input.Value(), a.input.Position()
	input, cmd := a.input.Update(msg)
	a.input = input
	if a.input.Value() != before {
		a.rebuild(a.selection(), a.row, time.Now())
	}
	if a.input.Value() != before || a.input.Position() != pos {
		a.refreshSearchSuggestions()
	}
	return cmd
}

func (a *alertsState) setError(err error, keepDetails bool) {
	a.err, a.errorOffset = err, 0
	if err == nil {
		return
	}
	if !keepDetails && (a.dialog == alertDetails || a.dialog == alertRelated) {
		a.closeAlertDetails()
	}
	if a.input.Focused() {
		a.input.Blur()
		a.rebuild(a.filterAnchor, a.filterRow, time.Now())
	}
}

func (m *Model) alertsKey(k tea.KeyPressMsg) tea.Cmd {
	a := &m.alerts
	key := k.String()
	// Alert history modes (History / Incidents) route to history handler.
	// Current-alert state is preserved untouched.
	if m.alertHistory.mode != alertModeCurrent {
		return m.alertHistoryKey(k)
	}
	// H cycle into historical modes. History reads TSDB, not Alertmanager, so
	// it works even when Current has no Alertmanager URL or an error; not while
	// editing a filter.
	if (key == "H" || key == "shift+h") && !a.input.Focused() && !a.help && a.dialog == alertNoDialog {
		return m.cycleAlertMode()
	}
	if k.Keystroke() == "alt+s" {
		a.help = false
		if a.dialog == alertStatusDialog {
			a.dialog = alertNoDialog
		} else {
			a.closeAlertDetails()
			a.dialog, a.offset = alertStatusDialog, 0
		}
		return nil
	}
	if a.input.Focused() && !a.help && a.dialog == alertNoDialog {
		switch key {
		case "enter":
			before := a.input.Value()
			if m.alertSuggestionsFit() {
				a.searchSuggestionKey(key)
			}
			if a.input.Value() != before {
				a.rebuild(a.selection(), a.row, time.Now())
			}
			if a.structured.name != "" && a.filter != a.input.Value() {
				a.structured.searchEdited = true
			}
			a.filter = a.input.Value()
			a.input.Blur()
		case "esc":
			a.input.Blur()
			a.rebuild(a.filterAnchor, a.filterRow, time.Now())
		default:
			if m.alertSuggestionsFit() && a.searchSuggestionKey(key) {
				return nil
			}
			return a.edit(k)
		}
		return nil
	}
	if a.help || a.dialog != alertNoDialog {
		switch key {
		case "esc":
			if a.help {
				a.help = false
			} else if a.dialog == alertRelated {
				a.dialog = alertDetails
			} else if a.dialog != alertDetails || !a.backToAlert() {
				a.closeAlertDetails()
			}
		case "?":
			a.help, a.helpOffset = !a.help, 0
		case "up", "down", "pgup", "pgdown":
			if !a.help && a.dialog == alertRelated {
				m.moveRelatedAlert(key)
			} else {
				m.scrollAlertDialog(key)
			}
		case "i":
			if !a.help && a.dialog == alertDetails && len(a.detailRelations.links) > 0 {
				a.dialog = alertRelated
			}
		case "enter":
			if !a.help && a.dialog == alertRelated {
				a.followRelatedAlert()
			}
		case "p", "P", "r":
			if !a.help && a.dialog == alertDetails {
				return m.navigateAlert(key)
			}
		case "s":
			if !a.help && a.dialog == alertDetails {
				return m.openSilenceEditor(nil, a.detail.Labels, true)
			}
		case "y":
			if !a.help && a.dialog == alertDetails {
				text := alertLabelText(a.detail.Labels)
				return func() tea.Msg { return alertLabelsCopied{clipboard.WriteAll(text)} }
			}
		case "u":
			if !a.help && a.dialog == alertDetails {
				return m.copyDetailURL(a.detail.GeneratorURL)
			}
		}
		return nil
	}
	switch key {
	case "m":
		return m.openAlertMatcherEditor()
	case "ctrl+o", "ctrl+s":
		return m.openAlertFilters(key == "ctrl+s")
	case "D", "shift+d":
		m.resetAlertView()
		return nil
	case "x":
		m.setAlertMatchers(alertMatcherFilter{})
		return nil
	}
	if a.err != nil {
		switch key {
		case "up", "down", "pgup", "pgdown", "home", "end":
			a.errorOffset = scrollPaneError(key, a.errorOffset, len(m.alertErrorRows()), max(1, m.height-5))
		case "r":
			return m.refreshAlerts()
		case "?":
			a.help, a.helpOffset = true, 0
		case "q":
			return m.act("quit", "", 0)
		}
		return nil
	}
	switch key {
	case "I", "shift+i":
		m.toggleIgnoredAlerts()
	case "up":
		a.moveTo(a.row - 1)
	case "down":
		a.moveTo(a.row + 1)
	case "pgup":
		a.moveTo(a.row - m.alertPage())
	case "pgdown":
		a.moveTo(a.row + m.alertPage())
	case "home":
		a.moveTo(0)
	case "end":
		a.moveTo(len(a.visible) - 1)
	case "enter":
		if len(a.visible) > 0 {
			a.detailTrail = nil
			a.detailInhibition = a.inhibition
			a.openAlertDetails(a.visible[a.row])
		}
	case "/":
		if !a.lastOK.IsZero() {
			a.filterAnchor, a.filterRow = a.selection(), a.row
			a.input.SetValue(a.filter)
			a.input.CursorEnd()
			cmd := a.input.Focus()
			a.refreshSearchSuggestions()
			return cmd
		}
	case "s":
		if len(a.rows) > 0 {
			a.sort = nextViewSort(a.sorts, a.sort)
			a.rebuild(a.selection(), a.row, time.Now())
		}
	case "r":
		a.silenceNotice = ""
		return m.refreshAlerts()
	case "?":
		a.help, a.helpOffset = true, 0
	case "q":
		return m.act("quit", "", 0)
	}
	return nil
}
