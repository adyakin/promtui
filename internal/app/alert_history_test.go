package app

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"promtui/internal/alerthistory"
	"promtui/internal/config"
)

func historyTestModel() *Model {
	m := New(Options{Connection: config.Connection{Name: "local", URL: "http://prom", AlertmanagerURL: "http://am"}}, nil)
	m.activeTab = alertsTab
	m.resize(120, 30)
	return m
}

func testIncident(id, fp, name, instance, severity string, pending, firing, end time.Time) alerthistory.Incident {
	return alerthistory.Incident{
		ID: id, Fingerprint: fp,
		Labels:    map[string]string{"alertname": name, "instance": instance, "severity": severity},
		PendingAt: pending, FiringAt: firing, EndAt: end,
	}
}

func sampleDataset(base time.Time) *alerthistory.Dataset {
	return &alerthistory.Dataset{
		Start: base, End: base.Add(8 * time.Hour), Step: 15 * time.Second, Availability: alerthistory.Observed,
		Incidents: []alerthistory.Incident{
			testIncident("a", "fp1", "TargetDown", "server01", "critical", time.Time{}, base.Add(2*time.Minute), base.Add(2*time.Hour+20*time.Minute)),
			testIncident("b", "fp2", "ServiceFailed", "server03", "warning", time.Time{}, base.Add(15*time.Minute), time.Time{}),
			testIncident("c", "fp1", "TargetDown", "server01", "critical", time.Time{}, base.Add(3*time.Hour), base.Add(3*time.Hour+3*time.Minute)),
		},
	}
}

func histKey(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	}
	r := []rune(s)
	if len(r) == 1 {
		return tea.KeyPressMsg{Code: r[0], Text: s}
	}
	return tea.KeyPressMsg{Text: s}
}

// --- mode switching & state preservation ---

func TestHistoryModeCycles(t *testing.T) {
	m := historyTestModel()
	if m.alertHistory.mode != alertModeCurrent {
		t.Fatal("starts in Current")
	}
	m.Update(histKey("H"))
	if m.alertHistory.mode != alertModeHistory {
		t.Fatalf("H from Current → History, got %v", m.alertHistory.mode)
	}
	m.Update(histKey("H"))
	if m.alertHistory.mode != alertModeIncidents {
		t.Fatalf("H from History → Incidents, got %v", m.alertHistory.mode)
	}
	m.Update(histKey("H"))
	if m.alertHistory.mode != alertModeCurrent {
		t.Fatalf("H from Incidents → Current, got %v", m.alertHistory.mode)
	}
}

