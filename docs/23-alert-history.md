# PromTUI — Alert History, Incident Timeline and Historical Troubleshooting

## 1. Goal

Implement historical alert inspection inside PromTUI.

The primary use case is morning incident review: the user opens PromTUI, selects the last eight hours, and immediately sees:

- Which alerts fired overnight.
- Which alerts recovered.
- Which alerts are still firing.
- How long each incident lasted.
- Which alerts repeatedly fired and recovered.
- Which incidents overlapped.
- Historical graphs of the underlying metrics for individual incidents.

The UI should be inspired by the LazyGit commit graph, with colored branches connecting events belonging to the same alert lifecycle.

Use existing Prometheus/VictoriaMetrics historical data. Do not introduce a separate event database, background collector, notification receiver, or external service.

Read and follow the repository's `AGENTS.md` before starting implementation.

## 2. Architectural principles

- Support both Prometheus and VictoriaMetrics.
- Reuse the existing TSDB connection and query API.
- Keep network I/O asynchronous.
- Reuse existing search, time-range, overlay, styling, mouse, and navigation infrastructure.
- Preserve the keyboard-first terminal experience.
- Keep current Alerts functionality unchanged.
- Support ordinary SSH sessions.
- Avoid unnecessary dependencies.
- Keep historical data in memory for the current session.
- Do not require PromTUI to have been running during the historical period.

Separate historical data retrieval, lifecycle reconstruction, timeline layout, and UI integration into independently testable components.

## 3. Alerts modes

Introduce multiple modes within the existing Alerts tab:

- Current — existing active alerts table.
- History — chronological alert event timeline.
- Incidents — one row per reconstructed alert lifecycle.

Do not introduce another top-level tab.

Example headers:

```text
Alerts | View: default
Alerts | History | Range: 8h
Alerts | Incidents | Range: 8h
```

Use an existing mode-switching convention where possible. Inspect current keybindings before assigning new shortcuts.

A possible shortcut is uppercase `H` to switch between Current and History, with a contextual action to switch between Timeline and Incidents.

The exact bindings may be adjusted to avoid conflicts.

Update contextual footer hints and help.

### State preservation

Current, History, and Incidents modes must preserve their respective:

- Search expressions.
- Selection.
- Scroll position.
- Applicable sorting.
- Selected time range.
- Pending-state visibility.

Switching to History must not reset the existing Current Alerts view, saved search, or selected alert.

History and Incidents should share the same historical dataset and selected time range.

Switching between those two representations must not trigger another historical API request.

## 4. Historical data source

Use the existing Prometheus/VictoriaMetrics query infrastructure.

Primary historical metric:

```promql
ALERTS{alertstate="firing"}
```

When pending visibility is enabled, additionally retrieve:

```promql
ALERTS{alertstate="pending"}
```

Alternatively, retrieve both states through a single suitable query.

Use the existing range query API:

```text
GET /api/v1/query_range
```

Preserve configured URL prefixes, authentication, TLS settings, and connection-specific backend behavior.

The historical source is the TSDB associated with the current PromTUI connection.

Do not attempt to retrieve historical resolved alerts from Alertmanager's current alerts API.

### Backend availability

Prometheus normally stores its own alert state metrics.

VictoriaMetrics requires vmalert alert state metrics to have been persisted through remote write or equivalent existing infrastructure.

The user's production VictoriaMetrics installation has already been manually verified to contain historical `ALERTS` metrics.

Nevertheless, handle environments where those metrics are unavailable.

Distinguish:

- Successful query with no alert activity.
- Historical metrics unavailable or insufficient to establish activity.
- Query failure.
- Backend unavailable.

Do not claim that no incidents occurred when historical data is unavailable.

### Optional supporting metrics

Investigate whether `ALERTS_FOR_STATE` can improve lifecycle reconstruction, especially for alerts already active at the beginning of the requested period.

Use it only where its semantics are understood and it provides a clear benefit.

Do not make the entire feature depend on `ALERTS_FOR_STATE` being available.

## 5. Historical time range

Default historical range: last eight hours.

Support presets:

- 1h
- 4h
- 8h
- 12h
- 24h
- 48h
- 7d

Reuse the existing PromQL time-range selection overlay and time-handling infrastructure where practical.

