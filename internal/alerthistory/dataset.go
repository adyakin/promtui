package alerthistory

import "time"

// Dataset is an immutable reconstructed historical snapshot for one range.
// Timeline and Incidents views share it; switching representations must not
// re-query. Once returned, callers must not mutate it.
type Dataset struct {
	Start, End time.Time
	Step       time.Duration

	Incidents    []Incident
	HasPending   bool
	Availability Availability
	Warnings     []string

	// raw caches retained samples per canonical identity for lazy pending
	// upgrades and pending toggles without re-fetching. Private; never mutated.
	raw map[string]*rawIdentity

	// queriedFiring/queriedPending record what was fetched from the backend.
	partial  bool
	inactive bool
	// baseWarnings are network-level warnings (not availability notes), kept
	// so lazy rebuilds recompute output Warnings without duplicating.
	baseWarnings []string
}

// SameRange reports whether d covers exactly [start,end].
func (d *Dataset) SameRange(start, end time.Time) bool {
	return d != nil && d.Start.Equal(start.UTC()) && d.End.Equal(end.UTC())
}

// Occurrences returns, for a fingerprint, counts of firing incidents and
// pending-only incidents in this dataset (section 11 repeated-incident info).
func (d *Dataset) Occurrences(fingerprint string) (firing int, pendingOnly int) {
	for _, inc := range d.Incidents {
		if inc.Fingerprint != fingerprint {
			continue
		}
		if inc.FiringAt.IsZero() {
			pendingOnly++
		} else {
			firing++
		}
	}
	return firing, pendingOnly
}
