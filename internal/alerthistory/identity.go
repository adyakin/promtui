package alerthistory

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"

	"github.com/prometheus/common/model"
)

// MetricNameLabel is the Prometheus metric-name label, excluded from identity.
const MetricNameLabel = "__name__"

// AlertStateLabel is the ALERTS state label, excluded from lifecycle identity.
const AlertStateLabel = "alertstate"

// MetricAlerts is the Prometheus/VictoriaMetrics alert-state metric.
const MetricAlerts = "ALERTS"

// MetricAlertsForState is an optional companion metric carrying state-start
// timestamps. Reconstruction never depends on it.
const MetricAlertsForState = "ALERTS_FOR_STATE"

// CanonicalLabels returns a copy of a series' identifying labels: every label
// is preserved (including arbitrary custom labels) except the metric name
// (__name__) and the alert state label, which is not part of identity.
func CanonicalLabels(m model.Metric) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		name := string(k)
		if name == MetricNameLabel || name == AlertStateLabel {
			continue
		}
		out[name] = string(v)
	}
	return out
}

// canonical form renders sorted key="value" pairs with backslash, quote and
// newline escaping so distinct label sets cannot collide.
func canonical(labels map[string]string) string {
	if len(labels) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Quote(k))
		b.WriteByte('=')
		b.WriteString(strconv.Quote(labels[k]))
	}
	b.WriteByte('}')
	return b.String()
}

// Canonical returns the deterministic canonical string for a label set.
func Canonical(labels map[string]string) string { return canonical(labels) }

// Fingerprint returns a stable sha256 fingerprint of the canonical identity.
func Fingerprint(labels map[string]string) string {
	sum := sha256.Sum256([]byte(canonical(labels)))
	return hex.EncodeToString(sum[:])
}
