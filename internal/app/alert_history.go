package app

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"promtui/internal/alerthistory"
	"promtui/internal/api"
	"promtui/internal/config"
)

// Alert history modes within the Alerts tab (no extra top-level tab).
type alertViewMode uint8

const (
	alertModeCurrent alertViewMode = iota
	alertModeHistory
	alertModeIncidents
)

// historyRangeKind distinguishes a relative window from an absolute range.
type historyRangeKind uint8

const (
	historyRangeRelative historyRangeKind = iota
	historyRangeAbsolute
)

// historyRange is the selected historical window. Relative ranges are anchored
// to "now" at load time; explicit refresh re-anchors. Absolute ranges are kept.
type historyRange struct {
	kind       historyRangeKind
	span       time.Duration // relative window
	start, end time.Time     // absolute window
	label      string        // display label
}

// historyErrKind classifies history load failures for rendering. Historical
// reconstruction still distinguishes availability separately on the dataset.
type historyErrKind uint8

const (
	historyErrNone      historyErrKind = iota
	historyErrTransport                // backend unavailable / timeout / cancellation upstream
	historyErrAPI                      // backend responded with an error / invalid response
)

// occurrenceCounts tracks repeated firing and pending-only incidents per
// fingerprint within the selected range.
type occurrenceCounts struct {
	firing      int // incidents that reached firing
	pendingOnly int // incidents that never fired
}

func (o occurrenceCounts) total() int { return o.firing + o.pendingOnly }

// alertHistoryLoaded is the async result of an alerthistory.Load call.
type alertHistoryLoaded struct {
	requestID uint64
	connKey   string
	start     time.Time
	end       time.Time
	dataset   *alerthistory.Dataset
	err       error
}

// alertHistoryState holds historical-alert UI state, kept separate from the
// Current alerts state so modes preserve independent search/selection/scroll.
type alertHistoryState struct {
	ignore       *alertIgnoreFilter
	ignoredCount int
	mode         alertViewMode

	rng historyRange

	// range overlay (separate state)
	rangeOpen   bool
	rangeRow    int
	customMode  bool
	customFocus int // 0=start,1=end
	customStart string
	customEnd   string
	customErr   string

	// dataset (immutable once loaded; retained during refresh)
	dataset   *alerthistory.Dataset
	loading   bool
	err       error
	errKind   historyErrKind
	requestID uint64
	cancel    context.CancelFunc
	connKey   string
	loadedAt  time.Time

	showPending bool

	// historical search (independent of Current alerts search)
	filter       string
	search       parsedSearch
	input        textinput.Model
	filterAnchor string

	// cached derived data; rebuilt on dataset/filter/pending changes only
	filtered     []alerthistory.Incident // search-matched incidents (timeline set)
	events       []historyEvent          // timeline layout (from Timeline agent)
	eventSpans   []historyEventSpan
	incidentRows []alerthistory.Incident // search-matched + pending filter + sorted
	occurrences  map[string]occurrenceCounts

	// selection & scroll per representation; shared incident selection
	selectedIncident string
	historyRow       int
	historyScroll    int
	incidentRow      int
	incidentScroll   int
	incidentSort     string

	// details overlay (separate state)
	detailsOpen   bool
	details       alerthistory.Incident
	detailsScroll int

	help       bool
	helpScroll int
}

func newAlertHistoryState(opt Options) alertHistoryState {
	input := textinput.New()
	input.Prompt = "  Filter: "
	input.Placeholder = "terms or field:value"
	input.CharLimit = 4096
	input.SetVirtualCursor(false)

	span := opt.AlertHistory.DefaultRange
	if span <= 0 {
		span = config.DefaultAlertHistoryRange
	}
	pending := opt.AlertHistory.ShowPending
	h := alertHistoryState{
		rng:          historyRange{kind: historyRangeRelative, span: span, label: historySpanLabel(span)},
		showPending:  pending,
		input:        input,
		incidentSort: sortIncidentStart,
	}
	return h
}

// Incident sorting fields (existing table sorting conventions).
const (
	sortIncidentStart       = "start"
	sortIncidentEnd         = "end"
	sortIncidentDuration    = "duration"
	sortIncidentSeverity    = "severity"
	sortIncidentName        = "alertname"
	sortIncidentOccurrences = "occurrences"
)

