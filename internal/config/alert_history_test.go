package config

import (
	"strings"
	"testing"
	"time"
)

func TestAlertHistoryConfiguration(t *testing.T) {
	tests := []struct {
		name, file, contents string
		want                 AlertHistory
	}{
		{"existing YAML", "config.yaml", "alerts:\n  views:\n    compact:\n      columns: [{source: state}]\n", AlertHistory{DefaultRange: 8 * time.Hour}},
		{"YAML", "config.yaml", "alerts:\n  history:\n    default_range: 168h\n    show_pending: true\n", AlertHistory{DefaultRange: 168 * time.Hour, ShowPending: true}},
		{"existing TOML", "config.toml", "[ui]\nmouse = true\n", AlertHistory{DefaultRange: 8 * time.Hour}},
		{"TOML", "config.toml", "[alerts.history]\ndefault_range = \"4h\"\nshow_pending = true\n", AlertHistory{DefaultRange: 4 * time.Hour, ShowPending: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decode(tt.file, []byte(tt.contents))
			if err != nil || got.AlertHistory != tt.want {
				t.Fatalf("want %+v, got %+v: %v", tt.want, got.AlertHistory, err)
			}
		})
	}
	for _, raw := range []string{
		`{default_range: 2h}`, `{default_range: 8}`, `{show_pending: 'true'}`,
		`{show_pending: false, show_pending: true}`, `{other: true}`, `[]`,
	} {
		_, err := decode("config.yaml", []byte("alerts:\n  history: "+raw))
		if err == nil || !strings.Contains(err.Error(), "alerts.history") {
			t.Errorf("config history %s: expected useful validation error, got %v", raw, err)
		}
	}
}