Also support custom start and end times if the existing range selector already provides this functionality.

Examples:

```text
Last 8h
2026-12-03 00:00 — 2026-12-03 08:00
```

Use the application's existing timezone conventions.

Include the date when the selected range crosses midnight or covers multiple days.

### Configuration

Add a small optional configuration section using existing configuration conventions:

```yaml
alerts:
  history:
    default_range: 8h
    show_pending: false
```

Existing configurations must continue working without modification.

Do not introduce a separate history configuration file.

### Query resolution

Historical transition detection depends on query resolution and backend lookback behavior.

Choose a sufficiently fine query step to detect short incidents and repeated firing/recovery cycles.

Do not blindly reuse a graph-oriented step calculation that might reduce eight hours of history to only a few hundred samples.

Investigate the evaluation intervals and query semantics relevant to both supported backends.

Use bounded query sizes and sensible limits for long historical ranges.

Where necessary, use time-window chunking or another bounded retrieval strategy.

Do not silently discard incidents to fit an arbitrary sample limit.

Display the effective historical resolution when it is relevant to interpreting the results.

Historical event timestamps reconstructed from sampled data are observed or inferred transition times, not necessarily exact original evaluation timestamps.

## 6. Alert identity

Reconstruct alert lifecycles using the complete identifying label set.

Do not identify alerts solely by:

- `alertname`
- `instance`
- `servicename`
- `severity`

Multiple alerts can share any of these values.

Use a deterministic canonical representation or fingerprint of the identifying labels.

Exclude the alert state label from lifecycle identity so pending and firing series belonging to the same alert can be correlated.

Exclude the metric name where appropriate.

Preserve all other identifying labels, including arbitrary custom labels.

Example:

```yaml
alertname: HaproxyHasNoAliveBackends
alertgroup: haproxy
instance: server01:7000
servicename: bcs-minio
proxy: minio
severity: critical
```

A different `proxy` value represents a different alert identity, even when the remaining labels are identical.

Do not automatically merge alerts from different sources or HA replicas unless their identity can be established correctly from the available data.

Preserve full label sets for details, filtering, and historical troubleshooting.

## 7. Lifecycle reconstruction

Build a reusable historical alert lifecycle model.

A conceptual model:

```go
type AlertIncident struct {
    ID          string
    Fingerprint string
    Labels      map[string]string

    PendingAt   *time.Time
    FiringAt    *time.Time
    ResolvedAt  *time.Time

    StartedBeforeRange bool
    ActiveAtRangeEnd   bool

    // Additional observation and confidence metadata.
}
```

This is illustrative, not a required API.

Represent individual incidents separately even when they share the same alert fingerprint.

An alert that fires, recovers, and fires again has two separate incidents.

### Default lifecycle

By default, display only:

```text
FIRING → OK
```

Example:

```text
00:02  TargetDown  server01  FIRING
02:20  TargetDown  server01  OK
```

### Repeated firing

Correctly reconstruct repeated transitions:

```text
00:02  FIRING
00:05  OK
00:12  FIRING
00:14  OK
00:25  FIRING
00:28  OK
```

These are three separate incidents belonging to the same alert identity.

Do not merge them into one long incident.

### Alerts already firing before the selected range

If an alert is already firing at the beginning of the requested range, do not invent a new firing event at the range boundary.

Display:

```text
<00:00  TargetDown  server01  ALREADY FIRING
 03:15  TargetDown  server01  OK
```

If the actual start time is unavailable, indicate that the duration is a lower bound.

Example:

```text
Duration: ≥3h15m
```

### Alerts active at the end of the range

An incident still firing at the end of the selected period must remain open.

For a range ending at the current time, it may be correlated with current alert information.

For a historical range ending in the past, display:

```text
FIRING AT RANGE END
```

Do not claim that such an alert is currently firing.

### Data gaps and recovery

A missing historical series can indicate recovery, but may also result from:

- vmalert or Prometheus downtime.
- Remote-write failures.
- Staleness behavior.
- Missing samples.
- Query resolution.
- Backend lookback behavior.

Investigate actual `ALERTS` metric behavior for both backends.

Do not treat every missing sample as a confirmed recovery without considering backend semantics.

Use a lightweight, practical distinction between normal inferred recovery and clearly unreliable or incomplete data.

