package alerthistory

import (
	"testing"
	"time"
)

var testStart = time.Unix(1_700_000_000, 0).UTC()

func grid(start time.Time, step time.Duration, n int) []time.Time {
	ts := make([]time.Time, n)
	for k := range ts {
		ts[k] = start.Add(time.Duration(k) * step)
	}
	return ts
}

func raw(fp string, labels map[string]string, firing, pending []int, n int) *rawIdentity {
	r := &rawIdentity{canonical: canonical(labels), labels: cloneLabels(labels), fingerprint: fp}
	for _, k := range firing {
		r.firing = append(r.firing, rawSample{k: k})
	}
	for _, k := range pending {
		r.pending = append(r.pending, rawSample{k: k})
	}
	normalizeSamples(&r.firing)
	normalizeSamples(&r.pending)
	return r
}

func reconstructRange(r *rawIdentity, start time.Time, step time.Duration, n int, pendingVisible bool) []Incident {
	return reconstruct(r, grid(start, step, n), step, pendingVisible)
}

// 1. one firing/recovery lifecycle.
func TestOneFiringRecoveryLifecycle(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "TargetDown", "instance": "server01"}, []int{2, 3, 4, 5}, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 1 {
		t.Fatalf("want 1 incident, got %d", len(incs))
	}
	in := incs[0]
	if in.Fingerprint != "fp" || in.Labels["alertname"] != "TargetDown" {
		t.Fatalf("identity = %+v", in)
	}
	if !in.FiringAt.Equal(testStart.Add(2 * step)) {
		t.Fatalf("FiringAt = %v", in.FiringAt)
	}
	if in.PendingAt != (time.Time{}) {
		t.Fatalf("PendingAt should be zero, got %v", in.PendingAt)
	}
	if !in.EndAt.Equal(testStart.Add(6 * step)) { // first inferred recovery
		t.Fatalf("EndAt = %v", in.EndAt)
	}
	if in.StartedBeforeRange || in.UnknownStart || in.UnknownEnd {
		t.Fatalf("unexpected unknown flags: %+v", in)
	}
	// duration = EndAt - FiringAt
	if got := in.EndAt.Sub(in.FiringAt); got != 4*step {
		t.Fatalf("duration = %v", got)
	}
	if in.ID == "" {
		t.Fatal("empty ID")
	}
}

// 2. multiple overlapping incidents (different identities, concurrent).
func TestMultipleOverlappingIncidents(t *testing.T) {
	step := time.Minute
	n := 20
	a := raw("a", map[string]string{"alertname": "A", "instance": "x"}, []int{1, 2, 3, 4, 5, 6}, nil, n)
	b := raw("b", map[string]string{"alertname": "B", "instance": "y"}, []int{3, 4, 5}, nil, n)
	ta := reconstructRange(a, testStart, step, n, false)
	tb := reconstructRange(b, testStart, step, n, false)
	if len(ta) != 1 || len(tb) != 1 {
		t.Fatalf("ta=%d tb=%d", len(ta), len(tb))
	}
	// A [1,7), B [3,6): overlap
	if !ta[0].FiringAt.Before(tb[0].EndAt) || !tb[0].FiringAt.Before(ta[0].EndAt) {
		t.Fatalf("not overlapping: %+v %+v", ta[0], tb[0])
	}
	if ta[0].Fingerprint == tb[0].Fingerprint {
		t.Fatal("identities merged")
	}
}