var historyIncidentSorts = []viewSort{
	{sortIncidentStart, "Start"},
	{sortIncidentEnd, "End"},
	{sortIncidentDuration, "Duration"},
	{sortIncidentSeverity, "Severity"},
	{sortIncidentName, "Alert"},
	{sortIncidentOccurrences, "Occurrences"},
}

// historyConnKey identifies the connection for stale-response rejection.
func historyConnKey(c config.Connection) string {
	return c.Name + "\x00" + c.URL
}

func (h *alertHistoryState) historyFilter() string {
	if h.input.Focused() {
		return h.input.Value()
	}
	return h.filter
}

func historySpanLabel(d time.Duration) string {
	s := d.String()
	if d != 0 && d%time.Minute == 0 {
		s = strings.TrimSuffix(s, "0s")
	}
	if d != 0 && d%time.Hour == 0 {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// rangeLabel renders the header range label (adds no date here; date-aware
// formatting is handled at render time).
func (h *alertHistoryState) rangeLabel() string {
	if h.rng.kind == historyRangeAbsolute {
		return "custom"
	}
	return h.rng.label
}

// bounds returns the concrete [start,end] for the current range anchored at now.
func (h *alertHistoryState) bounds(now time.Time) (start, end time.Time) {
	if h.rng.kind == historyRangeAbsolute {
		return h.rng.start, h.rng.end
	}
	end = now.UTC()
	start = end.Add(-h.rng.span)
	return start, end
}

func (h *alertHistoryState) dated(loc *time.Location) bool {
	start, end := h.rangeStartEnd()
	return start.In(loc).Format(time.DateOnly) != end.In(loc).Format(time.DateOnly)
}

// rangeStartEnd returns concrete bounds for navigation (prefer loaded dataset).
func (h *alertHistoryState) rangeStartEnd() (time.Time, time.Time) {
	if h.dataset != nil && !h.dataset.Start.IsZero() {
		return h.dataset.Start, h.dataset.End
	}
	return h.bounds(time.Now())
}

// historyConnKey for current connection on the model.
func (m *Model) historyConnKey() string { return historyConnKey(m.opt.Connection) }

// switchAlertMode cycles Current → History → Incidents → Current.
func (m *Model) switchAlertMode(next alertViewMode) tea.Cmd {
	h := &m.alertHistory
	if h.mode == next {
		return nil
	}
	prev := h.mode
	h.mode = next
	// Mode change is a disallowed context for in-flight historical navigation.
	m.cancelHistoricalAlertNavigation()
	// Close any history-owned overlays; preserve per-mode state.
	h.rangeOpen = false
	h.customMode = false
	h.detailsOpen = false
	h.help = false
	m.mouseModal()
	m.mouse.last = mouseClick{}

	// Entering History for the first time fetches history. History↔Incidents
	// never re-queries; Current is untouched.
	if prev == alertModeCurrent && next != alertModeCurrent {
		m.paneTimer.stop()
		if h.dataset == nil && !h.loading {
			return m.startAlertHistoryLoad(historyLoadOptions{})
		}
		h.rebuild()
		return nil
	}
	// Leaving to Current does not disturb Current alerts state.
	if next == alertModeCurrent {
		return m.alertsOnEntry(time.Now())
	}
	h.rebuild()
	return nil
}

// cycleAlertMode implements H: Current→History→Incidents→Current.
func (m *Model) cycleAlertMode() tea.Cmd {
	h := &m.alertHistory
	switch h.mode {
	case alertModeCurrent:
		return m.switchAlertMode(alertModeHistory)
	case alertModeHistory:
		return m.switchAlertMode(alertModeIncidents)
	default:
		return m.switchAlertMode(alertModeCurrent)
	}
}

func (h *alertHistoryState) stop() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.requestID++
	h.loading = false
}

// historyLoadOptions controls a historical load.
type historyLoadOptions struct {
	upgradePending bool // lazy pending upgrade reusing previous same-range dataset
}

// startAlertHistoryLoad launches async historical retrieval. Previous dataset
// is retained during refresh; stale responses are rejected on receipt.
func (m *Model) startAlertHistoryLoad(opts historyLoadOptions) tea.Cmd {
	h := &m.alertHistory
	if m.quitting {
		return nil
	}
	h.stop() // cancel in-flight; bump serial to ignore stale results
	id := h.requestID

	now := time.Now()
	start, end := h.bounds(now)

	ctx, cancel := context.WithTimeout(context.Background(), m.requestTimeout())
	h.cancel = cancel
	h.loading = true
	h.err = nil
	h.errKind = historyErrNone

	client := api.Client{Base: m.opt.Connection.URL, HTTP: m.connectionHTTP()}
	connKey := m.historyConnKey()
	showPending := h.showPending
	var previous *alerthistory.Dataset
	if opts.upgradePending {
		previous = h.dataset
		if previous != nil {
			start, end = previous.Start, previous.End
		}
	}

	return func() tea.Msg {
		defer cancel()
		ds, err := alerthistory.Load(ctx, client, start, end, showPending, previous)
		return alertHistoryLoaded{requestID: id, connKey: connKey, start: start, end: end, dataset: ds, err: err}
	}
}

// onAlertHistoryLoaded applies an async result with stale-response checks.
func (m *Model) onAlertHistoryLoaded(v alertHistoryLoaded) tea.Cmd {
	h := &m.alertHistory
	// Ignore stale responses: superseded request, cancelled, wrong connection.
	if v.requestID != h.requestID || h.cancel == nil {
		return nil
	}
	if v.connKey != h.connKey {
		// response from a different connection; ignore (connection-change handler cancels)
		return nil
	}
	h.cancel = nil
	h.loading = false

	if v.err != nil {
		if errors.Is(v.err, context.Canceled) {
			// Cancellation/stale: keep prior data, no error banner.
			return nil
		}
		h.err = v.err
		h.errKind = classifyHistoryErr(v.err)
		// Retain previously loaded dataset.
		return nil
	}
	h.err = nil
	h.errKind = historyErrNone
	if v.dataset != nil {
		h.dataset = v.dataset
		h.connKey = v.connKey
		h.loadedAt = time.Now()
	}
	h.rebuild()
	return nil
}

// classifyHistoryErr separates transport failure from API response failure.
func classifyHistoryErr(err error) historyErrKind {
	if err == nil {
		return historyErrNone
	}
	// Cancelled is handled by caller; here it's not a transport fault.
	if errors.Is(err, context.Canceled) {
		return historyErrTransport
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return historyErrTransport
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return historyErrTransport
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return historyErrTransport
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return historyErrTransport
	}
	var urlErr interface{ Timeout() bool }
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return historyErrTransport
	}
	// Hmm: typed data error from alerthistory (if any) is an API/response error.
	return historyErrAPI
}