Represent uncertain transitions as unknown where appropriate.

Do not build an elaborate monitoring-system availability inference engine.

Document the limitations of historical reconstruction.

## 8. Optional pending-state visibility

Pending events must be supported, but disabled by default.

Provide a contextual toggle in History and Incidents modes.

When enabled, display:

```text
PENDING → FIRING → OK
```

Also display alerts that became pending but recovered before ever firing:

```text
PENDING → OK
```

These events are useful for investigating unstable metrics, threshold oscillation, and alerts that repeatedly approach their firing condition.

Example:

```text
00:02  TargetDown  server01  PENDING
00:03  TargetDown  server01  FIRING
00:05  TargetDown  server01  OK

00:12  TargetDown  server01  PENDING
00:13  TargetDown  server01  OK
```

When pending visibility is disabled:

- Hide pending-only incidents.
- Hide pending transition rows for incidents that eventually fired.
- Preserve firing and recovery events.
- Calculate firing duration from the firing transition, not the pending transition.

When pending visibility is enabled:

- Show pending-only incidents.
- Distinguish pending duration from firing duration.
- Include pending events in the historical timeline.

Fetch pending data lazily if it was not already retrieved.

Once retrieved, reuse it when toggling visibility.

Do not repeatedly query the backend merely because the user toggles pending visibility.

Display the current pending visibility state in the header or contextual status line.

## 9. LazyGit-style historical timeline

Implement the primary History view as a chronological event timeline.

The visual inspiration is the LazyGit commit graph.

Each incident occupies a graph lane while it is active.

Use colored vertical lines and branch markers to connect lifecycle events.

Conceptual example:

```text
Alerts | History | Range: 8h | Pending: off
12 incidents · 9 recovered · 3 open

Graph  Time   Alert                 Instance     State

●      00:02  TargetDown            server01     FIRING
│ ●    00:15  ServiceFailed         server03     FIRING
│ │ ●  00:42  DiskSpaceLow          pgsql02      FIRING
│ ○ │  01:05  ServiceFailed         server03     OK · 50m
│ ● │  01:12  HighCPU               worker04     FIRING
○ │ │  02:20  TargetDown            server01     OK · 2h18m
  ○ │  03:10  HighCPU               worker04     OK · 1h58m
●   │  05:35  TargetDown            server01     FIRING
│   ○  07:15  DiskSpaceLow          pgsql02      OK · 6h33m
│
```

This is a conceptual representation. Improve the exact branch characters and spacing during implementation.

### Lane allocation

- Assign a lane when an incident begins.
- Keep that lane stable until the incident ends.
- Release the lane after recovery.
- Reuse released lanes for subsequent incidents.
- Support overlapping incidents.
- Support repeated incidents from the same alert identity.
- Preserve deterministic layout.
- Do not recompute lanes based only on the visible viewport.

Alert lifecycles do not merge like Git branches. Avoid unnecessary Git-style graph complexity.

### Colors

Use existing theme-aware styles.

Suggested semantic colors:

- FIRING: severity-aware warning or error color.
- PENDING: warning color.
- OK: success color.
- UNKNOWN: muted color.
- Graph lanes: distinguishable theme-compatible colors.

Graph lane colors should remain consistent throughout an incident.

Do not rely exclusively on color to communicate event state.

### Chronological ordering

Default to oldest events first, so the timeline reads naturally from the beginning of the selected period to the end.

Provide a way to jump quickly to the newest events.

Support reverse chronological ordering if it can be implemented cleanly using existing sorting infrastructure.

Do not break lifecycle connections when reversing the display order.

### Large numbers of concurrent incidents

Production environments may contain hundreds of simultaneously firing alerts.

The graph must not consume the entire terminal width.

Implement a bounded graph width.

When the number of active lanes exceeds the available space:

- Preserve readable event columns.
- Use a compact overflow representation.
- Keep every event accessible.
- Do not silently hide incidents.
- Allow search filtering to reduce the visible graph complexity.

The exact overflow design may be chosen during implementation.

Prefer a readable timeline with limited graph detail over an unusable graph occupying the entire screen.

### Rendering

Use terminal text and existing Lip Gloss/Bubble Tea infrastructure.

