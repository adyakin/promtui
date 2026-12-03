package app

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"promtui/internal/alerthistory"
)

func TestHistoryTimelineKeepsObservedFiringAndRecoveryReadable(t *testing.T) {
	first := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	incident := alerthistory.Incident{
		Labels: map[string]string{
			"alertname": "NodeDown\x1b[2J\n",
			"instance":  "worker-a",
		},
		PendingAt: first, FiringAt: first.Add(time.Minute), EndAt: first.Add(5 * time.Minute),
		StartedBeforeRange: true,
	}
	rows := historyTimeline([]alerthistory.Incident{incident}, false)
	if len(rows) != 2 || historyEventState(rows[0], incident) != "FIRING" ||
		historyEventState(rows[1], incident) != "OK · 4m0s" {
		t.Fatalf("known firing was degraded to the uncertainty of the hidden pending stage: %+v", rows)
	}
	for _, width := range []int{24, 42, 100} {
		start := historyTimelineRow(rows[0], incident, width, true, true)
		end := historyTimelineRow(rows[1], incident, width, true, false)
		if !strings.Contains(ansi.Strip(start), "FIRING") || !strings.Contains(ansi.Strip(end), "OK") ||
			strings.ContainsAny(start, "\r\n") || strings.Contains(start, "\x1b[2J") ||
			ansi.StringWidth(start) != width || ansi.StringWidth(end) != width {
			t.Errorf("width %d clipped state or passed control characters:\n%q\n%q", width, start, end)
		}
	}
}
