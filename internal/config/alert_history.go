package config

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// AlertHistoryColumns customizes the historical views on one connection.
// The timeline's graph, time and event state are always shown.
type AlertHistoryColumns struct {
	Timeline, Incidents []Column
}

func yamlAlertHistoryColumns(node yaml.Node) (AlertHistoryColumns, error) {
	var out AlertHistoryColumns
	if node.Kind == 0 {
		return out, nil
	}
	n := unalias(&node)
	if n.Kind != yaml.MappingNode {
		return out, fmt.Errorf("alert_history: expected a mapping")
	}
	for i := 0; i < len(n.Content); i += 2 {
		key, list := n.Content[i].Value, unalias(n.Content[i+1])
		var columns *[]Column
		switch key {
		case "timeline_columns":
			columns = &out.Timeline
		case "incident_columns":
			columns = &out.Incidents
		default:
			return out, fmt.Errorf("alert_history: unknown property %q", key)
		}
		if *columns != nil || list.Kind != yaml.SequenceNode || len(list.Content) == 0 {
			return out, fmt.Errorf("alert_history.%s: expected one nonempty list", key)
		}
		for j, item := range list.Content {
			col, err := yamlColumn(unalias(item), "source")
			if err == nil && !validHistoryColumn(col.Field, key == "incident_columns") {
				err = fmt.Errorf("unknown source %q (use labels.<name> for a historical label)", col.Field)
			}
			if err != nil {
				return out, fmt.Errorf("alert_history.%s[%d]: %w", key, j, err)
			}
			*columns = append(*columns, col)
		}
	}
	return out, nil
}

func validHistoryColumn(source string, incidents bool) bool {
	if label, ok := LabelName(source); ok {
		return strings.TrimSpace(label) != ""
	}
	switch source {
	case "alertname", "instance", "severity":
		return true
	case "start", "end", "state", "duration", "occurrences":
		return incidents
	default:
		return false
	}
}

const DefaultAlertHistoryRange = 8 * time.Hour

type AlertHistory struct {
	DefaultRange time.Duration `toml:"default_range" yaml:"default_range"`
	ShowPending  bool          `toml:"show_pending" yaml:"show_pending"`
}

func AlertHistoryRanges() []time.Duration {
	return []time.Duration{
		time.Hour, 4 * time.Hour, DefaultAlertHistoryRange, 12 * time.Hour,
		24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour,
	}
}

func (h *AlertHistory) decodeYAML(node *yaml.Node) error {
	n := unalias(node)
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("expected a mapping")
	}
	for i := 0; i < len(n.Content); i += 2 {
		key, value := n.Content[i].Value, unalias(n.Content[i+1])
		switch key {
		case "default_range":
			if value.ShortTag() != "!!str" {
				return fmt.Errorf("default_range must be a duration string")
			}
		case "show_pending":
			if value.ShortTag() != "!!bool" {
				return fmt.Errorf("show_pending must be a boolean")
			}
		default:
			return fmt.Errorf("unknown property %q", key)
		}
	}
	return n.Decode(h)
}
