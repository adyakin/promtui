package app

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
)

func TestHistoricalDisplayUsesConfiguredZone(t *testing.T) {
	loc := time.FixedZone("MSK", 3*3600)
	m := New(Options{Location: loc}, nil)
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	firing := start.Add(90 * time.Minute)
	inc := alerthistory.Incident{FiringAt: firing, Labels: map[string]string{"alertname": "NodeDown"}}
	m.alertHistory.dataset = &alerthistory.Dataset{Start: start, End: end}
	m.alertHistory.details = inc
	if got := m.historyRangeSpan(); got != "2026-12-03 23:00 — 2026-12-04 01:00 MSK" {
		t.Fatalf("local date rollover not shown: %q", got)
	}
	layout := historyTimelineColumns(100, m.alertHistory.dated(loc), nil, loc)
	event := historyEvent{At: firing, kind: historyEventFiring}
	timeline := layout.eventRow(event, inc, historyRowFocus{lane: -1})
	table := incidentRow(inc, incidentColumns(120, true, nil), 120, true, end, 1, false, false, loc)
	details := strings.Join(m.alertHistoryDetailsRows(100), "\n")
	for _, row := range []string{timeline, table, details} {
		if !strings.Contains(ansi.Strip(row), "2026-12-04 00:30") {
			t.Errorf("missing local incident time: %q", row)
		}
	}
	m.opt.End = firing
	if got := m.queryStatus()[0]; !strings.Contains(got, "MSK │ 2026-12-04 00:30") {
		t.Fatalf("query header uses different time: %q", got)
	}
}

func TestCustomHistoryRangeInDisplayZone(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	start, end, err := parseCustomRange("20:00", "2026-12-04T02:00:00Z", loc, now)
	if err != nil || end.Sub(start) != time.Hour {
		t.Fatalf("bare input should use today's local date and honor explicit offset: %v %v %v", start, end, err)
	}
	for _, tc := range []struct{ input, want string }{
		{"2026-03-08 02:30", "does not exist"},
		{"2026-11-01 01:30", "ambiguous"},
	} {
		if _, err := parseHistoryTime(tc.input, loc, now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parse %q: %v", tc.input, err)
		}
	}
	start, end, err = parseCustomRange("2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00", loc, now)
	if err != nil || end.Sub(start) != time.Hour {
		t.Fatalf("explicit offsets must distinguish repeated times: %v %v %v", start, end, err)
	}
}
