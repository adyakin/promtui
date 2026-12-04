package app

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"promtui/internal/config"
	"promtui/internal/ui"
)

// history custom range sentinel appended after presets.
const historyCustomLabel = "Custom start & end…"

func (h *alertHistoryState) rangeOptions() []time.Duration {
	return config.AlertHistoryRanges()
}

func (m *Model) openHistoryRange() {
	h := &m.alertHistory
	h.rangeOpen = true
	h.customMode = false
	h.customErr = ""
	// current selection
	ranges := h.rangeOptions()
	h.rangeRow = 0
	for i, d := range ranges {
		if h.rng.kind == historyRangeRelative && h.rng.span == d {
			h.rangeRow = i
		}
	}
	if h.rng.kind == historyRangeAbsolute {
		h.rangeRow = len(ranges) // custom row
	}
	m.mouseModal()
	m.mouse.last = mouseClick{}
	m.cancelHistoricalAlertNavigation() // overlay captures focus
}

func (m *Model) closeHistoryRange() {
	h := &m.alertHistory
	h.rangeOpen = false
	h.customMode = false
	h.customErr = ""
	m.mouseModal()
	m.mouse.last = mouseClick{}
	m.cancelHistoricalAlertNavigation()
}

func (m *Model) alertHistoryRangeKey(key string) tea.Cmd {
	h := &m.alertHistory
	ranges := h.rangeOptions()

	if h.customMode {
		return m.alertHistoryRangeCustomKey(key)
	}

	n := len(ranges) + 1 // + custom
	switch key {
	case "esc":
		m.closeHistoryRange()
	case "up", "k":
		h.rangeRow = max(0, h.rangeRow-1)
	case "down", "j":
		h.rangeRow = min(n-1, h.rangeRow+1)
	case "home":
		h.rangeRow = 0
	case "end":
		h.rangeRow = n - 1
	case "enter", " ":
		if h.rangeRow >= len(ranges) {
			// enter custom mode; seed fields
			h.customMode = true
			h.customFocus = 0
			h.customErr = ""
			loc := m.opt.Location
			start, end := h.bounds(time.Now())
			h.customStart = start.In(loc).Format(time.RFC3339)
			h.customEnd = end.In(loc).Format(time.RFC3339)
			if h.rng.kind == historyRangeAbsolute {
				h.customStart = start.In(loc).Format(time.RFC3339Nano)
				h.customEnd = end.In(loc).Format(time.RFC3339Nano)
			}
			return nil
		}
		span := ranges[h.rangeRow]
		h.rangeOpen = false
		return m.setHistoryRange(historyRange{kind: historyRangeRelative, span: span, label: historySpanLabel(span)})
	}
	return nil
}

func (m *Model) alertHistoryRangeCustomKey(key string) tea.Cmd {
	h := &m.alertHistory
	field := &h.customStart
	if h.customFocus == 1 {
		field = &h.customEnd
	}
	switch key {
	case "esc":
		h.customMode = false
		h.customErr = ""
	case "tab", "shift+tab", "down", "up":
		h.customFocus = 1 - h.customFocus
	case "enter":
		start, end, err := parseCustomRange(h.customStart, h.customEnd, m.opt.Location, time.Now())
		if err != nil {
			h.customErr = err.Error()
			return nil
		}
		h.rangeOpen = false
		h.customMode = false
		h.customErr = ""
		return m.setHistoryRange(historyRange{kind: historyRangeAbsolute, start: start, end: end, label: "custom"})
	case "backspace":
		*field = trimLastRune(*field)
	case "ctrl+u":
		*field = ""
	default:
		if key == "space" {
			key = " "
		}
		if len(key) == 1 && len(*field) < 64 {
			*field += key
		}
	}
	return nil
}

func trimLastRune(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return string(r[:len(r)-1])
}

var customRangeLayouts = []string{
	"2006-01-02 15:04",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"15:04",
}

func parseCustomRange(startStr, endStr string, loc *time.Location, now time.Time) (time.Time, time.Time, error) {
	start, err := parseHistoryTime(strings.TrimSpace(startStr), loc, now)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start: %v", err)
	}
	end, err := parseHistoryTime(strings.TrimSpace(endStr), loc, now)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end: %v", err)
	}
	if !end.After(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("end must be after start")
	}
	return start, end, nil
}

func parseHistoryTime(s string, loc *time.Location, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	for _, layout := range customRangeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			if layout == "15:04" {
				now := now.In(loc)
				t = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
			}
			wall, err := resolveWallTime(t, loc)
			if err != nil {
				return time.Time{}, fmt.Errorf("%w (or use RFC3339 with an offset)", err)
			}
			return wall, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time %q", s)
}

