package alerthistory

import (
	"testing"

	"github.com/prometheus/common/model"
)

func TestCanonicalLabelsDropsNameAndState(t *testing.T) {
	m := model.Metric{
		model.MetricNameLabel: "ALERTS",
		AlertStateLabel:       "firing",
		"alertname":           "X",
		"instance":            "y",
		"severity":            "critical",
		"proxy":               "minio",
		"custom":              "v",
		"empty":               "",
	}
	got := CanonicalLabels(m)
	if _, ok := got[MetricNameLabel]; ok {
		t.Fatal("__name__ retained")
	}
	if _, ok := got[AlertStateLabel]; ok {
		t.Fatal("alertstate retained")
	}
	if got["alertname"] != "X" || got["instance"] != "y" || got["severity"] != "critical" ||
		got["proxy"] != "minio" || got["custom"] != "v" {
		t.Fatalf("identity labels lost: %+v", got)
	}
	if v, ok := got["empty"]; !ok || v != "" {
		t.Fatalf("empty label dropped: %+v", got)
	}
}

func TestFingerprintStableAndDistinct(t *testing.T) {
	base := map[string]string{"alertname": "X", "instance": "y"}
	if Fingerprint(base) != Fingerprint(map[string]string{"instance": "y", "alertname": "X"}) {
		t.Fatal("unstable")
	}
	other := map[string]string{"alertname": "X", "instance": "y", "extra": "z"}
	if Fingerprint(base) == Fingerprint(other) {
		t.Fatal("not distinct")
	}
	if Fingerprint(nil) != Fingerprint(map[string]string{}) {
		t.Fatal("nil vs empty")
	}
}
