# PromTUI — Resolve vmalert Alerts Across Configured Sources

## Goal

Fix Alert → PromQL and Alert → Rule navigation when the hostname or URL advertised in an alert's `generatorURL` differs from the configured vmalert API endpoints.

Support multiple matching vmalert sources through a floating source selection overlay.

Follow the repository's `AGENTS.md` instructions.

## 1. Current problem

The existing vmalert resolver requires the alert's generator URL to match a configured vmalert source.

This assumption does not hold in real environments.

Generator URLs may contain:

- Internal hostnames.
- Different DNS domains.
- Internal service ports.
- Hostnames instead of IP addresses.
- Different URL path prefixes.

For example, the generator URL may be:

```text
https://s-nsk01-msamv01:9431/vmalert/alert?group_id=616227210049565879&alert_id=14324212990155541920
```

While the configured vmalert API endpoint uses an externally accessible FQDN and reverse proxy on port 443.

The same issue exists in the demo environment, where the configured endpoint uses `192.168.2.7`, but the generator URL advertises the hostname `deb`.

Currently, navigation fails with:

```text
Generator does not match a configured vmalert source
```

Remove this hostname-matching requirement.

## 2. Source-independent alert resolution

Treat the vmalert generator URL as a carrier for alert identifiers, not as the API destination.

Extract:

- `group_id`
- `alert_id`

Keep identifiers as strings.

Query all configured **vmalert sources belonging to the current connection** in parallel using the existing individual alert API:

```text
GET /api/v1/alert?group_id=<group_id>&alert_id=<alert_id>
```

Construct the endpoint using each configured vmalert source URL and preserve its configured path prefix.

For example:

```text
https://configured-host/vmalert/api/v1/alert?group_id=...&alert_id=...
```

Requirements:

- Do not require generator URL hostname matching.
- Do not require matching ports, schemes, or path prefixes.
- Do not perform DNS resolution to correlate hostnames.
- Do not introduce hostname aliases or source mappings.
- Do not send requests directly to arbitrary generator URLs.
- Respect configured TLS verification and authentication settings.
- Reuse existing HTTP clients and API infrastructure.
- Query vmalert sources, not vmagent sources.
- Validate returned alert and group identifiers against the requested identifiers.

Always query all configured vmalert sources, even when one source URL matches the generator URL.

Do not stop after the first successful response, because multiple sources may contain the same alert.

## 3. Resolution results

### Exactly one matching source

Continue the requested navigation action immediately.

No selection overlay is necessary.

### Multiple matching sources

Display a floating source selection overlay.

Show all matching sources, even when their returned expressions and rule metadata are identical.

Do not automatically deduplicate matching alerts from different sources.

### No matching sources

Display a useful error explaining that the alert could not be resolved across the configured vmalert sources.

Distinguish between:

- Alert not found.
- Source unavailable.
- Request timeout.
- Authentication or TLS error.
- Invalid API response.
- No vmalert sources configured.

Avoid reporting an ordinary alert-not-found response as a network failure.

### Partial failures

If some sources fail but others return valid matching alerts, continue using the successful results.

Provide concise feedback about unavailable sources.

A failed source must not prevent navigation through a successful source.

## 4. Source selection overlay

Reuse the existing floating selection overlay infrastructure.

Example:

```text
╭─ Select vmalert source ───────────────────────────╮
│ Multiple sources returned a matching alert.      │
│                                                  │
│ › TargetDown          nsk-sovetskaya              │
│   TargetDown          nsk-rostelecom               │
│                                                  │
│ ↑↓ Select · Enter Confirm · Esc Cancel            │
╰──────────────────────────────────────────────────╯
```

Each entry should display:

- Alert name.
- Configured vmalert source name.

Use the configured source name rather than the generator URL hostname.

If no source name is configured, use the configured endpoint as a fallback.

Keep the ordering deterministic, preferably following configuration order rather than HTTP response completion order.

### Interaction

- Up/Down: select a source.
- Enter: confirm and continue the original action.
- Esc: cancel and return to Alert Details.
- Mouse selection: reuse existing overlay mouse support.