// 3. repeated firing and recovery -> separate incidents, same identity.
func TestRepeatedFiringAndRecovery(t *testing.T) {
	step := time.Minute
	n := 30
	// 00:02-00:05, 00:12-00:14, 00:25-00:28 style (scaled)
	r := raw("fp", map[string]string{"alertname": "TargetDown"}, []int{2, 3, 4, 5, 12, 13, 14, 25, 26, 27, 28}, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 3 {
		t.Fatalf("want 3 incidents, got %d", len(incs))
	}
	for i, in := range incs {
		if in.Fingerprint != "fp" {
			t.Fatalf("incident %d fp=%s", i, in.Fingerprint)
		}
		if in.ID == incs[(i+1)%len(incs)].ID {
			t.Fatal("repeated incidents share ID")
		}
		if in.UnknownStart || in.UnknownEnd || in.StartedBeforeRange {
			t.Fatalf("unexpected flags on %d: %+v", i, in)
		}
	}
	// firing onsets
	want := []int{2, 12, 25}
	for i, k := range want {
		if !incs[i].FiringAt.Equal(testStart.Add(time.Duration(k) * step)) {
			t.Fatalf("incident %d FiringAt=%v", i, incs[i].FiringAt)
		}
	}
	// recovered times
	if !incs[0].EndAt.Equal(testStart.Add(6*step)) || !incs[1].EndAt.Equal(testStart.Add(15*step)) {
		t.Fatalf("ends: %v %v", incs[0].EndAt, incs[1].EndAt)
	}
}

// 4. pending -> firing -> recovery.
func TestPendingFiringRecovery(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, []int{3, 4, 5}, []int{2, 3}, n)
	incs := reconstructRange(r, testStart, step, n, true)
	if len(incs) != 1 {
		t.Fatalf("want 1, got %d", len(incs))
	}
	in := incs[0]
	if !in.PendingAt.Equal(testStart.Add(2 * step)) {
		t.Fatalf("PendingAt=%v", in.PendingAt)
	}
	if !in.FiringAt.Equal(testStart.Add(3 * step)) {
		t.Fatalf("FiringAt=%v", in.FiringAt)
	}
	if !in.EndAt.Equal(testStart.Add(6 * step)) {
		t.Fatalf("EndAt=%v", in.EndAt)
	}
	// firing duration measured from firing, not pending (model.Start)
	if got := in.Start(true); !got.Equal(in.PendingAt) {
		t.Fatalf("Start(pending)=%v", got)
	}
	if got := in.Start(false); !got.Equal(in.FiringAt) {
		t.Fatalf("Start(!pending)=%v", got)
	}
	// pending duration distinct from firing duration
	pendingDur := in.FiringAt.Sub(in.PendingAt)
	firingDur := in.EndAt.Sub(in.FiringAt)
	if pendingDur == firingDur {
		t.Fatalf("pending==firing duration %v", pendingDur)
	}
	// ID stable regardless of pending visibility
	incsOff := reconstructRange(r, testStart, step, n, false)
	if len(incsOff) != 1 || incsOff[0].ID != in.ID {
		t.Fatalf("ID not stable across pending toggle: %s vs %s", incsOff[0].ID, in.ID)
	}
	if !incsOff[0].PendingAt.IsZero() {
		t.Fatalf("pending observation present when hidden: %v", incsOff[0].PendingAt)
	}
}

// pending disabled hides pending transitions; firing duration from firing.
func TestPendingVisibilityDisabled(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, []int{3, 4, 5}, []int{1, 2, 3}, n)
	off := reconstructRange(r, testStart, step, n, false)
	if len(off) != 1 {
		t.Fatalf("want 1 firing incident, got %d", len(off))
	}
	if !off[0].FiringAt.Equal(testStart.Add(3*step)) || !off[0].EndAt.Equal(testStart.Add(6*step)) {
		t.Fatalf("firing duration altered: %+v", off[0])
	}
}

// 5. pending-only incidents (never fired).
func TestPendingOnlyIncident(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, nil, []int{2, 3, 4}, n)
	// hidden when pending visibility disabled
	if got := reconstructRange(r, testStart, step, n, false); len(got) != 0 {
		t.Fatalf("pending-only should be hidden, got %d", len(got))
	}
	on := reconstructRange(r, testStart, step, n, true)
	if len(on) != 1 {
		t.Fatalf("pending-only should show, got %d", len(on))
	}
	in := on[0]
	if !in.FiringAt.IsZero() {
		t.Fatalf("FiringAt should be zero, got %v", in.FiringAt)
	}
	if !in.PendingAt.Equal(testStart.Add(2 * step)) {
		t.Fatalf("PendingAt=%v", in.PendingAt)
	}
	if !in.EndAt.Equal(testStart.Add(5 * step)) { // PENDING -> OK
		t.Fatalf("EndAt=%v", in.EndAt)
	}
	if in.Start(true) != in.PendingAt {
		t.Fatal("Start(pending-only)")
	}
}