// explicit historical refresh (R). Relative ranges re-anchor to now; absolute
// ranges retain start/end. Previously loaded data is retained during refresh.
func (m *Model) refreshAlertHistory() tea.Cmd {
	h := &m.alertHistory
	if h.mode == alertModeCurrent {
		return nil
	}
	m.cancelHistoricalAlertNavigation()
	return m.startAlertHistoryLoad(historyLoadOptions{})
}

// togglePending toggles pending visibility. Fetch pending lazily once; reuse
// retrieved data on subsequent toggles; never re-query merely to toggle.
func (m *Model) toggleAlertHistoryPending() tea.Cmd {
	h := &m.alertHistory
	h.showPending = !h.showPending
	m.cancelHistoricalAlertNavigation()
	// Selection stays stable across pending toggles (incident IDs are stable).
	if !h.showPending {
		h.rebuild()
		return nil
	}
	// Enabling pending: reuse if already retrieved; otherwise lazy upgrade.
	if h.dataset != nil && h.dataset.HasPending {
		h.rebuild()
		return nil
	}
	if h.dataset == nil {
		// No dataset yet; a full load with pending enabled.
		return m.startAlertHistoryLoad(historyLoadOptions{})
	}
	// Lazy upgrade without re-fetching firing data.
	return m.startAlertHistoryLoad(historyLoadOptions{upgradePending: true})
}

