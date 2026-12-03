package app

import (
	"strings"

	"promtui/internal/alerthistory"
	"promtui/internal/config"
)

// incidentMatches applies the shared parsed-search evaluator to a whole
// incident. Unqualified terms match any label value plus identity/state fields;
// field:value qualifies a label (arbitrary) or built-in; missing labels don't
// match. Filtering never hides an incident's lifecycle events partially.
func incidentMatches(inc alerthistory.Incident, s parsedSearch) bool {
	return s.matches(
		func(f fuzzyFilter) bool { return incidentAnyMatch(inc, f) },
		func(field string) string { return incidentField(inc, field) },
	)
}

func incidentAnyMatch(inc alerthistory.Incident, f fuzzyFilter) bool {
	if len(f) == 0 {
		return true
	}
	// match any label key or value, and identity/state fields
	if matchLabels(f, inc.Labels) {
		return true
	}
	for _, v := range []string{
		inc.Labels["alertname"], inc.Labels["instance"], inc.Labels["severity"],
		inc.Labels["alertgroup"], inc.Fingerprint, inc.ID, incidentState(inc, false),
	} {
		if v != "" && f.matches(v) {
			return true
		}
	}
	return false
}

// incidentField resolves a field-qualified term. Built-ins: alertname, severity,
// instance, state, duration label passthrough, fingerprint, id. labels.<name> or
// arbitrary <name> reads the label; annotations aren't present in ALERTS.
func incidentField(inc alerthistory.Incident, field string) string {
	switch field {
	case "alertname":
		return inc.Labels["alertname"]
	case "severity":
		return inc.Labels["severity"]
	case "instance":
		return inc.Labels["instance"]
	case "state":
		return incidentState(inc, false)
	case "fingerprint":
		return inc.Fingerprint
	case "id":
		return inc.ID
	}
	if name, ok := config.LabelName(field); ok {
		return inc.Labels[name]
	}
	if strings.HasPrefix(field, "annotations.") {
		return "" // historical ALERTS has no annotations; missing labels don't match
	}
	// arbitrary label name
	return inc.Labels[field]
}
