// Package alerthistory reconstructs alert incidents from historical TSDB observations.
package alerthistory

import "time"

// Incident is one lifecycle, keyed by its complete identifying label set and
// firing onset (or pending onset for incidents that never fired).
type Incident struct {
	ID, Fingerprint string
	Labels          map[string]string

	// First observations, inclusive of the range start. Zero denotes absence.
	PendingAt, FiringAt time.Time
	// EndAt is the first inferred recovery or unknown observation. It is zero
	// for incidents active at the last observation in the requested range.
	EndAt              time.Time
	StartedBeforeRange bool
	// UnknownStart marks a first observation after a gap, and UnknownEnd
	// distinguishes an unreliable end from an inferred recovery.
	UnknownStart, UnknownEnd bool
}

// Start returns the first observation visible with the given pending setting.
func (i Incident) Start(showPending bool) time.Time {
	if !i.PendingAt.IsZero() && (showPending || i.FiringAt.IsZero()) {
		return i.PendingAt
	}
	return i.FiringAt
}

// StartBeforeRange reports whether the visible start was already active at
// the boundary. An incident pending at the boundary can start firing later.
func (i Incident) StartBeforeRange(showPending bool) bool {
	return i.StartedBeforeRange && i.Start(showPending).Equal(i.Start(true))
}

// StartUncertain reports whether the visible start follows a data gap.
func (i Incident) StartUncertain(showPending bool) bool {
	return i.UnknownStart && i.Start(showPending).Equal(i.Start(true))
}

// Availability describes the evidence for interpreting a successful request.
type Availability uint8

const (
	Observed Availability = iota
	NoActivity
	InsufficientData
)