// setHistoryRange applies a new range, triggering a fresh historical load.
func (m *Model) setHistoryRange(rng historyRange) tea.Cmd {
	h := &m.alertHistory
	h.rng = rng
	h.rangeOpen = false
	h.customMode = false
	h.customErr = ""
	h.resetScrolls()
	m.cancelHistoricalAlertNavigation()
	// Range change → fresh dataset (previous=nil).
	return m.startAlertHistoryLoad(historyLoadOptions{})
}

func (h *alertHistoryState) resetScrolls() {
	h.historyScroll = 0
	h.incidentScroll = 0
	h.historyRow = 0
	h.incidentRow = 0
	h.detailsScroll = 0
}

// rebuild recomputes cached derived data once per change (not per render).
func (h *alertHistoryState) rebuild() {
	filtered := h.filteredIncidents()
	h.filtered = filtered

	// Timeline layout from Timeline agent; computed on changes only.
	h.events = historyTimeline(filtered, h.showPending)
	h.eventSpans = historyEventSpans(h.events, len(filtered))

	// Incident table rows: hide pending-only when pending disabled; sort.
	rows := make([]alerthistory.Incident, 0, len(filtered))
	for _, inc := range filtered {
		if !h.showPending && inc.FiringAt.IsZero() {
			continue // pending-only incidents visible only when pending enabled
		}
		rows = append(rows, inc)
	}
	h.incidentRows = rows
	h.occurrences = h.computeOccurrences()
	h.sortIncidentRows()

	h.clampSelection()
}

func (h *alertHistoryState) sortIncidentRows() {
	occ := h.occurrences
	_, rangeEnd := h.rangeStartEnd()
	slices.SortStableFunc(h.incidentRows, func(a, b alerthistory.Incident) int {
		return compareIncidents(a, b, h.incidentSort, occ, rangeEnd)
	})
}

// filteredIncidents returns incidents matching the shared historical search.
func (h *alertHistoryState) filteredIncidents() []alerthistory.Incident {
	h.ignoredCount = 0
	if h.dataset == nil {
		return nil
	}
	h.search.update(strings.TrimSpace(h.historyFilter()))
	out := make([]alerthistory.Incident, 0, len(h.dataset.Incidents))
	for _, inc := range h.dataset.Incidents {
		if h.ignore.hides(inc.Labels) {
			if h.showPending || !inc.FiringAt.IsZero() {
				h.ignoredCount++
			}
			continue
		}
		if incidentMatches(inc, h.search) {
			out = append(out, inc)
		}
	}
	return out
}

// clampSelection preserves selection by stable incident ID, clamps scrolls.
func (h *alertHistoryState) clampSelection() {
	// restore shared incident selection by ID in both representations
	h.restoreSharedSelection()
	// Timeline selection bounds.
	if len(h.events) == 0 {
		h.historyRow = 0
		h.historyScroll = 0
	} else {
		if h.historyRow >= len(h.events) {
			h.historyRow = len(h.events) - 1
		}
		if h.historyRow < 0 {
			h.historyRow = 0
		}
	}
	// Incident selection bounds.
	if len(h.incidentRows) == 0 {
		h.incidentRow = 0
		h.incidentScroll = 0
	} else {
		if h.incidentRow >= len(h.incidentRows) {
			h.incidentRow = len(h.incidentRows) - 1
		}
		if h.incidentRow < 0 {
			h.incidentRow = 0
		}
	}
}

// restoreSharedSelection maps the shared incident ID to a row/event in each view.
func (h *alertHistoryState) restoreSharedSelection() {
	if h.selectedIncident == "" {
		return
	}
	if idx := incidentIndexByID(h.incidentRows, h.selectedIncident); idx >= 0 {
		h.incidentRow = idx
	}
	if h.historyRow >= 0 && h.historyRow < len(h.events) &&
		h.filtered[h.events[h.historyRow].Incident].ID == h.selectedIncident {
		return
	}
	for i, ev := range h.events {
		if ev.Incident >= 0 && ev.Incident < len(h.filtered) && h.filtered[ev.Incident].ID == h.selectedIncident {
			h.historyRow = i
			break
		}
	}
}

func incidentIndexByID(rows []alerthistory.Incident, id string) int {
	for i, inc := range rows {
		if inc.ID == id {
			return i
		}
	}
	return -1
}

