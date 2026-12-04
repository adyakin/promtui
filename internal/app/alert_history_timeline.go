package app

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"promtui/internal/alerthistory"
	"promtui/internal/config"
	"promtui/internal/graph"
)

const (
	// maxHistoryGraphLanes bounds concurrent graph lanes. Incidents that would
	// need a further lane share a compact overflow lane; every event stays
	// readable. Graph width never consumes the whole terminal.
	maxHistoryGraphLanes = 8
	// historyGraphCellWidth is the terminal cell width of one lane.
	historyGraphCellWidth = 2
	// historyOverflowLane is the lane index used for compact overflow.
	historyOverflowLane = maxHistoryGraphLanes
	// historyGraphWidth is the constant rendered graph width in cells.
	historyGraphWidth = (maxHistoryGraphLanes + 1) * historyGraphCellWidth

	historyTimeFormat      = "15:04"
	historyCompactTime     = "02 15:04"
	historyDatedTimeFormat = "2006-01-02 15:04"

	// Graph node glyphs. State is never communicated by color alone.
	historyNodeStart    = "●" // pending / firing / already-firing onset
	historyNodeEnd      = "○" // inferred recovery
	historyNodeUnknown  = "?" // unknown terminal event
	historyNodeThrough  = "│" // active lane passing through this row
	historyNodeOverflow = "+" // compact overflow representation
)

// historyEventKind classifies one lifecycle transition on the timeline.
type historyEventKind uint8

const (
	historyEventPending historyEventKind = iota
	historyEventFiring
	historyEventAlreadyFiring // firing onset not visible at range start
	historyEventResolved      // inferred recovery
	historyEventUnknownEnd    // unknown terminal event (UnknownEnd)
)

// orderKey gives deterministic ordering for events sharing a timestamp:
// pending before firing before end, starts before ends for one incident.
func (k historyEventKind) orderKey() int {
	switch k {
	case historyEventPending:
		return 1
	case historyEventFiring, historyEventAlreadyFiring:
		return 2
	default: // historyEventResolved, historyEventUnknownEnd
		return 3
	}
}

func (k historyEventKind) isEnd() bool {
	return k == historyEventResolved || k == historyEventUnknownEnd
}

func (k historyEventKind) glyph() string {
	switch k {
	case historyEventResolved:
		return historyNodeEnd
	case historyEventUnknownEnd:
		return historyNodeUnknown
	default:
		return historyNodeStart
	}
}

// historyEvent is one chronological lifecycle transition rendered on the
// timeline. Incident indexes the passed (already filtered) incident set.
// Fields below Incident/At are private graph layout, filled by historyTimeline.
type historyEvent struct {
	Incident int
	At       time.Time

	kind            historyEventKind
	lane            int   // graph lane; historyOverflowLane when overflow
	overflow        bool  // incident rendered in the compact overflow lane
	through         []int // other active lanes spanning this row, sorted
	overflowThrough bool
}

type historyEventSpan struct {
	first, last int
}

func historyEventSpans(events []historyEvent, count int) []historyEventSpan {
	spans := make([]historyEventSpan, count)
	for i := range spans {
		spans[i].first = -1
	}
	for i, event := range events {
		span := &spans[event.Incident]
		if span.first < 0 {
			span.first = i
		}
		span.last = i
	}
	return spans
}

type historyRowFocus struct {
	selected, related bool
	lane              int // -1 when the selected incident doesn't cross this row.
}

// historyTimeline builds the chronological event list for a filtered incident
// set. Events are oldest first; ties are broken deterministically (pending →
// firing → end, then incident index, then kind). Graph lanes are assigned when
// an incident begins, kept stable until it ends, released after recovery and
// reused; layout is independent of any viewport and computed once here.
//
// With showPending=false pending-only incidents are hidden and pending events
// are omitted; firing/recovery events are preserved. The incident model itself
// is unchanged, so toggling pending only re-runs this layout.
func historyTimeline(incidents []alerthistory.Incident, showPending bool) []historyEvent {
	events := make([]historyEvent, 0, len(incidents)*2)

	for idx, inc := range incidents {
		firing := !inc.FiringAt.IsZero()
		// Pending-only incidents (never fired) are visible only with pending.
		if !firing && (!showPending || inc.PendingAt.IsZero()) {
			continue
		}
		if showPending && !inc.PendingAt.IsZero() {
			events = append(events, historyEvent{Incident: idx, At: inc.PendingAt, kind: historyEventPending})
		}
		if firing {
			kind := historyEventFiring
			if inc.StartBeforeRange(false) {
				// Do not invent a new firing onset at the range boundary.
				kind = historyEventAlreadyFiring
			}
			events = append(events, historyEvent{Incident: idx, At: inc.FiringAt, kind: kind})
		}
		if !inc.EndAt.IsZero() {
			kind := historyEventResolved
			if inc.UnknownEnd {
				kind = historyEventUnknownEnd
			}
			events = append(events, historyEvent{Incident: idx, At: inc.EndAt, kind: kind})
		}
	}

	slices.SortStableFunc(events, func(a, b historyEvent) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		if c := cmp.Compare(a.kind.orderKey(), b.kind.orderKey()); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Incident, b.Incident); c != 0 {
			return c
		}
		return cmp.Compare(a.kind, b.kind)
	})

	assignLanes(events)
	return events
}