The overlay must capture focus and preserve the underlying Alerts tab and Alert Details state.

Do not introduce a new full-screen view.

## 5. Integrate with existing navigation actions

Use the shared resolver for all existing alert navigation actions:

| Key | Action |
|---|---|
| `p` | Open scoped troubleshooting graph |
| `P` | Open original alert expression |
| `r` | Navigate to the generating rule |

When multiple sources match, remember which action initiated resolution.

After source selection, execute that action immediately without requiring another keypress.

Use the selected source's returned metadata, including:

- Original expression.
- Alert labels.
- Alert ID.
- Group ID.
- Rule ID.
- Activation timestamp.
- Configured source identity.

For `r`, navigate to the rule belonging to the selected vmalert source.

For `p` and `P`, preserve existing PromQL navigation and TSDB selection behavior.

Do not modify existing expression transformation, threshold removal, label scoping, or graph time-range logic.

Preserve existing Prometheus generator URL handling.

## 6. Asynchronous behavior

Keep network I/O outside the synchronous TUI update and rendering paths.

Requirements:

- Query configured vmalert sources concurrently.
- Use existing request contexts and HTTP timeouts.
- Display loading feedback during resolution.
- Collect successful and failed results independently.
- Allow cancellation using existing UI patterns.
- Ignore stale responses after connection changes, cancellation, or a newer navigation request.
- Do not perform additional per-alert requests during normal Alerts refresh.

Wait until all source requests have completed or timed out before deciding whether to display the selection overlay.

Do not introduce persistent caching or source mapping in this task.

## 7. Testing

Use `httptest` and API fixtures.

Add regression tests covering:

### Source resolution

- Generator hostname differs from configured hostname.
- Generator hostname is an internal hostname while configuration uses an IP address.
- Generator and configured endpoints use different ports.
- Different URL path prefixes.
- Large alert and group identifiers preserved without precision loss.
- One configured source.
- Multiple configured sources.
- Exactly one matching source.
- Multiple matching sources with identical expressions.
- Multiple matching sources with different expressions.
- Returned identifiers do not match requested identifiers.
- No matching sources.
- Partial source failures.
- Request timeouts.
- No configured vmalert sources.
- Requests never target unconfigured generator URL destinations.

### Navigation and overlay

- Single match continues without an overlay.
- Multiple matches open the source selection overlay.
- Source names are displayed correctly.
- Source ordering remains deterministic.
- Selecting a source continues the original `p`, `P`, or `r` action.
- Rule navigation uses the selected source.
- Esc restores the originating Alert Details overlay.
- Existing keyboard and mouse interactions remain functional.
- Stale asynchronous responses do not trigger navigation.
- Existing Prometheus navigation remains unchanged.

### Demo environment

Perform a smoke test with the existing demo environment where the configured API endpoint uses an IP address and the generator URL advertises `deb`.

Verify that Alert → PromQL navigation works without changing either the generator URL or the PromTUI configuration.

Perform Rex smoke tests for the source selection overlay where possible.

## 8. Acceptance criteria

1. Generator URL hostname matching is no longer required.
2. All configured vmalert sources for the current connection are queried in parallel.
3. Exactly one matching source triggers immediate navigation.
4. Multiple matching sources trigger a floating source selection overlay.
5. The overlay displays alert names and configured source names.
6. Selecting a source automatically continues the original navigation action.
7. Partial source failures do not discard successful results.
8. Alert → Rule navigation respects the selected source.
9. Existing PromQL transformation and graph behavior remain unchanged.
10. Existing Prometheus support remains functional.
11. No configuration changes are required.
12. All repository development, testing, and security checks defined in `AGENTS.md` pass.

## Out of scope

- Hostname alias configuration.
- DNS-based source resolution.
- Persistent source mappings.
- Changes to vmalert or Alertmanager configuration.
- Changes to PromQL/MetricsQL expression transformation.
- Changes to graph rendering.
- Changes to Rules tab layout.
- Automatic selection between multiple matching sources.
- Deduplication of HA vmalert replicas.

Keep the patch focused on source resolution, source selection, and integration with existing navigation actions.