func (h *alertHistoryState) syncSelectedFromEvent() {
	if h.historyRow >= 0 && h.historyRow < len(h.events) {
		ev := h.events[h.historyRow]
		if ev.Incident >= 0 && ev.Incident < len(h.filtered) {
			h.selectedIncident = h.filtered[ev.Incident].ID
		}
	}
}

// computeOccurrences counts incidents per fingerprint across the full dataset
// (not search-filtered). Pending-only counted separately from firing.
func (h *alertHistoryState) computeOccurrences() map[string]occurrenceCounts {
	out := make(map[string]occurrenceCounts)
	if h.dataset == nil {
		return out
	}
	for _, inc := range h.dataset.Incidents {
		c := out[inc.Fingerprint]
		if inc.FiringAt.IsZero() {
			c.pendingOnly++
		} else {
			c.firing++
		}
		out[inc.Fingerprint] = c
	}
	return out
}

func (h *alertHistoryState) occurrenceCount(fingerprint string) occurrenceCounts {
	return h.occurrences[fingerprint]
}

// incidentTotalOccurrences returns total occurrences for a fingerprint.
func (h *alertHistoryState) incidentTotalOccurrences(fingerprint string) int {
	return h.occurrences[fingerprint].total()
}

// compareIncidents sorts incidents. Unknown/missing starts sort last; incomplete
// durations handled; stable tie-break by ID.
func compareIncidents(a, b alerthistory.Incident, field string, occ map[string]occurrenceCounts, rangeEnd time.Time) int {
	switch field {
	case sortIncidentEnd:
		return cmpOr(missingLastTime(a.EndAt, b.EndAt), timeCmp(a.EndAt, b.EndAt), strCmp(a.ID, b.ID))
	case sortIncidentDuration:
		da, oka := incidentDuration(a, rangeEnd)
		db, okb := incidentDuration(b, rangeEnd)
		if oka != okb {
			if oka {
				return -1
			}
			return 1
		}
		if da != db {
			if da < db {
				return -1
			}
			return 1
		}
		return strCmp(a.ID, b.ID)
	case sortIncidentSeverity:
		sa, sb := strings.ToLower(a.Labels["severity"]), strings.ToLower(b.Labels["severity"])
		if n := intCmp(severityRank(sa), severityRank(sb)); n != 0 {
			return n
		}
		if sa != sb {
			return strCmp(sa, sb)
		}
		return strCmp(a.ID, b.ID)
	case sortIncidentName:
		na, nb := a.Labels["alertname"], b.Labels["alertname"]
		if na != nb {
			return strCmp(na, nb)
		}
		return strCmp(a.ID, b.ID)
	case sortIncidentOccurrences:
		ca, cb := occ[a.Fingerprint].total(), occ[b.Fingerprint].total()
		if ca != cb {
			return intCmp(cb, ca) // more occurrences first
		}
		return strCmp(a.ID, b.ID)
	default: // sortIncidentStart
		return cmpOr(missingLastTime(a.Start(true), b.Start(true)), timeCmp(a.Start(true), b.Start(true)), strCmp(a.ID, b.ID))
	}
}

func intCmp(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func strCmp(a, b string) int { return strings.Compare(a, b) }

func cmpOr(parts ...int) int {
	for _, p := range parts {
		if p != 0 {
			return p
		}
	}
	return 0
}

func timeCmp(a, b time.Time) int { return a.Compare(b) }

func missingLastTime(a, b time.Time) int {
	az, bz := a.IsZero(), b.IsZero()
	if az == bz {
		return 0
	}
	if az {
		return 1
	}
	return -1
}

// incidentDuration returns active duration. Unknown start -> not ok. Open
// incidents measure to rangeEnd. Unknown end does not block a raw duration.
func incidentDuration(inc alerthistory.Incident, rangeEnd time.Time) (time.Duration, bool) {
	start := inc.Start(false)
	if start.IsZero() {
		return 0, false
	}
	end := inc.EndAt
	if end.IsZero() {
		end = rangeEnd
	}
	if !end.After(start) {
		return 0, true
	}
	return end.Sub(start), true
}
