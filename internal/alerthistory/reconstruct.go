package alerthistory

import (
	"sort"
	"time"
)

// obsState is the observed state at one grid point.
type obsState uint8

const (
	stateInactive obsState = iota
	statePending
	stateFiring
	stateUnknown
)

func (s obsState) active() bool { return s == statePending || s == stateFiring }

// rawSample is one reconstructed observation at grid index k.
type rawSample struct {
	k       int
	unknown bool // NaN-valued sample: not active but not confirmed inactive
}

// rawIdentity holds all retained samples for one canonical identity.
type rawIdentity struct {
	canonical   string
	labels      map[string]string
	fingerprint string
	firing      []rawSample
	pending     []rawSample
}

func cloneLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (r *rawIdentity) clone() *rawIdentity {
	return &rawIdentity{
		canonical:   r.canonical,
		labels:      cloneLabels(r.labels),
		fingerprint: r.fingerprint,
		firing:      append([]rawSample(nil), r.firing...),
		pending:     append([]rawSample(nil), r.pending...),
	}
}

func normalizeSamples(s *[]rawSample) {
	if len(*s) == 0 {
		return
	}
	sort.SliceStable(*s, func(i, j int) bool {
		if (*s)[i].k != (*s)[j].k {
			return (*s)[i].k < (*s)[j].k
		}
		// confirmed observations before unknown at same k
		return !(*s)[i].unknown && (*s)[j].unknown
	})
	out := (*s)[:0]
	prevK := -1
	for _, v := range *s {
		if v.k == prevK {
			// prefer confirmed active observation at a duplicated k
			if !v.unknown && len(out) > 0 && out[len(out)-1].unknown {
				out[len(out)-1] = v
			}
			continue
		}
		out = append(out, v)
		prevK = v.k
	}
	*s = out
}

// buildState merges firing/pending raw samples into one per-k state grid;
// firing takes precedence over pending; an unknown observation never
// overrides a confirmed active observation.
func buildState(r *rawIdentity, n int, pendingVisible bool) []obsState {
	firing := buildGrid(r.firing, n, stateFiring)
	pending := buildGrid(r.pending, n, statePending)
	s := make([]obsState, n)
	for k := 0; k < n; k++ {
		f, p := firing[k], pending[k]
		switch {
		case f.active():
			s[k] = stateFiring
		case pendingVisible && p.active():
			s[k] = statePending
		case f == stateUnknown || pendingVisible && p == stateUnknown:
			s[k] = stateUnknown
		default:
			s[k] = stateInactive
		}
	}
	return s
}

// applySuspect upgrades an inactive grid point to `unknown` when it is a
// clearly suspect gap: either an isolated hole (active on both sides) for
// this identity, or a cross-identity simultaneous drop at this k. Real TSDB
// stales are omitted, so ordinary missing series still mean inferred
// recovery; only suspect gaps gain an uncertainty signal. partial marks the
// whole request partial.
func applySuspect(s []obsState, suspectK map[int]bool) {
	n := len(s)
	for k := 0; k < n; k++ {
		if s[k] != stateInactive {
			continue
		}
		isolated := k > 0 && k < n-1 && s[k-1].active() && s[k+1].active()
		if isolated || suspectK[k] {
			s[k] = stateUnknown
		}
	}
}

// reconstructFromState reconstructs incidents for one identity from its
// merged per-k state. pendingOnly incidents are emitted only when
// pendingVisible; firing incidents are always emitted with stable IDs.
func reconstructFromState(fingerprint string, labels map[string]string, s []obsState, times []time.Time, step time.Duration, pendingVisible bool) []Incident {
	n := len(s)
	var out []Incident
	for k := 0; k < n; {
		if !s[k].active() {
			k++
			continue
		}
		// incident spans [startK, lastActiveK]; split on a firing->pending
		// boundary: a firing incident ended and a new pending lifecycle
		// started at the same instant (no inactive point between).
		startK := k
		pendingAt := -1
		firingAt := -1
		lastActiveK := k
		j := k
		for j < n && s[j].active() {
			if j > startK && s[j] == statePending && s[j-1] == stateFiring {
				break
			}
			if s[j] == statePending && pendingAt < 0 {
				pendingAt = j
			}
			if s[j] == stateFiring && firingAt < 0 {
				firingAt = j
			}
			lastActiveK = j
			j++
		}
		endK := lastActiveK + 1 // first k after last active; n => still active at range end
		open := endK >= n

		// pending-only incident: active pending but never fired.
		pendingOnly := firingAt < 0

		inc := Incident{
			ID:          "",
			Fingerprint: fingerprint,
			Labels:      cloneLabels(labels),
		}
		if pendingAt >= 0 {
			inc.PendingAt = times[pendingAt]
		}
		if firingAt >= 0 {
			inc.FiringAt = times[firingAt]
		}

		// range boundary at start
		if startK == 0 {
			inc.StartedBeforeRange = true
			inc.UnknownStart = true
			// active at k=0: onset time equals range start (a lower bound),
			// not a fabricated original start.
		} else if s[startK-1] == stateUnknown {
			inc.UnknownStart = true
		}

		if !open {
			inc.EndAt = times[endK]
			// If the k that ends the incident is itself an unknown observation
			// (not a confirmed inactive point), recovery is unreliable.
			if s[endK] == stateUnknown {
				inc.UnknownEnd = true
			}
		}

		if pendingOnly {
			if !pendingVisible {
				k = endK
				continue
			}
			inc.ID = pendingID(fingerprint, inc.PendingAt)
		} else {
			inc.ID = firingID(fingerprint, inc.FiringAt)
		}

		out = append(out, inc)
		k = endK
	}

	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Start(pendingVisible), out[j].Start(pendingVisible)
		if !si.Equal(sj) {
			return si.Before(sj)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// reconstruct builds incidents for one identity (no cross-identity suspect).
func reconstruct(r *rawIdentity, times []time.Time, step time.Duration, pendingVisible bool) []Incident {
	n := len(times)
	if n == 0 {
		return nil
	}
	s := buildState(r, n, pendingVisible)
	applySuspect(s, nil)
	return reconstructFromState(r.fingerprint, r.labels, s, times, step, pendingVisible)
}

func buildGrid(samples []rawSample, n int, active obsState) []obsState {
	g := make([]obsState, n)
	for _, s := range samples {
		if s.k < 0 || s.k >= n {
			continue
		}
		if s.unknown {
			if g[s.k] != active {
				g[s.k] = stateUnknown
			}
		} else {
			g[s.k] = active
		}
	}
	return g
}

func firingID(fp string, onset time.Time) string {
	return fp + "|firing|" + itoa(onset.UTC().UnixMilli())
}

func pendingID(fp string, onset time.Time) string {
	return fp + "|pending|" + itoa(onset.UTC().UnixMilli())
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
