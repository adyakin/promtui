package app

import (
	"fmt"
	"time"
)

// Both Alerts views share this session-wide display filter. Their underlying
// snapshots retain every row so revealing ignored alerts needs no request.
type alertIgnoreFilter struct {
	names map[string]struct{}
	show  bool
}

func (f *alertIgnoreFilter) hides(labels map[string]string) bool {
	if f == nil || f.show {
		return false
	}
	_, ignored := f.names[labels["alertname"]]
	return ignored
}

func (m *Model) toggleIgnoredAlerts() {
	if len(m.ignoredAlerts.names) == 0 {
		return
	}
	m.ignoredAlerts.show = !m.ignoredAlerts.show
	a := &m.alerts
	a.rebuild(a.selection(), a.row, time.Now())
	a.cachedTable = alertTable{}
	a.refreshAlertNames()
	m.alertHistory.rebuild()
	m.cancelHistoricalAlertNavigation()
	m.mouseModal()
	m.mouse.last = mouseClick{}
}

func (m *Model) ignoredAlertsHint() string {
	if m.ignoredAlerts.show {
		return "I Hide ignored"
	}
	return "I Show ignored"
}

func (m *Model) ignoredAlertsSummary(hidden int) string {
	if len(m.ignoredAlerts.names) == 0 {
		return ""
	}
	if m.ignoredAlerts.show {
		return " · showing ignored"
	}
	return fmt.Sprintf(" · %d ignored", hidden)
}
