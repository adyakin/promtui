package alerthistory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"promtui/internal/api"
)

// Query expressions. Primary metric ALERTS; states fetched separately so
// pending can be lazily added and so lazy upgrade does not re-fetch firing.
const (
	queryFiring  = `ALERTS{alertstate="firing"}`
	queryPending = `ALERTS{alertstate="pending"}`
)

const (
	minStep       = 15 * time.Second
	maxPoints     = 6000 // sensible bound on total grid points per range
	maxChunkPoint = 1000 // bounded per-request window (points per series)
	maxWarnings   = 64
)

// ValidateRange checks a historical range. The requested presets 1h, 4h, 8h,
// 12h, 24h, 48h and 7d are always allowed; any start<end range is permitted.
func ValidateRange(start, end time.Time) error {
	if end.Before(start) {
		return &DataError{Kind: DataErrorRange, Op: "range", Err: errors.New("end before start")}
	}
	return nil
}

// ChooseStep exposes the effective historical resolution for a range so the
// UI can display it. It picks a fine step (>=15s), never the coarse
// graph-oriented reduction, and bounds total grid points for long ranges.
func ChooseStep(start, end time.Time) time.Duration { return chooseStep(end.Sub(start)) }

func chooseStep(d time.Duration) time.Duration {
	if d <= 0 {
		return minStep
	}
	step := d / time.Duration(maxPoints)
	if step < minStep {
		step = minStep
	}
	step = step.Round(time.Second)
	if step < time.Second {
		step = time.Second
	}
	return step
}

// Load retrieves historical ALERTS for [start,end] and reconstructs incidents.
//
// showPending controls whether pending-state series are retrieved and
// pending/pending-only lifecycles are emitted. Firing incident IDs are stable
// across pending toggles.
//
// previous=nil for initial loads, explicit refresh, or range changes.
// previous must be the same-range dataset for lazy upgrade: when previous is
// non-nil and covers exactly [start,end], firing data is NOT re-fetched;
// pending is fetched once when showPending is true and pending was not already
// loaded, and disabling pending rebuilds from cache without any request.
//
// Context/timeout: callers wrap ctx with their request timeout (e.g. the app's
// requestTimeout); Load propagates cancellation and never returns partial
// data. On any error the returned dataset is nil.
//
// Errors distinguish transport failure (backend unavailable; native
// *url.Error/net.Error/context.Canceled, see errors.As/errors.Is and
// IsTransport) from API response failure and payload problems (typed
// *DataError, see IsDataError; underlying *api.ResponseError). A successful
// query with no alert activity is NOT an error: it is reported via
// Dataset.Availability (NoActivity vs InsufficientData vs Observed).
func Load(ctx context.Context, client api.Client, start, end time.Time, showPending bool, previous *Dataset) (*Dataset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start = start.UTC()
	end = end.UTC()
	if err := ValidateRange(start, end); err != nil {
		return nil, err
	}

	// Lazy upgrade / pending toggle on the same range without re-fetching.
	if previous.SameRange(start, end) && previous.raw != nil {
		if showPending == previous.HasPending {
			return previous, nil
		}
		return rebuildFromPrevious(ctx, client, start, end, showPending, previous)
	}

	step := chooseStep(end.Sub(start))
	times := gridTimes(start, end, step)
	stepMs := step.Milliseconds()
	if stepMs <= 0 {
		stepMs = 1
	}

	raw := map[string]*rawIdentity{}
	var warnings []string

	partial, inactive := false, false
	// firing
	if err := fetchInto(ctx, client, queryFiring, start, end, step, stepMs, times, stateFiring, raw, &warnings, &partial, &inactive); err != nil {
		return nil, err
	}
	// pending (optional)
	hasPending := false
	if showPending {
		if err := fetchInto(ctx, client, queryPending, start, end, step, stepMs, times, statePending, raw, &warnings, &partial, &inactive); err != nil {
			return nil, err
		}
		hasPending = true
	}

	ds := buildDataset(start, end, step, times, raw, hasPending, showPending, warnings, partial, inactive)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ds, nil
}