// assignLanes performs deterministic interval-graph lane allocation. A lane is
// claimed at an incident's first event, stable while active, released on end,
// and reused. Incidents beyond maxHistoryGraphLanes share the overflow lane.
func assignLanes(events []historyEvent) {
	var active [maxHistoryGraphLanes]bool
	overflow := 0
	lanes := make(map[int]int)
	for idx := range events {
		e := &events[idx]
		lane, exists := lanes[e.Incident]
		if !exists {
			lane = slices.Index(active[:], false)
			if lane == -1 {
				lane = historyOverflowLane
				overflow++
			} else {
				active[lane] = true
			}
			lanes[e.Incident] = lane
		}
		e.lane, e.overflow = lane, lane == historyOverflowLane
		e.overflowThrough = overflow > 1 || overflow == 1 && !e.overflow
		for i, occupied := range active {
			if occupied && i != lane {
				e.through = append(e.through, i)
			}
		}
		if e.kind.isEnd() {
			if e.overflow {
				overflow--
			} else {
				active[lane] = false
			}
			delete(lanes, e.Incident)
		}
	}
}

func (c timelineColumns) header() string {
	graphTitle := "Graph"
	if c.graph < len(graphTitle) {
		graphTitle = "·"
	}
	return c.row(graphTitle, "Time", "State", historyColumnHeadings(c.fields))
}

// Only the viewport renders event rows; lane layout is already computed.
func (c timelineColumns) eventRow(event historyEvent, incident alerthistory.Incident, f historyRowFocus) string {
	state := historyEventState(event, incident)
	if c.state < len("ALREADY FIRING") && event.kind == historyEventAlreadyFiring {
		state = "<FIRING"
	}
	if !f.selected {
		state = historyEventStyle(event, incident).Render(state)
	}
	var fields strings.Builder
	for i, col := range c.fields {
		if i > 0 {
			fields.WriteByte(' ')
		}
		value := historyLabelsValue(incident.Labels, col.Field)
		tint := historySeverityCellTint(col.Field, value)
		if !f.selected && tint != nil {
			fields.WriteString(historyTableCell(historyCellValue(col.Column, value), col.width, false, tint))
		} else {
			fields.WriteString(alertColumn(historyCellValue(col.Column, value), col.width))
		}
	}
	row := c.row(renderHistoryGraph(event, c.graph, f), event.At.In(c.location).Format(c.format), state, fields.String())
	if f.selected {
		return emphasisHistoryRow(row, selectedRowStyle)
	}
	if f.related {
		return emphasisHistoryRow(row, lipgloss.NewStyle())
	}
	return row
}

func emphasisHistoryRow(row string, base lipgloss.Style) string {
	// Restart the outer emphasis after any colored graph or state cell.
	prefix, _, _ := strings.Cut(base.Bold(true).Render("x"), "x")
	row = strings.NewReplacer("\x1b[m", "\x1b[m"+prefix, ansi.ResetStyle, ansi.ResetStyle+prefix).Replace(row)
	return base.Bold(true).Render(row)
}

type timelineColumns struct {
	width, graph, state int
	format              string
	fields              []alertTableColumn
	location            *time.Location
}

func historyTimelineColumns(width int, dated bool, fields []config.Column, loc *time.Location) timelineColumns {
	c := timelineColumns{width: max(0, width), graph: min(historyGraphWidth, max(2, width/12*2)), format: historyTimeFormat, location: loc}
	if dated {
		c.format = historyDatedTimeFormat
		if width < 50 {
			c.format = historyCompactTime
		}
	}
	remaining := width - c.graph - len(c.format) - 2
	c.state = min(20, max(7, remaining/3))
	fieldWidth := max(1, remaining-c.state)
	if len(fields) > 0 {
		c.fields = layoutHistoryColumns(fields, fieldWidth)
	} else {
		alert := alertTableColumn{Column: config.Column{Field: "alertname", Title: "Alert"}, width: fieldWidth}
		if fieldWidth >= 22 {
			instanceWidth := fieldWidth / 3
			alert.width -= instanceWidth + 1
			c.fields = []alertTableColumn{alert, {Column: config.Column{Field: "instance", Title: "Instance"}, width: instanceWidth}}
		} else {
			c.fields = []alertTableColumn{alert}
		}
	}
	return c
}