Do not use Kitty graphics for the historical timeline.

Support terminal resizing, scrolling, selection highlighting, and existing theme conventions.

## 10. Incidents view

Provide an alternative representation with one row per incident.

Example:

```text
Alerts | Incidents | Range: 8h

Started  Ended  Alert          Instance   Duration  State
00:02    02:20  TargetDown     server01   2h18m     OK
00:15    01:05  ServiceFailed  server03   50m       OK
00:42    07:15  DiskSpaceLow   pgsql02    6h33m     OK
01:12    03:10  HighCPU        worker04   1h58m     OK
05:35    —      TargetDown     server01   2h25m     FIRING
```

This view is useful when the user wants to review incidents rather than individual state transitions.

Reuse the same reconstructed lifecycle model as the timeline.

Support sorting by:

- Start time.
- End time.
- Duration.
- Severity.
- Alert name.

Use existing table and sorting conventions.

Handle unknown start times and incomplete durations correctly.

Pending-only incidents should be visible only when pending visibility is enabled.

### Shared selection

Where practical, switching between History and Incidents should preserve the selected incident.

Selecting a recovery event in the timeline and switching to Incidents should select the corresponding lifecycle row.

## 11. Repeated incidents and flapping

Make repeatedly firing alerts easy to identify.

The historical data model should allow counting incidents per alert fingerprint within the selected range.

Example:

```text
TargetDown · server01 · 10 occurrences in 1h
```

Show the occurrence count in the incident details overlay.

If practical, expose an occurrence-count column or sorting option in the Incidents view.

Pending-only occurrences should be counted separately from incidents that reached firing state.

Do not introduce automatic flapping detection thresholds, alert classification rules, or another configuration system.

The goal is to make repeated behavior visible so the user can decide whether it warrants investigation.

## 12. Search and filtering

Reuse the existing shared search parser and evaluator used by Alerts and Targets.

Support:

```text
TargetDown okd4-rtk-prod
severity:critical
servicename:bcs-minio
instance:server01
proxy:minio
```

Support existing AND semantics, field-qualified terms, arbitrary labels, and quoted values.

Historical search must operate on full incident label sets, not just visible columns.

Missing labels simply do not match.

Search should apply to entire incidents.

If an incident matches, show all of its applicable lifecycle events.

Do not display a firing event while accidentally hiding its corresponding recovery because individual rows were filtered independently.

History and Incidents should share the same historical search expression.

Keep historical search independent of the Current Alerts search.

Reuse existing saved label-matcher filters where straightforward.

Do not introduce a separate historical saved-search persistence format.

Filtering must not trigger additional TSDB requests.

Recalculate the visible graph lanes from the filtered incident set where necessary to keep the graph compact.

## 13. Historical alert details

Pressing Enter or double-clicking a timeline event or incident row should open a floating details overlay.

Reuse the existing Alert Details styling and overlay infrastructure.

Display:

### Overview

- Alert name.
- Severity.
- Current historical incident state.
- Pending start time, when available.
- Firing start time.
- Recovery time.
- Pending duration.
- Firing duration.
- Whether the incident began before the selected range.
- Whether it remained active at the end of the range.
- Occurrence count within the selected historical period.

### Labels

Display the complete historical label set.

Reuse existing key/value styling.

### Historical context

Display:

- Selected historical range.
- Relevant timestamp resolution.
- Any uncertainty affecting reconstructed start or recovery times.

### Rule information

Where available, display the corresponding current alert rule and expression.

Do not fabricate annotations, receiver names, generator URLs, or other information that is not present in the historical data.

Historical `ALERTS` metrics do not necessarily contain Alertmanager annotations or notification metadata.

If such information is retrieved from the current rule, identify it as current rule information.

Use existing label-copy functionality where applicable.

## 14. Historical Alert → PromQL troubleshooting

This is an important part of the feature.

The user must be able to select a historical incident, including an already recovered incident, and inspect the underlying metric behavior.

Reuse the existing Alert → PromQL implementation.

Existing actions:

- `p` — scoped troubleshooting graph.
- `P` — original rule expression.
- `r` — corresponding rule.

### Historical rule resolution

Historical alerts may no longer be available through vmalert's individual alert API.

Historical `ALERTS` series may not contain generator URLs, group IDs, or rule IDs.