// 6. alert already firing before the range.
func TestAlertAlreadyFiringBeforeRange(t *testing.T) {
	step := time.Minute
	n := 10
	r := raw("fp", map[string]string{"alertname": "TargetDown"}, []int{0, 1, 2, 3}, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 1 {
		t.Fatalf("got %d", len(incs))
	}
	in := incs[0]
	if !in.StartedBeforeRange {
		t.Fatal("StartedBeforeRange not set")
	}
	if !in.UnknownStart {
		t.Fatal("UnknownStart not set")
	}
	if !in.FiringAt.Equal(testStart) { // clamped to range start, not invented
		t.Fatalf("FiringAt=%v", in.FiringAt)
	}
	if !in.EndAt.Equal(testStart.Add(4 * step)) {
		t.Fatalf("EndAt=%v", in.EndAt)
	}
}

// alert firing at range end remains open (no invented recovery).
func TestAlertFiringAtRangeEndOpen(t *testing.T) {
	step := time.Minute
	n := 10
	r := raw("fp", map[string]string{"alertname": "X"}, []int{8, 9}, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 1 {
		t.Fatalf("got %d", len(incs))
	}
	in := incs[0]
	if !in.EndAt.IsZero() || in.EndAt != (time.Time{}) {
		t.Fatalf("EndAt should be zero=open, got %v", in.EndAt)
	}
	if in.UnknownEnd {
		t.Fatal("open incident should not be UnknownEnd")
	}
}

// active at k=0 AND still active at end -> open + started-before-range.
func TestActiveWholeRange(t *testing.T) {
	step := time.Minute
	n := 5
	all := []int{0, 1, 2, 3, 4}
	r := raw("fp", map[string]string{"alertname": "X"}, all, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 1 {
		t.Fatalf("got %d", len(incs))
	}
	in := incs[0]
	if !in.StartedBeforeRange || !in.UnknownStart {
		t.Fatalf("flags %+v", in)
	}
	if !in.EndAt.IsZero() {
		t.Fatalf("should be open, EndAt=%v", in.EndAt)
	}
}

// 7. historical range ending in the past: still-firing at end is open, NOT currently firing.
func TestRangeEndingInPastOpenIncident(t *testing.T) {
	step := time.Minute
	n := 6
	r := raw("fp", map[string]string{"alertname": "X"}, []int{4, 5}, nil, n)
	incs := reconstructRange(r, testStart, step, n, false)
	if len(incs) != 1 || !incs[0].EndAt.IsZero() {
		t.Fatalf("open at range end required: %+v", incs)
	}
	// nothing implies currently firing; model has no "currently firing" claim
}

// 8. unknown start time (first observation after a gap / started before range).
func TestUnknownStartTime(t *testing.T) {
	step := time.Minute
	n := 12
	// active at k=0 => started before range (unknown start)
	r := raw("fp", map[string]string{"alertname": "X"}, []int{0, 1}, nil, n)
	if in := reconstructRange(r, testStart, step, n, false)[0]; !in.UnknownStart || !in.StartedBeforeRange {
		t.Fatalf("unknown start not set: %+v", in)
	}
}

// 9. missing samples: ordinary missing series => inferred recovery; suspect
// isolated hole => uncertainty (UnknownEnd/UnknownStart).
func TestMissingSamples(t *testing.T) {
	step := time.Minute
	n := 12
	// ordinary missing series at end => recovery inferred at first inactive k
	r1 := raw("fp", map[string]string{"alertname": "X"}, []int{2, 3}, nil, n)
	in := reconstructRange(r1, testStart, step, n, false)[0]
	if in.UnknownEnd {
		t.Fatalf("ordinary recovery should not be UnknownEnd: %+v", in)
	}
	if !in.EndAt.Equal(testStart.Add(4 * step)) {
		t.Fatalf("EndAt=%v", in.EndAt)
	}

	// isolated hole inside active span => suspect, split with unknown flags
	r2 := raw("fp", map[string]string{"alertname": "X"}, []int{2, 3, 5, 6}, nil, n) // missing k=4
	got := reconstructRange(r2, testStart, step, n, false)
	if len(got) != 2 {
		t.Fatalf("isolated hole: want 2 incidents, got %d", len(got))
	}
	if !got[0].UnknownEnd || !got[1].UnknownStart {
		t.Fatalf("isolated hole should set unknown flags: %+v %+v", got[0], got[1])
	}
}

// 10. incomplete data: NaN-valued samples are unknown, not confirmed recovery.
func TestIncompleteDataNaN(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, []int{2, 3, 5, 6}, nil, n)
	r.firing = append(r.firing, rawSample{k: 4, unknown: true})
	normalizeSamples(&r.firing)
	got := reconstructRange(r, testStart, step, n, false)
	if len(got) != 2 {
		t.Fatalf("want 2 incidents, got %d", len(got))
	}
	if !got[0].UnknownEnd {
		t.Fatalf("NaN end should be UnknownEnd: %+v", got[0])
	}
	if !got[1].UnknownStart {
		t.Fatalf("restart after unknown should be UnknownStart: %+v", got[1])
	}
}

// firing -> pending adjacent: firing lifecycle ended + new pending lifecycle
// started; not merged; pendingAt never lands after firingAt. (lead review)
func TestFiringThenPendingAdjacentSplits(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, []int{2, 3}, []int{4, 5}, n)
	got := reconstructRange(r, testStart, step, n, true)
	if len(got) != 2 {
		t.Fatalf("firing->pending adjacent should split into 2, got %d: %+v", len(got), got)
	}
	firing, pending := got[0], got[1]
	if firing.FiringAt.IsZero() || firing.PendingAt.After(firing.FiringAt) && !firing.PendingAt.IsZero() {
		t.Fatalf("firing incident pendingAt ordering wrong: %+v", firing)
	}
	// first incident is firing-only, ended at k=4
	if !firing.FiringAt.Equal(testStart.Add(2*step)) || !firing.EndAt.Equal(testStart.Add(4*step)) {
		t.Fatalf("firing incident: %+v", firing)
	}
	if !firing.PendingAt.IsZero() {
		t.Fatalf("firing incident got pendingAt from next lifecycle: %v", firing.PendingAt)
	}
	// second incident is pending-only, started k=4
	if !pending.PendingAt.Equal(testStart.Add(4*step)) || !pending.FiringAt.IsZero() {
		t.Fatalf("pending incident: %+v", pending)
	}
	if pending.ID == firing.ID {
		t.Fatal("shared ID across split")
	}
}

// ordinary pending->firing is NOT split (same incident).
func TestPendingToFiringNotSplit(t *testing.T) {
	step := time.Minute
	n := 12
	r := raw("fp", map[string]string{"alertname": "X"}, []int{3, 4}, []int{2, 3}, n)
	got := reconstructRange(r, testStart, step, n, true)
	if len(got) != 1 {
		t.Fatalf("pending->firing must not split, got %d", len(got))
	}
	if !got[0].PendingAt.Before(got[0].FiringAt) {
		t.Fatalf("pendingAt after firingAt: %+v", got[0])
	}
}

// 11. different alerts sharing an alert name are distinct identities.
func TestDifferentAlertsSharingAlertName(t *testing.T) {
	step := time.Minute
	n := 8
	a := raw("fpA", map[string]string{"alertname": "TargetDown", "instance": "server01"}, []int{1, 2}, nil, n)
	b := raw("fpB", map[string]string{"alertname": "TargetDown", "instance": "server02"}, []int{1, 2}, nil, n)
	ta := reconstructRange(a, testStart, step, n, false)[0]
	tb := reconstructRange(b, testStart, step, n, false)[0]
	if ta.Fingerprint == tb.Fingerprint || ta.ID == tb.ID {
		t.Fatal("merged distinct alerts sharing alertname")
	}
}

// 12. different alerts sharing an instance are distinct identities.
func TestDifferentAlertsSharingInstance(t *testing.T) {
	step := time.Minute
	n := 8
	a := raw("fpA", map[string]string{"alertname": "A", "instance": "server01"}, []int{1, 2}, nil, n)
	b := raw("fpB", map[string]string{"alertname": "B", "instance": "server01"}, []int{1, 2}, nil, n)
	ta := reconstructRange(a, testStart, step, n, false)[0]
	tb := reconstructRange(b, testStart, step, n, false)[0]
	if ta.Fingerprint == tb.Fingerprint || ta.ID == tb.ID {
		t.Fatal("merged distinct alerts sharing instance")
	}
}

// 13. arbitrary custom labels preserved + affect identity.
func TestArbitraryCustomLabels(t *testing.T) {
	labels := map[string]string{
		"alertname": "HaproxyHasNoAliveBackends", "alertgroup": "haproxy",
		"instance": "server01:7000", "servicename": "bcs-minio", "proxy": "minio",
		"severity": "critical", "custom_thing": "x-y-z", "k8s_namespace": "prod",
	}
	step := time.Minute
	n := 8
	r := raw(Fingerprint(labels), labels, []int{1, 2}, nil, n)
	in := reconstructRange(r, testStart, step, n, false)[0]
	if len(in.Labels) != len(labels) {
		t.Fatalf("labels not preserved: %+v", in.Labels)
	}
	for k, v := range labels {
		if in.Labels[k] != v {
			t.Fatalf("label %q=%q", k, in.Labels[k])
		}
	}
	// a different `proxy` value is a different identity
	other := cloneLabels(labels)
	other["proxy"] = "other"
	if Fingerprint(labels) == Fingerprint(other) {
		t.Fatal("proxy not part of identity")
	}
}

// 14. canonical label identity.
func TestCanonicalLabelIdentity(t *testing.T) {
	a := map[string]string{"alertname": "X", "instance": "y", "severity": "critical"}
	b := map[string]string{"severity": "critical", "instance": "y", "alertname": "X"} // order
	if Canonical(a) != Canonical(b) {
		t.Fatalf("canonical differs: %s vs %s", Canonical(a), Canonical(b))
	}
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("fingerprint differs by order")
	}
	// escaping robustness
	c := map[string]string{"k": `a","x="b`, "x": "z"}
	if Canonical(c) == Canonical(map[string]string{"k": `a`, "x": `x="b","x":"z`}) {
		t.Fatal("canonical collision")
	}
}

