package config

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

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