func rebuildFromPrevious(ctx context.Context, client api.Client, start, end time.Time, showPending bool, previous *Dataset) (*Dataset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	step := previous.Step
	if step <= 0 {
		step = chooseStep(end.Sub(start))
	}
	times := gridTimes(start, end, step)
	stepMs := step.Milliseconds()
	if stepMs <= 0 {
		stepMs = 1
	}

	// clone raw cache; never mutate previous.
	raw := make(map[string]*rawIdentity, len(previous.raw))
	for k, v := range previous.raw {
		raw[k] = v.clone()
	}
	warnings := append([]string(nil), previous.baseWarnings...)

	hasPending := previous.HasPending
	partial, inactive := previous.partial, previous.inactive
	if showPending && !previous.HasPending {
		// lazy upgrade: fetch pending only; cached firing is reused.
		if err := fetchInto(ctx, client, queryPending, start, end, step, stepMs, times, statePending, raw, &warnings, &partial, &inactive); err != nil {
			return nil, err
		}
		hasPending = true
	}
	// if showPending==false, rebuild from cache without any request.

	ds := buildDataset(start, end, step, times, raw, hasPending, showPending, warnings, partial, inactive)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ds, nil
}

func buildDataset(start, end time.Time, step time.Duration, times []time.Time, raw map[string]*rawIdentity, hasPending bool, showPending bool, warnings []string, partial, inactive bool) *Dataset {
	keys := sortedKeys(raw)
	n := len(times)

	// per-identity merged state (before suspect upgrades)
	states := make(map[string][]obsState, len(keys))
	for _, key := range keys {
		states[key] = buildState(raw[key], n, showPending)
	}

	// cross-identity simultaneous drop: a grid point with no active identity
	// where neighbours have active identities => clearly suspect gap.
	suspectGlobal := map[int]bool{}
	if n > 1 && len(keys) > 0 {
		activeCount := make([]int, n)
		for _, s := range states {
			for k := 0; k < n; k++ {
				if s[k].active() {
					activeCount[k]++
				}
			}
		}
		for k := 1; k < n-1; k++ {
			if activeCount[k] == 0 && activeCount[k-1] > 0 && activeCount[k+1] > 0 {
				suspectGlobal[k] = true
			}
		}
	}

	var incidents []Incident
	for _, key := range keys {
		s := states[key]
		applySuspect(s, suspectGlobal)
		id := raw[key]
		rebuilt := reconstructFromState(id.fingerprint, id.labels, s, times, step, showPending)
		if partial {
			for i := range rebuilt {
				rebuilt[i].UnknownStart = true
				rebuilt[i].UnknownEnd = !rebuilt[i].EndAt.IsZero()
			}
		}
		incidents = append(incidents, rebuilt...)
	}
	sort.SliceStable(incidents, func(i, j int) bool {
		si, sj := incidents[i].Start(showPending), incidents[j].Start(showPending)
		if !si.Equal(sj) {
			return si.Before(sj)
		}
		if incidents[i].Fingerprint != incidents[j].Fingerprint {
			return incidents[i].Fingerprint < incidents[j].Fingerprint
		}
		return incidents[i].ID < incidents[j].ID
	})

	baseWarnings := append([]string(nil), warnings...)
	availability := InsufficientData
	if !partial {
		switch {
		case len(incidents) > 0:
			availability = Observed
		case inactive && len(raw) == 0:
			availability = NoActivity
		}
	}
	if len(warnings) > maxWarnings {
		warnings = warnings[:maxWarnings]
	}

	return &Dataset{
		Start:        start,
		End:          end,
		Step:         step,
		Incidents:    incidents,
		HasPending:   hasPending,
		Availability: availability,
		Warnings:     warnings,
		raw:          raw,
		partial:      partial,
		inactive:     inactive,
		baseWarnings: baseWarnings,
	}
}