Resolve the corresponding rule using the existing Rules API and configured rule sources.

Use available historical labels such as:

- `alertname`
- `alertgroup`
- `severity`
- Other applicable rule-defined labels

Do not require the historical alert instance to still exist in the current rule's active alerts list.

Reuse existing rule metadata and source-selection infrastructure.

### Multiple matching rules

If exactly one suitable rule is found, continue immediately.

If multiple rules match, display a floating selection overlay.

Show enough information to distinguish candidates:

- Alert name.
- Rule group.
- Configured source name.
- Expression or threshold preview where useful.

Do not silently select the first matching rule.

If no rule can be resolved, display a useful error and preserve the historical selection.

### Rule changes over time

Historical rule versioning is explicitly out of scope.

Use the current rule expression for historical troubleshooting.

The user accepts that a rule might have changed since the historical incident occurred.

Do not implement:

- Historical rule snapshots.
- Rule version tracking.
- Configuration history.
- Expression version reconstruction.
- Git integration for historical rule lookup.

### Troubleshooting expression

Reuse existing expression transformation:

- Remove simple outer alert thresholds.
- Scope the expression to the selected historical alert labels.
- Preserve existing conservative transformation and fallback behavior.
- Keep the resulting query editable.

Do not rewrite the existing expression transformation subsystem as part of this feature.

### Historical graph time range

For a recovered incident, choose a graph range around that incident rather than around the current time.

Example:

```text
Firing:    03:00
Recovered: 03:25

Graph start: 02:30
Graph end:   03:55
```

Include useful context before and after the incident.

For short incidents, ensure the graph covers enough time to understand the surrounding metric behavior.

For long incidents, include the incident duration with reasonable surrounding context and query limits.

For incidents active at the end of the historical range, use the historical range end as the relevant endpoint.

Do not automatically extend a historical incident graph to the present time unless appropriate.

Reuse existing PromQL range-query execution and step calculation.

Automatically switch to graph mode and execute the generated query.

Preserve the originating historical mode, selected incident, search expression, and scroll position when navigating away.

Returning from PromQL or Rules should restore the historical context.

## 15. Refresh behavior

Historical data should be fetched when:

- Entering History for the first time.
- Changing the historical time range.
- Explicitly refreshing.
- Enabling pending visibility when pending data has not been loaded.

Do not fetch history during every ordinary Current Alerts refresh.

Do not query history when switching between Timeline and Incidents.

For the initial implementation, prefer explicit historical refresh rather than continuously rerunning an eight-hour query.

For a relative range such as last 8h, explicit refresh should update the range to the current time.

For an absolute range, refresh should retain the selected start and end timestamps.

Preserve the existing Current Alerts refresh behavior.

### Asynchronous requests

Use existing Bubble Tea asynchronous command patterns.

Provide loading feedback.

Support cancellation where existing infrastructure permits.

Ignore stale responses after:

- Connection changes.
- Time-range changes.
- Newer historical requests.
- Cancellation.

Do not block keyboard or mouse interactions while retrieving history.

Retain previously loaded historical data during refresh where practical.

## 16. Mouse and keyboard support

Reuse existing mouse support.

Required interactions:

- Click an event or incident to select it.
- Double-click to open details.
- Mouse wheel to scroll.
- Mouse interaction with time-range and source-selection overlays.
- Existing keyboard navigation.

Respect `ui.mouse`.

Do not introduce function-key bindings.

Avoid intercepting text input.

Update contextual help and footer shortcuts.

Follow existing overlay requirements: floating overlays capture focus, preserve underlying state and restore focus on close.

## 17. Performance and production considerations

The feature must remain practical over SSH and with large production alert datasets.

Requirements:

- Avoid unnecessary historical API requests.
- Parse and reconstruct lifecycle data once per dataset update.
- Reuse reconstructed incidents between views.
- Avoid rebuilding the entire lifecycle model on every render.
- Cache parsed search expressions until they change.
- Render only the necessary visible rows.
- Keep graph lane allocation efficient.
- Bound historical query sizes.
- Avoid quadratic processing of samples or incidents where possible.
- Keep the UI responsive with hundreds of alert identities and thousands of transitions.

Use existing backend clients and connection settings.