// 15. short incidents at supported query resolutions.
func TestShortIncidentsAtQueryResolutions(t *testing.T) {
	for _, step := range []time.Duration{15 * time.Second, 30 * time.Second, time.Minute} {
		n := 40
		// single-point incident at k=5
		r := raw("fp", map[string]string{"alertname": "X"}, []int{5}, nil, n)
		got := reconstructRange(r, testStart, step, n, false)
		if len(got) != 1 {
			t.Fatalf("step=%v: short incident lost, got %d", step, len(got))
		}
		if !got[0].FiringAt.Equal(testStart.Add(5*step)) || !got[0].EndAt.Equal(testStart.Add(6*step)) {
			t.Fatalf("step=%v: %+v", step, got[0])
		}
		if got[0].EndAt.Sub(got[0].FiringAt) != step {
			t.Fatalf("step=%v duration=%v", step, got[0].EndAt.Sub(got[0].FiringAt))
		}
	}
}

// supported range presets produce valid grids.
func TestRangePresets(t *testing.T) {
	for _, d := range []time.Duration{time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour} {
		if err := ValidateRange(testStart, testStart.Add(d)); err != nil {
			t.Fatalf("preset %v rejected: %v", d, err)
		}
		step := chooseStep(d)
		if step < minStep {
			t.Fatalf("preset %v step=%v below min", d, step)
		}
		// total points bounded
		n := len(gridTimes(testStart, testStart.Add(d), step))
		if n > maxPoints+2 {
			t.Fatalf("preset %v points=%d exceeds bound", d, n)
		}
	}
	if err := ValidateRange(testStart, testStart.Add(-time.Hour)); err == nil {
		t.Fatal("end<start accepted")
	}
}

