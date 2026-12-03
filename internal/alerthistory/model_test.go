package alerthistory

import (
	"testing"
	"time"
)

func TestIncidentStartQualityFollowsVisibleState(t *testing.T) {
	first := time.Unix(100, 0)
	firing := first.Add(time.Minute)
	for _, incident := range []Incident{
		{PendingAt: first, FiringAt: firing, StartedBeforeRange: true},
		{PendingAt: first, FiringAt: firing, UnknownStart: true},
	} {
		if !incident.Start(true).Equal(first) || !incident.Start(false).Equal(firing) {
			t.Errorf("pending and firing starts should remain distinct: %#v", incident)
		}
		if incident.StartBeforeRange(true) != incident.StartedBeforeRange || incident.StartUncertain(true) != incident.UnknownStart {
			t.Errorf("visible pending start lost its boundary confidence: %#v", incident)
		}
		if incident.StartBeforeRange(false) || incident.StartUncertain(false) {
			t.Errorf("observed firing inherited uncertainty from pending: %#v", incident)
		}
	}
}