Do not add another service, database, or daemon.

## 18. Parallel implementation plan

Use an orchestrator and multiple independent agents.

Read `AGENTS.md` and relevant UI, configuration, and architecture documentation before implementation.

Use feature branches and isolated Git worktrees under private temporary directories as required by `AGENTS.md`.

The orchestrator should establish shared interfaces and data structures before assigning implementation work.

### Agent 1 — Historical API and lifecycle reconstruction

Responsibilities:

- Historical `ALERTS` retrieval.
- Pending and firing state retrieval.
- Query resolution and bounded retrieval.
- Canonical alert identity.
- Lifecycle reconstruction.
- Repeated firing and recovery.
- Range-boundary handling.
- Missing-data behavior.
- Shared incident and event models.
- API fixtures and lifecycle regression tests.

Deliver a backend-independent historical dataset suitable for both Timeline and Incidents views.

### Agent 2 — Timeline graph renderer

Responsibilities:

- LazyGit-style text graph.
- Incident lane allocation and reuse.
- Stable graph colors.
- Event row rendering.
- Overlapping incidents.
- Open incidents.
- Graph width limits and overflow representation.
- Scrolling and viewport behavior.
- Terminal resize handling.
- Renderer and lane-allocation tests.

Work against the shared incident/event model.

Do not implement network requests.

### Agent 3 — Alerts history UI and incidents view

Responsibilities:

- Current/History/Incidents mode integration.
- Historical time-range selection.
- Pending visibility toggle.
- Historical search integration.
- Incident table and sorting.
- Historical details overlay.
- Repeated occurrence counts.
- Configuration defaults.
- Keyboard and mouse interactions.
- State preservation.
- Contextual help.

Coordinate shared UI interfaces with Agent 2.

Do not independently implement historical lifecycle reconstruction.

### Agent 4 — Historical troubleshooting navigation

Responsibilities:

- Historical incident → current rule resolution.
- Multiple-source and multiple-rule selection.
- Integration with existing `p`, `P`, and `r` actions.
- Historical graph time-range selection.
- Reuse existing expression transformation.
- Navigation back to originating historical incident.
- Error handling and regression tests.

Do not implement historical rule versioning.

Do not modify current alert navigation behavior unnecessarily.

### Orchestrator — Integration and review

Responsibilities:

- Inspect existing architecture.
- Define shared contracts before parallel implementation.
- Coordinate file ownership and dependencies.
- Resolve integration conflicts.
- Review each agent's changes.
- Integrate feature branches.
- Run end-to-end tests.
- Review performance and security.
- Update documentation.
- Produce a comprehensive merge commit message.

Avoid multiple agents independently rewriting the same shared UI components.

Use the existing Rex agent orchestration workflow where available.

## 19. Testing requirements

### Historical API tests

Use `httptest` and fixtures.

Cover:

- Prometheus range query responses.
- VictoriaMetrics range query responses.
- Configured URL prefixes.
- Empty responses.
- Missing historical metrics.
- Pending and firing series.
- Backend errors and timeouts.
- Large responses.
- Cancellation and stale responses.

### Lifecycle reconstruction tests

Cover:

- One firing/recovery lifecycle.
- Multiple overlapping incidents.
- Repeated firing and recovery.
- Pending → firing → recovery.
- Pending-only incidents.
- Pending visibility disabled.
- Alert already firing before the range.
- Alert firing at range end.
- Historical range ending in the past.
- Unknown start time.
- Missing samples.
- Incomplete data.
- Different alerts sharing an alert name.
- Different alerts sharing an instance.
- Arbitrary custom labels.
- Canonical label identity.
- Short incidents at supported query resolutions.

### Timeline tests

Cover:

- Lane allocation.
- Lane reuse.
- Overlapping incidents.
- Stable lane colors.
- Open incidents.
- Multiple events at the same timestamp.
- Large numbers of concurrent incidents.
- Graph overflow.
- Narrow terminal widths.
- Scrolling and resizing.
- Filtering entire incidents.
- Pending visibility.

### UI tests

Cover:

- Current/History/Incidents mode switching.
- Preserved Current Alerts state.
- Historical search.
- Time-range changes.
- Explicit refresh.
- Pending visibility.
- Historical details.
- Mouse selection.
- Keyboard navigation.
- Overlay focus restoration.
- Connection switching.
- Shared dataset between Timeline and Incidents.

