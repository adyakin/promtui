package config

import (
	"strings"
	"testing"
	"time"
)

func TestGlobalTimezone(t *testing.T) {
	for _, tc := range []struct{ path, config, want string }{
		{"config.yaml", "", time.Local.String()},
		{"config.yaml", "general:\n  timezone: local\n", time.Local.String()},
		{"config.yaml", "general:\n  timezone: Europe/Moscow\n", "Europe/Moscow"},
		{"config.toml", "[general]\ntimezone = \"UTC\"\n", "UTC"},
	} {
		cfg, err := decode(tc.path, []byte(tc.config))
		if err != nil || cfg.Location == nil || cfg.Location.String() != tc.want {
			t.Errorf("decode %q: location %v, error %v", tc.config, cfg.Location, err)
		}
	}
	if cfg, err := LoadDefault(t.TempDir()); err != nil || cfg.Location != time.Local {
		t.Errorf("built-in defaults should use system local time: %v, %v", cfg.Location, err)
	}
	if _, err := decode("config.yaml", []byte("general:\n  timezone: Europe/NoSuchCity\n")); err == nil || !strings.Contains(err.Error(), "general.timezone") {
		t.Fatalf("invalid time zone did not name the config key: %v", err)
	}
}