func (c timelineColumns) row(graph, stamp, state, fields string) string {
	row := timelineColumn(graph, c.graph) + timelineColumn(stamp, len(c.format)) + " " +
		timelineColumn(state, c.state) + " " + fields
	return timelineColumn(row, c.width)
}

func timelineColumn(text string, width int) string {
	if width == 0 {
		return ""
	}
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", width-ansi.StringWidth(text))
}

func historyEventStyle(event historyEvent, incident alerthistory.Incident) lipgloss.Style {
	switch event.kind {
	case historyEventPending:
		return detailWarning
	case historyEventFiring, historyEventAlreadyFiring:
		if tint := alertSeverityTint(incident.Labels["severity"]); tint != nil {
			return lipgloss.NewStyle().Foreground(tint)
		}
		return detailWarning
	case historyEventResolved:
		return detailSuccess
	default:
		return detailMissing
	}
}

// historyEventState renders the readable state column for an event, including
// duration presentation owned by the timeline. FIRING duration is measured
// from the firing transition (not pending); started-before-range / unknown
// start marks the duration as a lower bound (≥). Recovered incidents show OK.
func historyEventState(event historyEvent, incident alerthistory.Incident) string {
	switch event.kind {
	case historyEventPending:
		if incident.StartBeforeRange(true) {
			return "<PENDING"
		}
		return "PENDING"
	case historyEventFiring:
		if incident.StartUncertain(false) {
			return "?FIRING"
		}
		return "FIRING"
	case historyEventAlreadyFiring:
		return "ALREADY FIRING"
	case historyEventUnknownEnd:
		return "UNKNOWN"
	case historyEventResolved:
		if dur := historyEndDuration(incident, event.At); dur != "" {
			return "OK · " + dur
		}
		return "OK"
	default:
		return "UNKNOWN"
	}
}

// historyEndDuration formats the incident's active duration at end time.
func historyEndDuration(incident alerthistory.Incident, endAt time.Time) string {
	start := incident.Start(false)
	if start.IsZero() || !endAt.After(start) {
		return ""
	}
	dur := alertDuration(start, endAt)
	if incident.StartBeforeRange(false) || incident.StartUncertain(false) {
		return "≥" + dur
	}
	return dur
}

// renderHistoryGraph collapses lanes beyond the terminal's graph budget into
// the last column. A resize changes presentation but leaves lane assignments
// and the event selected by the viewport intact.
func renderHistoryGraph(event historyEvent, width int, focus historyRowFocus) string {
	parts := make([]string, width/historyGraphCellWidth)
	for i := range parts {
		parts[i] = "  "
	}
	last := len(parts) - 1
	overflow := event.overflowThrough
	for _, lane := range event.through {
		if lane < last {
			parts[lane] = laneStyle(lane).Render(historyNodeThrough) + " "
		} else {
			overflow = true
		}
	}
	if overflow {
		parts[last] = laneStyle(historyOverflowLane).Render("┊") + " "
	}
	if event.lane < last {
		parts[event.lane] = laneStyle(event.lane).Render(event.kind.glyph()) + " "
	} else {
		parts[last] = laneStyle(historyOverflowLane).Render(historyNodeOverflow) + " "
	}
	if focus.lane >= 0 {
		lane := min(focus.lane, last)
		style := laneStyle(focus.lane).Faint(false).Bold(true)
		if focus.related || focus.selected {
			glyph := event.kind.glyph()
			switch glyph {
			case historyNodeStart:
				glyph = "◉"
			case historyNodeEnd:
				glyph = "◎"
			}
			parts[lane] = style.Render(glyph) + " "
		} else if lane == last {
			// Keep an unrelated overflow event's marker in its original cell.
			marker := "┊"
			if event.lane >= last {
				marker = historyNodeOverflow
			}
			parts[lane] = detailMissing.Render(marker) + style.Render("┃")
		} else {
			parts[lane] = style.Render("┃") + " "
		}
	}
	return strings.Join(parts, "")
}

// laneStyle returns a stable theme-compatible color for a graph lane.
func laneStyle(lane int) lipgloss.Style {
	if lane == historyOverflowLane {
		return detailMissing
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(graph.Color(lane)))
}