### Historical troubleshooting tests

Cover:

- Resolved historical incident.
- Unique matching current rule.
- Multiple matching rules.
- Multiple configured rule sources.
- No matching rule.
- Historical labels used for expression scoping.
- Graph range around the historical incident.
- Original expression navigation.
- Rule navigation.
- Returning to the originating historical incident.
- Existing current-alert navigation remains functional.

## 20. Demo environment and smoke testing

Extend or reuse the existing demo environment to produce historical alert transitions.

Where practical, create deterministic test data representing:

- An alert firing and recovering.
- Two overlapping incidents.
- An alert repeatedly firing and recovering.
- A pending-only alert.
- An alert active before the selected period.
- An alert still firing at the end of the period.

Avoid waiting several real hours merely to generate test history.

Use fixtures or supported historical data ingestion mechanisms.

Perform Rex smoke tests for:

- History mode.
- Timeline rendering.
- Incidents mode.
- Time-range selection.
- Pending toggle.
- Search.
- Mouse interactions.
- Historical details overlay.
- Historical Alert → PromQL.
- Returning to History.

The user will perform additional iTerm2 and production-environment verification.

No dedicated compatibility testing for other terminals is required.

## 21. Development and security checks

Follow all requirements in `AGENTS.md`.

At minimum:

```bash
go vet ./...
make test
go test -race ./...
```

Run `gofmt` on changed Go files.

Run existing lint and build checks.

Perform dependency vulnerability scans using Trivy and Grype as required by `AGENTS.md`.

Apply compatible targeted dependency fixes where necessary.

Repeat relevant checks after dependency changes.

Perform final checks on the integrated branch before pushing.

Do not suppress vulnerabilities merely to obtain clean scan results.

Report unresolved findings and blockers according to repository instructions.

## 22. Documentation

Update relevant existing documentation.

Document:

- Historical Alerts modes.
- Time-range selection.
- Pending visibility.
- Configuration defaults.
- Search behavior.
- Timeline graph conventions.
- Incidents view.
- Repeated incident counts.
- Historical troubleshooting navigation.
- Required historical metrics.
- Prometheus and VictoriaMetrics behavior.
- Historical reconstruction limitations.

Update contextual help and any existing shortcut reference.

## 23. Acceptance criteria

The feature is complete when:

1. The user can open historical Alerts without leaving the Alerts tab.
2. The default range is the last eight hours.
3. Recovered alerts are visible even when absent from current Alertmanager data.
4. Firing and recovery events are connected by readable graph lanes.
5. Overlapping incidents are represented correctly.
6. Repeated firing/recovery cycles remain separate incidents.
7. Pending events are supported but hidden by default.
8. Pending-only incidents become visible when enabled.
9. Alerts active before the selected period are represented correctly.
10. Alerts active at range end remain open.
11. Historical durations are displayed.
12. The Incidents view provides one row per lifecycle.
13. Historical search supports existing AND and field-specific syntax.
14. Full historical labels are available in details.
15. Repeated occurrence counts are available.
16. Historical incidents can open scoped troubleshooting graphs.
17. Historical graph ranges surround the selected incident.
18. Multiple matching rules or sources allow user selection.
19. Existing Current Alerts functionality remains unchanged.
20. Timeline and Incidents reuse the same historical dataset.
21. The feature remains responsive with large historical datasets.
22. No additional infrastructure is required.
23. Both supported backends remain functional.
24. Tests, security checks, and documentation are complete.

## 24. Explicitly out of scope

- Historical rule versioning.
- Rule configuration snapshots.
- Rocket.Chat integration.
- Notification delivery history.
- Historical receiver or silence reconstruction.
- Separate event databases.
- Background alert collectors.
- New external services.
- Automatic root-cause analysis.
- Automatic incident correlation across unrelated alert identities.
- Automatic flapping classification.
- Full PromQL graph redesign.
- New top-level application tabs.

The primary success criterion is practical:

The user wakes up, opens PromTUI, selects the last eight hours, reviews everything that broke overnight, identifies repeated or overlapping incidents, and opens the underlying metric graph for any incident with one keypress.