func (m *Model) alertHistoryRangeLayer() *lipgloss.Layer {
	h := &m.alertHistory
	if h.customMode {
		return m.alertHistoryRangeCustomLayer()
	}
	ranges := h.rangeOptions()
	n := len(ranges) + 1
	width := min(34, m.width-2)
	room := min(n, max(1, m.height-4))
	first := dialogStart(h.rangeRow, n, room)
	last := min(first+room, n)
	lines := make([]string, 0, room)
	for i := first; i < last; i++ {
		var text string
		if i >= len(ranges) {
			text = historyCustomLabel
		} else {
			text = windowLabel(ranges[i])
			if h.rng.kind == historyRangeRelative && h.rng.span == ranges[i] {
				text += " (current)"
			}
		}
		lines = append(lines, dialogRow(ui.Plain(text), "", width-2, i == h.rangeRow))
	}
	x := max(0, (m.width-width)/2)
	y := max(0, (m.height-len(lines)-4)/2)
	m.mouseDialog(x, y, width, len(lines), m.alertHistoryRangeMouseKey)
	m.mouseRows(x+1, y+1, width-2, first, last, "history ranges",
		func(i int) string { return fmt.Sprintf("%d", i) }, func(i int) tea.Cmd { h.rangeRow = i; return nil }, m.mousePaneEnter)
	return lipgloss.NewLayer(renderFrame("Time range", "", lines, width, true, dialogSurface)).X(x).Y(y).Z(1)
}

func (m *Model) alertHistoryRangeMouseKey(key string) tea.Cmd {
	switch key {
	case "up", "down", "home", "end":
		return m.alertHistoryRangeKey(key)
	case "enter":
		return m.alertHistoryRangeKey("enter")
	}
	return nil
}

func (m *Model) alertHistoryRangeCustomLayer() *lipgloss.Layer {
	h := &m.alertHistory
	width := min(56, m.width-2)
	lines := []string{
		dialogSurface.Render("  Start: " + h.customStart + caret(h.customFocus == 0)),
		dialogSurface.Render("  End:   " + h.customEnd + caret(h.customFocus == 1)),
		dialogSurface.Render("  Time zone: " + m.opt.Location.String()),
		dialogSurface.Render("  Formats: 2006-01-02 15:04 · 2006-01-02 · RFC3339 · 15:04"),
	}
	if h.customErr != "" {
		lines = append(lines, detailError.Render("  "+h.customErr))
	}
	x := max(0, (m.width-width)/2)
	y := max(0, (m.height-len(lines)-4)/2)
	m.mouseDialog(x, y, width, len(lines), func(key string) tea.Cmd { return m.alertHistoryRangeCustomKey(key) })
	m.mouseRows(x+1, y+1, width-2, 0, 2, "custom range field", func(i int) string { return fmt.Sprint(i) },
		func(i int) tea.Cmd { h.customFocus = i; return nil }, nil)
	return lipgloss.NewLayer(renderFrame("Custom range", "", lines, width, true, dialogSurface)).X(x).Y(y).Z(1)
}

func caret(on bool) string {
	if on {
		return "▏"
	}
	return ""
}

// alertHistoryHelpLayer renders history-mode help.
func (m *Model) alertHistoryHelpLayer() *lipgloss.Layer {
	h := &m.alertHistory
	lines := historyHelpLines()
	width := min(72, m.width-4)
	room := min(len(lines), m.height-4)
	start := min(h.helpScroll, max(0, len(lines)-room))
	end := min(start+room, len(lines))
	rendered := make([]string, 0, room)
	for _, line := range lines[start:end] {
		rendered = append(rendered, dialogSurface.Render(" "+line))
	}
	x := max(0, (m.width-width)/2)
	y := max(0, (m.height-room-3)/2)
	m.mouseDialog(x, y, width, room, m.paneKey)
	return lipgloss.NewLayer(renderFrame("Alerts history help", "", rendered, width, true, dialogSurface)).X(x).Y(y).Z(1)
}

func historyHelpLines() []string {
	return []string{
		"H: cycle Current → History → Incidents → Current",
		"v: toggle History / Incidents (no re-query)",
		"I: toggle alert names hidden by alerts.ignore_alertnames",
		"t: historical time range; presets or custom times in the configured time zone; default 8h",
		"space: toggle pending visibility (fetch pending lazily once; no repeated queries)",
		"R: explicit historical refresh (relative range re-anchors to now; absolute retained)",
		"/: historical search (separate from Current); Enter apply; Esc cancel",
		"  search: AND terms · field:value · labels.<name> · arbitrary labels · quoted values",
		"s: cycle incident sorting (Start / End / Duration / Severity / Alert / Occurrences)",
		"↑/↓ PgUp/PgDn Home/End: navigate; End jumps to newest events",
		"[ / ]: jump to the selected incident's first / end event",
		"Enter or double-click: historical details; Esc: close",
		"p: scoped troubleshooting graph · P: original expression · r: current rule (list + details)",
		"y: copy labels · ?: help · q: quit",
		"Firing duration measured from firing transition; ≥ lower bound; ? unknown end",
		"ALREADY FIRING: active before range; FIRING at range end stays open; PENDING-only when enabled",
	}
}