// fetchInto queries one state across bounded time-window chunks and merges
// samples into raw. Any error cancels; nothing partial is returned.
func fetchInto(ctx context.Context, client api.Client, query string, start, end time.Time, step time.Duration, stepMs int64, times []time.Time, kind obsState, raw map[string]*rawIdentity, warnings *[]string, partial, inactive *bool) error {
	n := len(times)
	if n == 0 {
		return nil
	}
	startMs := start.UnixMilli()

	chunkPoints := maxChunkPoint
	for k0 := 0; k0 < n; {
		if err := ctx.Err(); err != nil {
			return err
		}
		k1 := min(k0+chunkPoints-1, n-1)
		qstart := times[k0]
		// Irregular right endpoint needs its own evaluation; a range query
		// starting on the grid would otherwise never evaluate exactly there.
		if k1 == n-1 && k0 < k1 && times[k1].Sub(times[k1-1]) != step {
			k1--
		}
		qend := times[k1]

		form := url.Values{
			"query":   {query},
			"start":   {qstart.UTC().Format(time.RFC3339Nano)},
			"end":     {qend.UTC().Format(time.RFC3339Nano)},
			"step":    {formatStep(step)},
			"nocache": {"1"}, // VictoriaMetrics can otherwise realign the grid.
		}
		resp, err := client.QueryRange(ctx, form)
		if err != nil {
			if errors.Is(err, api.ErrQueryResponseTooLarge) && k1 > k0 {
				chunkPoints = max(1, (k1-k0+1)/2)
				continue
			}
			return wrapQueryErr(query, err)
		}
		*partial = *partial || resp.Partial
		if len(resp.Warnings) > 0 {
			*warnings = append(*warnings, resp.Warnings...)
			for _, w := range resp.Warnings {
				if strings.Contains(w, "partial") {
					*partial = true
				}
			}
		}
		matrix, ok := resp.Value.(*model.Matrix)
		if !ok {
			if resp.Value == nil {
				k0 = k1 + 1
				continue
			}
			return &DataError{Kind: DataErrorPayload, Op: query, Err: fmt.Errorf("expected matrix result, got %s", resp.Value.Type())}
		}
		for _, stream := range *matrix {
			if stream == nil {
				continue
			}
			labels := CanonicalLabels(stream.Metric)
			key := canonical(labels)
			for _, pair := range stream.Values {
				tms := pair.Timestamp.Time().UnixMilli()
				if tms < startMs || tms > end.UnixMilli() {
					continue
				}
				kf := float64(tms-startMs) / float64(stepMs)
				k := int(math.Round(kf))
				if k0 == n-1 && tms == qend.UnixMilli() {
					k = k0
				}
				if k < k0 || k > k1 {
					continue // VM cache alignment may return points before start; clamp
				}
				val := float64(pair.Value)
				unknown := math.IsNaN(val)
				if !unknown && val != 1 {
					*inactive = *inactive || val == 0
					continue // not an active observation
				}
				id := raw[key]
				if id == nil {
					id = &rawIdentity{canonical: key, labels: labels, fingerprint: Fingerprint(labels)}
					raw[key] = id
				}
				s := rawSample{k: k, unknown: unknown}
				if kind == statePending {
					id.pending = append(id.pending, s)
				} else {
					id.firing = append(id.firing, s)
				}
			}
		}
		k0 = k1 + 1
	}

	// normalize after merging chunks
	for _, id := range raw {
		if kind == statePending {
			normalizeSamples(&id.pending)
		} else {
			normalizeSamples(&id.firing)
		}
	}
	return nil
}

func wrapQueryErr(query string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err // transport-level cancellation; errors.Is works
	}
	var respErr *api.ResponseError
	if errors.As(err, &respErr) {
		return &DataError{Kind: DataErrorResponse, Op: query, Err: err} // API response failure
	}
	return err // transport failure; native *url.Error/net.Error etc. via errors.As
}

func formatStep(step time.Duration) string {
	return strconv.FormatFloat(step.Seconds(), 'f', -1, 64)
}

func gridTimes(start, end time.Time, step time.Duration) []time.Time {
	if step <= 0 {
		step = minStep
	}
	d := end.Sub(start)
	if d <= 0 {
		return []time.Time{start}
	}
	n := int(d/step) + 1
	times := make([]time.Time, 0, n+1)
	for k := 0; k < n; k++ {
		times = append(times, start.Add(time.Duration(k)*step))
	}
	if !times[len(times)-1].Equal(end) {
		times = append(times, end)
	}
	return times
}

func sortedKeys(m map[string]*rawIdentity) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