// occurrence counting per fingerprint.
func TestOccurrences(t *testing.T) {
	d := &Dataset{Incidents: []Incident{
		{Fingerprint: "x", FiringAt: testStart},
		{Fingerprint: "x", FiringAt: testStart.Add(time.Hour)},
		{Fingerprint: "x", PendingAt: testStart}, // pending-only
		{Fingerprint: "y", FiringAt: testStart},
	}}
	f, p := d.Occurrences("x")
	if f != 2 || p != 1 {
		t.Fatalf("occurrences firing=%d pendingOnly=%d", f, p)
	}
}

// pending visibility disabled must ignore pending data entirely; firing
// reconstruction matches a firing-only reconstruction (IDs stable).
func TestPendingHiddenDoesNotAffectFiring(t *testing.T) {
	step := time.Minute
	n := 12
	firing := []int{3, 4, 5}
	withPending := raw("fp", map[string]string{"alertname": "X"}, firing, []int{1, 2, 3}, n)
	firingOnly := raw("fp", map[string]string{"alertname": "X"}, firing, nil, n)

	hidden := reconstructRange(withPending, testStart, step, n, false)
	plain := reconstructRange(firingOnly, testStart, step, n, false)
	if len(hidden) != len(plain) || len(hidden) != 1 {
		t.Fatalf("len %d vs %d", len(hidden), len(plain))
	}
	a, b := hidden[0], plain[0]
	if a.ID != b.ID || !a.FiringAt.Equal(b.FiringAt) || !a.EndAt.Equal(b.EndAt) {
		t.Fatalf("hidden pending altered firing: %+v vs %+v", a, b)
	}
	if !a.PendingAt.IsZero() {
		t.Fatalf("PendingAt leaked while hidden: %v", a.PendingAt)
	}
}
