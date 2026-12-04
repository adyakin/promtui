# Alert History

Press `H` in the Alerts tab (`1`) to cycle through its three views.
**Current** shows active alerts from
Alertmanager, **History** shows historical transitions, and **Incidents** shows
one row per lifecycle. Start with the last eight hours to review what fired,
what recovered, and what was still active at the end of the range.

## Read the timeline

History lists the oldest events first. Each incident has a colored text lane
from its first visible observation to recovery or an uncertain end. Lanes
remain stable while you scroll and are reused once an incident ends. When
incidents overlap, the graph keeps its width bounded; overflow rows still
show their event, alert, and state. The timeline works in plain-text terminals.

Select any event to emphasize its incident's entire path: the connector
becomes heavier, its event markers stand out, and matching rows are bold.
The cursor row is highlighted separately. Press `[` for the first visible
event (including pending when shown) or `]` for recovery or an uncertain
end. An incident still open at the end of the range has no end row to jump to.
`+` marks an event in the shared overflow lane; it does not mark a
relationship to a neighboring row.

Incidents shows the start, end, duration, and state for each lifecycle. A
repeated firing creates another incident even when all labels match. Open an
incident with `Enter` to see the full identifying labels and occurrence
counts for that alert within the loaded range. With `ui.mouse: true`, you
can also click to select, double-click for details, and scroll with the wheel.
Only the State and Severity cells are tinted. Red `FIRING AT RANGE END`
means the alert was firing at the last observation in the selected window;
green `OK` indicates an inferred recovery.

## Customize the columns

Set `alert_history` on a YAML connection to choose which columns appear and
in what order. For example, show `servicename` in place of `instance`:

```yaml
connections:
  vm:
    url: http://vmselect:8481/select/0/prometheus
    alert_history:
      timeline_columns:
        - {source: alertname, weight: 2}
        - {source: labels.servicename, title: Service}
      incident_columns:
        - {source: start}
        - {source: state}
        - {source: alertname, weight: 2}
        - {source: labels.servicename, title: Service}
        - {source: severity}
        - {source: duration}
        - {source: end}
```

Both lists use the same `source`, `title`, `width` or `weight`, and `extract`
options as [named Alerts views](configuration.md#named-alerts-views).
Use `labels.<name>` for any historical label. Built-in sources for both lists
are `alertname`, `instance`, and `severity`; `start`, `end`, `state`,
`duration`, and `occurrences` are also available in Incidents. History always
shows Graph, Time, and State before your columns. Omit either list to keep its
default layout. Filtering still searches the full historical label set.

## Range, pending, and search

Press `t` to choose **1h**, **4h**, **8h**, **12h**, **24h**, **48h**, or **7d**.
Choose **Custom** to enter a fixed start and end in the
[configured time zone](configuration.md#time-zone). RFC3339 values with explicit
offsets also work, including during a repeated hour at a daylight-saving transition.
History and Incidents
share the range and the loaded data; `v` switches between them. Pressing `R`
advances a relative range to the present and keeps a fixed range unchanged.
The Current view keeps its own search and
selection and follows its existing refresh settings.

Pending is off by default. Press `Space` to see the pending stages of firing
incidents as well as incidents that cleared before firing. Firing duration
is measured from firing, separately from any observed pending time. Adjust
the initial range and pending visibility in
[`alerts.history`](configuration.md#alert-history).

Press `/` to search. Multiple terms must all match; for example
`TargetDown severity:critical proxy:"public API"`. Search matches the full
historical label set and keeps all visible events of each matching incident
together. History and Incidents share a search independent of Current Alerts.
Changing search does not query the backend again.

Use the global [`alerts.ignore_alertnames`](configuration.md#ignore-alert-names)
list to hide noisy alerts and their timeline lanes. Press `I` to show or hide
ignored alerts without refreshing or clearing your search.

## Troubleshoot a historical incident

Select an incident or an event belonging to it:

- `p` opens a PromQL range graph around the incident, using the current rule
  with a simple outer threshold removed and instance labels applied when
  PromTUI can verify the scope. Read the query notice to see what changed.
- `P` loads the original current rule expression into the editor without
  running it.
- `r` opens the matching current rule in Rules.

This works after recovery as long as a matching rule is still available.
If several rules match, choose by source, rule group, and expression.
The Rules API supplies the **current** definition, which might have changed
since the incident. Switch back to Alerts (`1` or `Alt+1`) to resume review.

## Required data and interpretation

PromTUI reconstructs history in memory from the query connection's `ALERTS`
series. Prometheus generally stores these metrics for its own rules.
VictoriaMetrics needs alert state series persisted by vmalert remote write
or equivalent existing infrastructure. The Alertmanager endpoint does not
supply resolved history; historical labels do not imply that annotations,
receivers, or silence information are available.

Identity includes every label except the metric name and `alertstate`.
Different custom labels or replica labels produce separate incidents.
Times are sample-based observations or inferences; the displayed resolution
helps explain apparent shifts in onset or recovery. A firing observation at
the range start is marked as already firing, and its observed duration is a
lower bound. An open incident was active at the end of the selected range;
that does not establish its state now.

Short transitions can fall between observations. Backend lookback or
staleness can shift recovery times; an outage, remote-write loss, or other
gap can make an end uncertain. PromTUI distinguishes insufficient evidence
from a query failure or an observed quiet window. Empty `ALERTS` results
alone cannot prove that no incidents occurred.

An eight-hour view samples every 15 seconds. Longer ranges use a larger
step to keep requests practical; use a shorter range to investigate brief
transitions. The app reads in bounded time chunks and does not apply the
PromQL graph's series limit to history. `ALERTS_FOR_STATE` is not required:
it can carry activation time, which may precede the transition to firing.
