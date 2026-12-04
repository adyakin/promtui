package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
)

func historyTimelineRow(event historyEvent, incident alerthistory.Incident, width int, dated, selected bool) string {
	return historyTimelineColumns(width, dated, nil, time.UTC).eventRow(event, incident, historyRowFocus{selected: selected, lane: -1})
}

func TestHistoryTimelineLaneReuse(t *testing.T) {
	first := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	at := func(seconds int) time.Time { return first.Add(time.Duration(seconds) * time.Second) }
	incidents := []alerthistory.Incident{
		{ID: "a1", Fingerprint: "a", FiringAt: at(1), EndAt: at(6)},
		{ID: "b", FiringAt: at(2), EndAt: at(3)},
		{ID: "a2", Fingerprint: "a", PendingAt: at(4), FiringAt: at(5), EndAt: at(6)},
		{ID: "open", FiringAt: at(7)},
	}
	events := historyTimeline(incidents, true)
	want := []struct {
		incident int
		lane     int
		kind     historyEventKind
		through  []int
	}{
		{0, 0, historyEventFiring, nil},
		{1, 1, historyEventFiring, []int{0}},
		{1, 1, historyEventResolved, []int{0}},
		{2, 1, historyEventPending, []int{0}},
		{2, 1, historyEventFiring, []int{0}},
		{0, 0, historyEventResolved, []int{1}},
		{2, 1, historyEventResolved, nil},
		{3, 0, historyEventFiring, nil},
	}
	if len(events) != len(want) {
		t.Fatalf("want %d events, got %+v", len(want), events)
	}
	for i, event := range events {
		exp := want[i]
		if event.Incident != exp.incident || event.lane != exp.lane ||
			event.kind != exp.kind || !slices.Equal(event.through, exp.through) {
			t.Errorf("row %d: want %+v, got %+v", i, exp, event)
		}
	}
	laneColor := laneStyle(1).Render(historyNodeStart)
	if row := historyTimelineRow(events[1], incidents[1], 100, false, false); !strings.Contains(row, laneColor) {
		t.Errorf("lane marker lost theme color: %q", row)
	}
}

func TestHistoryTimelinePendingAndTerminalStates(t *testing.T) {
	start := time.Date(2026, 12, 2, 23, 58, 0, 0, time.UTC)
	incidents := []alerthistory.Incident{
		{ID: "firing", PendingAt: start, FiringAt: start.Add(time.Minute), EndAt: start.Add(2 * time.Minute)},
		{ID: "pending", PendingAt: start.Add(time.Minute), EndAt: start.Add(3 * time.Minute)},
		{ID: "unknown", FiringAt: start, EndAt: start.Add(4 * time.Minute), StartedBeforeRange: true, UnknownEnd: true},
	}
	off := historyTimeline(incidents, false)
	if len(off) != 4 || off[0].kind != historyEventAlreadyFiring || off[3].kind != historyEventUnknownEnd {
		t.Fatalf("expected boundary/unknown firing plus another firing/recovery: %+v", off)
	}
	for _, event := range off {
		if event.Incident == 1 || event.kind == historyEventPending {
			t.Errorf("pending is hidden: %+v", event)
		}
	}
	on := historyTimeline(incidents, true)
	if len(on) != 7 {
		t.Fatalf("show both pending starts and pending-only recovery: %+v", on)
	}
	for _, event := range on {
		incident := incidents[event.Incident]
		if event.kind == historyEventResolved {
			want := "OK · 1m0s"
			if incident.ID == "pending" {
				want = "OK · 2m0s"
			}
			if got := historyEventState(event, incident); got != want {
				t.Errorf("%s recovery: want %q, got %q", incident.ID, want, got)
			}
		}
		if row := ansi.Strip(historyTimelineRow(event, incident, 100, true, false)); !strings.Contains(row, event.At.Format(time.DateOnly)) {
			t.Errorf("multi-day timeline lost the event date: %q", row)
		}
	}
}

func TestHistoryTimelineBoundsGraphAtEveryWidth(t *testing.T) {
	first := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	incidents := make([]alerthistory.Incident, 350)
	for i := range incidents {
		incidents[i] = alerthistory.Incident{
			ID:       fmt.Sprint(i),
			Labels:   map[string]string{"alertname": "TargetDown", "instance": fmt.Sprintf("server-%d", i)},
			FiringAt: first, EndAt: first.Add(time.Minute),
		}
	}
	events := historyTimeline(incidents, false)
	if len(events) != 2*len(incidents) || !events[len(incidents)-1].overflow {
		t.Fatalf("bounded graph lost events or did not overflow (%d)", len(events))
	}
	for _, width := range []int{1, 24, 42, 80, 120} {
		if n := ansi.StringWidth(historyTimelineColumns(width, false, nil, time.UTC).header()); n != width {
			t.Errorf("header width = %d, want %d", n, width)
		}
		for _, event := range events {
			row := historyTimelineRow(event, incidents[event.Incident], width, false, false)
			if n := ansi.StringWidth(row); n != width {
				t.Fatalf("event width = %d, want %d: %q", n, width, row)
			}
		}
	}
	event := events[len(incidents)-1]
	plain := historyTimelineRow(event, incidents[event.Incident], 80, false, false)
	selected := historyTimelineRow(event, incidents[event.Incident], 80, false, true)
	if !strings.Contains(ansi.Strip(plain), historyNodeOverflow) || selected == plain || ansi.Strip(selected) != ansi.Strip(plain) {
		t.Fatal("overflow should mark the row and allow the same event to be selected")
	}
	filtered := historyTimeline([]alerthistory.Incident{incidents[0]}, false)
	if len(filtered) != 2 || filtered[0].lane != 0 || filtered[0].overflow || filtered[1].lane != filtered[0].lane {
		t.Fatalf("filtering should render the entire selected incident in lane 0: %+v", filtered)
	}
}
