package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"promtui/internal/api"
	"promtui/internal/config"
	"promtui/internal/ui"
)

type alertSourceMatch struct {
	index int // Index in both the configured vmalert sources and the Rules tree.
	meta  api.VMAlert
}

type alertSourcesResolved struct {
	serial  uint64
	action  string
	row     alertRow
	matches []alertSourceMatch
	errs    []error
}

type alertSourcePicker struct {
	result alertSourcesResolved
	row    int
	notice string
}

func (m *Model) resolveAlertSources(action string, row alertRow, ref api.VMAlertRef) tea.Cmd {
	sources := m.opt.Connection.VMAlert
	if len(sources) == 0 {
		m.alerts.detailStatus = "No vmalert sources configured for this connection"
		return nil
	}
	ctx := m.beginAlertNavigation(row, "Resolving alert across vmalert sources…")
	serial, timeout, httpClient := m.alertNavigation.serial, m.requestTimeout(), m.connectionHTTP()
	return func() tea.Msg {
		request, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		result := alertSourcesResolved{serial: serial, action: action, row: row, errs: make([]error, len(sources))}
		alerts := make([]api.VMAlert, len(sources))
		var pending sync.WaitGroup
		for i, source := range sources {
			pending.Go(func() {
				client := api.Client{Base: source.URL, HTTP: httpClient}
				alerts[i], result.errs[i] = client.VMAlert(request, ref)
			})
		}
		pending.Wait()
		for i, alert := range alerts {
			if result.errs[i] == nil {
				result.matches = append(result.matches, alertSourceMatch{index: i, meta: alert})
			}
		}
		return result
	}
}

func (m *Model) onAlertSourcesResolved(result alertSourcesResolved) tea.Cmd {
	n := &m.alertNavigation
	if result.serial != n.serial || n.cancel == nil || !m.alertNavigationVisible() {
		return nil
	}
	m.cancelAlertNavigation()
	notice := alertSourceFailures(result.errs, len(result.matches) == 0)
	switch len(result.matches) {
	case 0:
		m.alerts.detailStatus = joinAlertNotice("Alert not resolved across vmalert sources", notice)
	case 1:
		return m.startAlertAction(result.navigation(0, notice))
	default:
		n.picker = &alertSourcePicker{result: result, notice: notice}
		m.alerts.detailStatus = notice
		m.mouseModal()
		m.mouse.last = mouseClick{}
	}
	return nil
}

func (r alertSourcesResolved) navigation(row int, notice string) alertNavigationDone {
	match := r.matches[row]
	return alertNavigationDone{action: r.action, row: r.row, source: match.index, meta: match.meta, notice: notice}
}

func alertSourceFailures(errs []error, includeNotFound bool) string {
	var parts []string
	for _, kind := range []error{api.ErrVMAlertNotFound, api.ErrVMAlertUnavailable, api.ErrVMAlertTimeout, api.ErrVMAlertAuth, api.ErrVMAlertResponse} {
		if kind == api.ErrVMAlertNotFound && !includeNotFound {
			continue
		}
		count := 0
		for _, err := range errs {
			if errors.Is(err, kind) {
				count++
			}
		}
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%s (%d)", kind, count))
		}
	}
	if len(parts) == 0 || includeNotFound {
		return strings.Join(parts, " · ")
	}
	return "vmalert: " + strings.Join(parts, " · ")
}

func (m *Model) alertSourceKey(key string) tea.Cmd {
	p := m.alertNavigation.picker
	if p == nil {
		return nil
	}
	switch key {
	case "up":
		p.row = max(0, p.row-1)
	case "down":
		p.row = min(len(p.result.matches)-1, p.row+1)
	case "esc", "ctrl+c":
		m.cancelAlertNavigation()
	case "enter":
		msg := p.result.navigation(p.row, p.notice)
		m.cancelAlertNavigation()
		return m.startAlertAction(msg)
	}
	return nil
}

func alertSourceName(source config.RuleSource) string {
	if name := ui.Plain(source.Name); strings.TrimSpace(name) != "" {
		return name
	}
	// A configured URL can embed credentials. Display only the endpoint.
	if u, err := url.Parse(source.URL); err == nil && u.Host != "" {
		return ui.Plain(u.Scheme + "://" + u.Host + u.EscapedPath())
	}
	return "Unnamed endpoint"
}

func (m *Model) alertSourceLayer() *lipgloss.Layer {
	p := m.alertNavigation.picker
	width := min(78, m.width-2)
	heading := "Multiple sources returned a matching alert."
	lines := []string{detailDialogRow(" " + ansi.Truncate(heading, width-3, "…"))}
	room := min(len(p.result.matches), m.height-7)
	x, y := (m.width-width)/2, (m.height-room-4)/2
	first := dialogStart(p.row, len(p.result.matches), room)
	m.mouseDialog(x, y, width, room+len(lines), m.alertSourceKey)
	m.mouseRows(x+1, y+1+len(lines), width-2, first, first+room, "vmalert sources", strconv.Itoa,
		func(i int) tea.Cmd { p.row = i; return nil }, m.mousePaneEnter)
	for i, match := range p.result.matches[first : first+room] {
		name := match.meta.Name
		if name == "" {
			name = match.meta.Labels["alertname"]
		}
		if name == "" {
			name = p.result.row.Labels["alertname"]
		}
		source := m.opt.Connection.VMAlert[match.index]
		label := ansi.Truncate(ui.Plain(name), (width-8)/2, "…") + " · " + alertSourceName(source)
		lines = append(lines, dialogRow(label, "", width-2, first+i == p.row))
	}
	return lipgloss.NewLayer(renderFrame("Select vmalert source", "", lines, width, true, dialogSurface)).X(x).Y(y).Z(2)
}
