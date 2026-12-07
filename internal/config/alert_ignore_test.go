package config

import (
	"slices"
	"strings"
	"testing"
)

func TestGlobalIgnoredAlertNames(t *testing.T) {
	want := []string{"PostgresqlHighRollbackRate", "DeveloperTestAlert"}
	for _, tc := range []struct{ file, text string }{
		{"config.yaml", "alerts:\n  ignore_alertnames: [PostgresqlHighRollbackRate, DeveloperTestAlert]\n  history:\n    show_pending: true\n"},
		{"config.toml", "[alerts]\nignore_alertnames = [\"PostgresqlHighRollbackRate\", \"DeveloperTestAlert\"]\n[alerts.history]\nshow_pending = true\n"},
	} {
		cfg, err := decode(tc.file, []byte(tc.text))
		if err != nil || !slices.Equal(cfg.IgnoredAlertNames, want) || !cfg.AlertHistory.ShowPending {
			t.Errorf("%s: got names %v, pending %t, error %v", tc.file, cfg.IgnoredAlertNames, cfg.AlertHistory.ShowPending, err)
		}
	}
	for _, value := range []string{"single", "[123]", `[""]`} {
		_, err := decode("config.yaml", []byte("alerts:\n  ignore_alertnames: "+value))
		if err == nil || !strings.Contains(err.Error(), "alerts.ignore_alertnames") {
			t.Errorf("value %s: expected useful validation error, got %v", value, err)
		}
	}
}