func TestHistoryVTogglesTimelineIncidents(t *testing.T) {
	m := historyTestModel()
	m.Update(histKey("H")) // History
	m.alertHistory.dataset = sampleDataset(time.Now().UTC().Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	m.Update(histKey("v"))
	if m.alertHistory.mode != alertModeIncidents {
		t.Fatal("v History→Incidents")
	}
	m.Update(histKey("v"))
	if m.alertHistory.mode != alertModeHistory {
		t.Fatal("v Incidents→History")
	}
}

func TestCurrentAlertsStatePreservedAcrossModes(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC()
	a := testAlert("one", "CertCheck", "warning", "active", base)
	m.alerts.lastOK = base
	m.alerts.rows = []alertRow{newAlertRow("t", a)}
	m.alerts.filter = "cert"
	m.alerts.rebuild("", 0, base)
	m.alerts.sort = sortAlertNewest
	scroll := 3
	m.alerts.offset = scroll
	filterBefore := m.alerts.filter
	sortBefore := m.alerts.sort

	m.Update(histKey("H")) // → History
	m.alertHistory.dataset = sampleDataset(base.Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	// historical search independent
	m.alertHistory.filter = "TargetDown"
	m.alertHistory.rebuild()
	m.Update(histKey("H")) // → Incidents
	m.Update(histKey("H")) // → Current

	if m.alerts.filter != filterBefore {
		t.Fatalf("Current filter changed: %q", m.alerts.filter)
	}
	if m.alerts.sort != sortBefore {
		t.Fatal("Current sort changed")
	}
	if m.alerts.offset != scroll {
		t.Fatalf("Current scroll changed: %d", m.alerts.offset)
	}
	if len(m.alerts.rows) != 1 {
		t.Fatal("Current rows changed")
	}
	// historical search is independent of Current search
	if m.alertHistory.filter != "TargetDown" {
		t.Fatalf("historical search not preserved: %q", m.alertHistory.filter)
	}
}

func TestHistoryIncidentsSharedDatasetNoRequery(t *testing.T) {
	m := historyTestModel()
	m.Update(histKey("H"))
	m.alertHistory.dataset = sampleDataset(time.Now().UTC().Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	ds := m.alertHistory.dataset
	req := m.alertHistory.requestID

	m.Update(histKey("v")) // → Incidents
	if m.alertHistory.dataset != ds {
		t.Fatal("dataset replaced on History→Incidents")
	}
	if m.alertHistory.requestID != req {
		t.Fatal("History→Incidents triggered a new historical request")
	}
	m.Update(histKey("v")) // → History
	if m.alertHistory.dataset != ds || m.alertHistory.requestID != req {
		t.Fatal("Incidents→History triggered a new historical request")
	}
}

func TestHistorySelectionSharedAcrossViews(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.mode = alertModeIncidents
	m.alertHistory.dataset = sampleDataset(base)
	m.alertHistory.rebuild()
	// select recovered incident 'a'
	if idx := incidentIndexByID(m.alertHistory.incidentRows, "a"); idx >= 0 {
		m.alertHistory.incidentRow = idx
		m.alertHistory.selectedIncident = "a"
	} else {
		t.Fatal("incident a not found")
	}
	m.switchAlertMode(alertModeHistory)
	inc, ok := m.selectedHistoryIncident()
	if !ok || inc.ID != "a" {
		t.Fatalf("shared selection not preserved across views: %+v %v", inc, ok)
	}
}

func TestHistoryPerModeScrollAndSortPreserved(t *testing.T) {
	m := historyTestModel()
	m.alertHistory.mode = alertModeIncidents
	m.alertHistory.dataset = sampleDataset(time.Now().UTC().Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	m.alertHistory.incidentScroll = 2
	m.alertHistory.incidentSort = sortIncidentDuration
	m.alertHistory.historyScroll = 5

	m.switchAlertMode(alertModeHistory)
	m.switchAlertMode(alertModeIncidents)
	if m.alertHistory.incidentScroll != 2 {
		t.Fatalf("incident scroll not preserved: %d", m.alertHistory.incidentScroll)
	}
	if m.alertHistory.incidentSort != sortIncidentDuration {
		t.Fatal("incident sort not preserved")
	}
	if m.alertHistory.historyScroll != 5 {
		t.Fatal("history scroll not preserved")
	}
}

// --- pending visibility ---

func TestPendingToggleHiddenByDefault(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.dataset = &alerthistory.Dataset{
		Start: base, End: base.Add(8 * time.Hour), Availability: alerthistory.Observed,
		Incidents: []alerthistory.Incident{
			testIncident("fired", "fp1", "A", "i", "critical", base.Add(time.Minute), base.Add(2*time.Minute), base.Add(5*time.Minute)),
			testIncident("pend", "fp2", "B", "i", "warning", base.Add(time.Minute), time.Time{}, base.Add(3*time.Minute)), // pending-only
		},
	}
	if m.alertHistory.showPending {
		t.Fatal("pending should be off by default")
	}
	m.alertHistory.rebuild()
	// pending-only hidden when off
	for _, inc := range m.alertHistory.incidentRows {
		if inc.FiringAt.IsZero() {
			t.Fatal("pending-only incident visible when pending off")
		}
	}
}

func TestPendingLazyUpgradeNoRepeatedQueries(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.mode = alertModeHistory
	m.alertHistory.dataset = sampleDataset(base) // HasPending=false
	m.alertHistory.rebuild()

	// hmm dataset.HasPending=false; toggle on should attempt lazy upgrade (cmd returned)
	cmd := m.toggleAlertHistoryPending()
	if !m.alertHistory.showPending {
		t.Fatal("pending not enabled")
	}
	// a lazy upgrade request may be issued once; then dataset retained
	_ = cmd
	// once pending data is marked loaded, toggling off/on does not re-query
	m.alertHistory.dataset.HasPending = true
	m.alertHistory.rebuild()
	off := m.toggleAlertHistoryPending() // off
	if m.alertHistory.showPending {
		t.Fatal("pending not disabled")
	}
	_ = off
	on := m.toggleAlertHistoryPending() // on, already has pending
	if m.alertHistory.showPending != true {
		t.Fatal("pending not re-enabled")
	}
	// when HasPending, no new request needed
	if on != nil {
		t.Fatal("toggling pending re-queried backend when pending data already loaded")
	}
}

func TestPendingStableIncidentIDsAcrossToggle(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.dataset = sampleDataset(base)
	m.alertHistory.rebuild()
	m.alertHistory.selectedIncident = "a"
	m.alertHistory.showPending = true
	m.alertHistory.rebuild()
	if m.alertHistory.selectedIncident != "a" {
		t.Fatal("selection not stable across pending toggle")
	}
}

// --- historical search ---

func TestHistorySearchSharedAndIndependent(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alerts.filter = "something-else"
	m.alertHistory.dataset = sampleDataset(base)
	m.alertHistory.filter = "TargetDown"
	m.alertHistory.rebuild()
	if len(m.alertHistory.filtered) != 2 {
		t.Fatalf("historical search on full label sets: got %d", len(m.alertHistory.filtered))
	}
	for _, inc := range m.alertHistory.filtered {
		if inc.Labels["alertname"] != "TargetDown" {
			t.Fatalf("filtered wrong incident %q", inc.Labels["alertname"])
		}
	}
	// shared across History + Incidents
	m.alertHistory.mode = alertModeHistory
	m.alertHistory.rebuild()
	historyCount := len(m.alertHistory.events)
	m.alertHistory.mode = alertModeIncidents
	m.alertHistory.rebuild()
	if len(m.alertHistory.incidentRows) == 0 {
		t.Fatal("incident rows empty under shared search")
	}
	_ = historyCount
	// independent of Current alerts search
	if m.alerts.filter != "something-else" {
		t.Fatal("historical search touched Current search")
	}
}

func TestHistorySearchSemantics(t *testing.T) {
	base := time.Now().UTC().Add(-8 * time.Hour)
	inc := alerthistory.Incident{
		ID: "x", Fingerprint: "fp",
		Labels:   map[string]string{"alertname": "TargetDown", "instance": "server01", "severity": "critical", "proxy": "minio", "custom label": "v"},
		FiringAt: base, EndAt: base.Add(time.Minute),
	}
	cases := []struct {
		query string
		want  bool
	}{
		{"TargetDown", true},
		{"targetdown okd4", false},
		{"severity:critical", true},
		{"severity:warning", false},
		{"proxy:minio", true},                  // arbitrary label
		{"proxy:other", false},                 // missing/different label
		{"labels.proxy:minio", true},           // explicit labels.X
		{"nonexistent:foo", false},             // missing label doesn't match
		{"server01", true},                     // unqualified matches instance value
		{`"custom label"`, true},               // quoted value
		{"TargetDown severity:critical", true}, // AND semantics
		{"TargetDown severity:warning", false},
	}
	for _, c := range cases {
		var s parsedSearch
		s.update(c.query)
		if got := incidentMatches(inc, s); got != c.want {
			t.Errorf("query %q: got %v want %v", c.query, got, c.want)
		}
	}
}

func TestFilteringDoesNotSplitLifecycle(t *testing.T) {
	// search applies to entire incident; if incident matches, all its events show
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.dataset = sampleDataset(base)
	m.alertHistory.filter = "TargetDown"
	m.alertHistory.rebuild()
	// incident 'a' firing+recovery both present in filtered set (not individual rows filtered)
	found := incidentIndexByID(m.alertHistory.filtered, "a")
	if found < 0 {
		t.Fatal("matching incident missing")
	}
}

// --- async / stale responses ---

func TestOnAlertHistoryLoadedStaleRejected(t *testing.T) {
	m := historyTestModel()
	h := &m.alertHistory
	h.requestID = 5
	h.cancel = func() {}
	h.connKey = m.historyConnKey()

	// stale request id
	m.onAlertHistoryLoaded(alertHistoryLoaded{requestID: 4, connKey: h.connKey, dataset: sampleDataset(time.Now())})
	if h.dataset != nil {
		t.Fatal("stale response applied")
	}
	// wrong connection
	m.onAlertHistoryLoaded(alertHistoryLoaded{requestID: 5, connKey: "other", dataset: sampleDataset(time.Now())})
	if h.dataset != nil {
		t.Fatal("response from another connection applied")
	}
	// valid
	ds := sampleDataset(time.Now().UTC())
	m.onAlertHistoryLoaded(alertHistoryLoaded{requestID: 5, connKey: h.connKey, dataset: ds})
	if h.dataset != ds {
		t.Fatal("valid response not applied")
	}
	if h.cancel != nil {
		t.Fatal("cancel not cleared")
	}
}

func TestOnAlertHistoryLoadedCancelledIgnored(t *testing.T) {
	m := historyTestModel()
	h := &m.alertHistory
	h.requestID = 1
	h.cancel = func() {}
	h.connKey = m.historyConnKey()
	m.onAlertHistoryLoaded(alertHistoryLoaded{requestID: 1, connKey: h.connKey, err: context.Canceled})
	if h.err != nil {
		t.Fatal("cancellation surfaced as error")
	}
}

func TestOnAlertHistoryLoadedRetainsPreviousOnError(t *testing.T) {
	m := historyTestModel()
	h := &m.alertHistory
	h.requestID = 1
	h.cancel = func() {}
	h.connKey = m.historyConnKey()
	prev := sampleDataset(time.Now().UTC())
	h.dataset = prev
	m.onAlertHistoryLoaded(alertHistoryLoaded{requestID: 1, connKey: h.connKey, err: errors.New("backend boom")})
	if h.dataset != prev {
		t.Fatal("previously loaded data not retained on error")
	}
	if h.err == nil {
		t.Fatal("error not recorded")
	}
}

func TestClassifyHistoryErr(t *testing.T) {
	if classifyHistoryErr(nil) != historyErrNone {
		t.Fatal("nil")
	}
	if classifyHistoryErr(errors.New("x")) != historyErrAPI {
		t.Fatal("api")
	}
	// transport
	if classifyHistoryErr(&net.OpError{Op: "dial", Err: errors.New("refused")}) != historyErrTransport {
		t.Fatal("op error")
	}
	if classifyHistoryErr(context.DeadlineExceeded) != historyErrTransport {
		t.Fatal("deadline exceeded")
	}
}

// --- occurrences ---

func TestOccurrenceCounts(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.dataset = sampleDataset(base)
	m.alertHistory.rebuild()
	occ := m.alertHistory.occurrenceCount("fp1")
	if occ.firing != 2 { // two TargetDown incidents reached firing
		t.Fatalf("firing occurrences: %d", occ.firing)
	}
	if occ.total() != 2 {
		t.Fatalf("total occurrences: %d", occ.total())
	}
}

func TestPendingOnlyCountedSeparately(t *testing.T) {
	m := historyTestModel()
	base := time.Now().UTC().Add(-8 * time.Hour)
	m.alertHistory.dataset = &alerthistory.Dataset{
		Start: base, End: base.Add(8 * time.Hour), Availability: alerthistory.Observed,
		Incidents: []alerthistory.Incident{
			testIncident("p1", "fp", "A", "i", "w", base.Add(time.Minute), time.Time{}, base.Add(2*time.Minute)),
			testIncident("f1", "fp", "A", "i", "w", time.Time{}, base.Add(time.Minute), base.Add(2*time.Minute)),
		},
	}
	m.alertHistory.rebuild()
	occ := m.alertHistory.occurrenceCount("fp")
	if occ.pendingOnly != 1 || occ.firing != 1 {
		t.Fatalf("pending-only counted separately: %+v", occ)
	}
}

// --- incident sorting ---

func TestIncidentSorting(t *testing.T) {
	base := time.Now().UTC().Add(-8 * time.Hour)
	incs := []alerthistory.Incident{
		testIncident("a", "fp", "Zed", "i", "warning", time.Time{}, base.Add(2*time.Hour), base.Add(2*time.Hour+10*time.Minute)),
		testIncident("b", "fp", "Alpha", "i", "critical", time.Time{}, base.Add(time.Hour), base.Add(time.Hour+time.Minute)),
	}
	occ := map[string]occurrenceCounts{}
	// name: Alpha before Zed
	if compareIncidents(incs[1], incs[0], sortIncidentName, occ, base.Add(8*time.Hour)) >= 0 {
		t.Fatal("name sort")
	}
	// severity critical first
	if compareIncidents(incs[1], incs[0], sortIncidentSeverity, occ, base.Add(8*time.Hour)) >= 0 {
		t.Fatal("severity sort")
	}
	// duration
	if compareIncidents(incs[0], incs[1], sortIncidentDuration, occ, base.Add(8*time.Hour)) <= 0 {
		t.Fatal("duration sort")
	}
	// start
	if compareIncidents(incs[0], incs[1], sortIncidentStart, occ, base.Add(8*time.Hour)) <= 0 {
		t.Fatal("start sort")
	}
}

func TestUnknownStartSortsLast(t *testing.T) {
	base := time.Now().UTC()
	known := testIncident("a", "fp", "A", "i", "w", time.Time{}, base, base.Add(time.Minute))
	unknown := alerthistory.Incident{ID: "b", Fingerprint: "fp", Labels: map[string]string{"alertname": "A"}, UnknownStart: true, EndAt: base.Add(time.Minute)}
	// unknown (zero start) last
	if compareIncidents(unknown, known, sortIncidentStart, nil, base.Add(time.Hour)) <= 0 {
		t.Fatal("unknown start should sort last")
	}
}

// --- incident duration semantics ---

func TestIncidentDurationLowerBoundAndUnknown(t *testing.T) {
	base := time.Now().UTC().Add(-8 * time.Hour)
	end := base.Add(8 * time.Hour)
	// already firing before range → lower bound
	inc := testIncident("a", "fp", "A", "i", "c", time.Time{}, base, base.Add(time.Hour))
	inc.StartedBeforeRange = true
	if !inc.StartBeforeRange(false) {
		t.Fatal("started-before-range not detected")
	}
	if !inc.StartBeforeRange(false) && !inc.StartUncertain(false) {
		t.Fatal("firing started before range not flagged")
	}
	d, ok := incidentDuration(inc, end)
	if !ok || d != time.Hour {
		t.Fatalf("duration %v %v", d, ok)
	}
	// unknown end
	inc2 := testIncident("b", "fp", "A", "i", "c", time.Time{}, base.Add(time.Minute), base.Add(2*time.Minute))
	inc2.UnknownEnd = true
	if incidentState(inc2, false) != "UNKNOWN" {
		t.Fatal("unknown end state")
	}
	// open incident → active at range end
	inc3 := testIncident("c", "fp", "A", "i", "c", time.Time{}, base.Add(time.Minute), time.Time{})
	if !incidentOpen(inc3) || incidentState(inc3, false) != "FIRING" {
		t.Fatal("open incident state")
	}
}

func TestPendingOnlyState(t *testing.T) {
	base := time.Now().UTC().Add(-8 * time.Hour)
	inc := testIncident("p", "fp", "A", "i", "w", base.Add(time.Minute), time.Time{}, base.Add(2*time.Minute))
	if incidentState(inc, true) != "OK" {
		// pending-only recovered before firing
		t.Fatalf("pending-only recovered state: %q", incidentState(inc, true))
	}
	open := testIncident("p", "fp", "A", "i", "w", base.Add(time.Minute), time.Time{}, time.Time{})
	if incidentState(open, true) != "PENDING" {
		t.Fatal("pending-only open state")
	}
}

// --- range selection ---

func TestParseCustomRange(t *testing.T) {
	start, end, err := parseCustomRange("2026-12-03 00:00", "2026-12-03 08:00", time.UTC, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if start.UTC().Format("15:04") != "00:00" || end.UTC().Format("15:04") != "08:00" {
		t.Fatalf("custom range %v %v", start, end)
	}
	if _, _, err := parseCustomRange("2026-12-03 08:00", "2026-12-03 00:00", time.UTC, time.Now()); err == nil {
		t.Fatal("end before start accepted")
	}
	if _, _, err := parseCustomRange("garbage", "2026-12-03 08:00", time.UTC, time.Now()); err == nil {
		t.Fatal("invalid start accepted")
	}
}

func TestHistoryRangePresets(t *testing.T) {
	ranges := config.AlertHistoryRanges()
	want := []time.Duration{time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour}
	if len(ranges) != len(want) {
		t.Fatalf("presets %v", ranges)
	}
	for i := range want {
		if ranges[i] != want[i] {
			t.Fatalf("preset %d = %v want %v", i, ranges[i], want[i])
		}
	}
	if config.DefaultAlertHistoryRange != 8*time.Hour {
		t.Fatal("default range not 8h")
	}
}

func TestHistoryRelativeRangeReanchor(t *testing.T) {
	h := newAlertHistoryState(Options{})
	if h.rng.kind != historyRangeRelative || h.rng.span != 8*time.Hour {
		t.Fatalf("default range not 8h relative: %+v", h.rng)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	start, end := h.bounds(now)
	if !end.Equal(now) || !start.Equal(now.Add(-8*time.Hour)) {
		t.Fatalf("relative bounds %v %v", start, end)
	}
	// absolute retained
	h.rng = historyRange{kind: historyRangeAbsolute, start: now.Add(-24 * time.Hour), end: now.Add(-16 * time.Hour)}
	start, end = h.bounds(now.Add(time.Hour))
	if start.Equal(now.Add(-23*time.Hour)) || !end.Equal(now.Add(-16*time.Hour)) {
		t.Fatalf("absolute range not retained %v %v", start, end)
	}
}

func TestDefaultRangeFromConfig(t *testing.T) {
	h := newAlertHistoryState(Options{AlertHistory: config.AlertHistory{DefaultRange: 24 * time.Hour, ShowPending: true}})
	if h.rng.span != 24*time.Hour {
		t.Fatalf("configured default range %v", h.rng.span)
	}
	if !h.showPending {
		t.Fatal("configured show_pending not applied")
	}
}

// --- range key handling ---

func TestRangeOverlayAppliesPreset(t *testing.T) {
	m := historyTestModel()
	m.alertHistory.mode = alertModeHistory
	m.openHistoryRange()
	if !m.alertHistory.rangeOpen {
		t.Fatal("range overlay not open")
	}
	// select 4h (index 1) and apply
	m.alertHistory.rangeRow = 1
	m.alertHistoryRangeKey("enter")
	if m.alertHistory.rng.span != 4*time.Hour {
		t.Fatalf("range not applied: %v", m.alertHistory.rng.span)
	}
	if m.alertHistory.rangeOpen {
		t.Fatal("range overlay still open")
	}
}

// --- rendering smoke ---

func TestHistoryScreenRenders(t *testing.T) {
	m := historyTestModel()
	m.alertHistory.mode = alertModeHistory
	m.alertHistory.dataset = sampleDataset(time.Now().UTC().Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	screen := m.screen()
	if !contains(screen, "History") || !contains(screen, "Pending") {
		t.Fatalf("history screen missing header:\n%s", screen)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestHistoryWithoutAlertmanager(t *testing.T) {
	m := New(Options{Connection: config.Connection{Name: "l", URL: "http://p", AlertmanagerURL: ""}}, nil)
	m.activeTab = alertsTab
	m.resize(120, 30)
	m.alerts.err = errors.New("no alertmanager")
	m.Update(histKey("H"))
	if m.alertHistory.mode != alertModeHistory {
		t.Fatalf("history requires TSDB only, not Alertmanager: %v", m.alertHistory.mode)
	}
}

func TestHistorySearchNotInterceptingTextInput(t *testing.T) {
	m := historyTestModel()
	m.alertHistory.mode = alertModeHistory
	m.alertHistory.dataset = sampleDataset(time.Now().UTC().Add(-8 * time.Hour))
	m.alertHistory.rebuild()
	m.Update(histKey("/"))
	if !m.alertHistory.input.Focused() {
		t.Fatal("history search not focused")
	}
	m.Update(histKey("H"))
	m.Update(histKey("v"))
	if m.alertHistory.mode != alertModeHistory {
		t.Fatal("mode keys intercepted while editing historical search")
	}
	if m.alertHistory.input.Value() != "Hv" {
		t.Fatalf("text input intercepted: %q", m.alertHistory.input.Value())
	}
}
