# Alerts

Source of truth: `internal/webhook/alert_webhook.go`, `validation_utils.go`,
`pkg/openobserve/client.go`; verified files: `examples/alerts/` (all ten are
applied by the e2e suite).

## Shape

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: errors-high
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: errors-high              # 3-100 chars, ^[a-zA-Z0-9][a-zA-Z0-9_-]*$
  streamName: app_logs           # must exist (webhook checks, unless SKIP_STREAM_VALIDATION=true)
  streamType: logs               # logs | metrics | traces
  isRealTime: false
  enabled: true
  folderName: production         # optional; created if missing; changing it moves the alert
  queryCondition:
    type: sql                    # custom | sql | promql
    sql: SELECT count(*) AS total FROM "app_logs" WHERE level = 'error'
  triggerCondition:
    frequency: 5                 # 1-1440 minutes
    frequencyType: minutes       # minutes | cron
    period: 15                   # <= 1440 minutes
    operator: ">="               # = != > >= < <=
    threshold: 1
    silence: 30                  # <= 10080 minutes
  destinations: [webhook-alert-dest]   # 1-10 names, each must exist in the organization
```

## Which fields each query type allows

| | Real-time | Scheduled `custom` | Scheduled `sql` | Scheduled `promql` |
|---|---|---|---|---|
| `conditions` | allowed | allowed | must be empty | must be empty |
| `aggregation` | must be null | allowed | must be null | must be null |
| `sql` | must be empty | must be empty | required | must be empty |
| `vrlFunction` | must be empty | must be empty | allowed | must be empty |
| `promql` | must be empty | must be empty | must be empty | required |
| `promqlCondition` | must be null | must be null | must be null | recommended |
| `multiTimeRange` | must be empty | allowed | allowed | must be empty |
| `streamType` | any | any | any | `metrics` |

Each "must" is a webhook rejection, worded like
`For SQL query type, 'conditions' field must be null or empty`.

- **Real-time** (`isRealTime: true`): `type: custom` with `conditions`, no
  schedule fields, and no `deduplication` (`Real-time alerts cannot have
  deduplication enabled`).
- **SQL**: must start with `SELECT`; `DROP TABLE`, `DROP DATABASE`,
  `DELETE FROM`, `TRUNCATE` are refused; parentheses and quotes must balance.
  `threshold` compares against the number of rows returned. Quote stream names
  in double quotes. `vrlFunction` is base64-encoded by the operator; write it
  as plain VRL.
- **PromQL**: put the value comparison in `queryCondition.promqlCondition`
  (`column: value`, `operator`, `value`; operators `= != > >= < <= contains
  not_contains`). `triggerCondition.operator`/`threshold` then count matching
  series (`>=` `1`). Without `promqlCondition` the trigger is used as the value
  comparison and the webhook warns.
- **Custom**: `conditions` is a v1 tree (`{and: [...]}` / `{or: [...]}`, nestable,
  leaves `{column, operator, value, ignore_case}`) or v2
  `{version: 2, conditions: {...}}`. The old UI shape with `label`/`items` is
  rejected. `aggregation`: `groupBy`, `function` (`count sum avg min max`),
  `having: {column, operator, value}`.
- **multiTimeRange**: `[{offset: 1h}, {offset: 1d}]`, offsets `<n>m|h|d`;
  `conditions` must then be empty.

## Schedule

- `frequencyType: cron` needs `cron` (5 or 6 fields) and usually `timezone`;
  `cron` with `frequencyType: minutes` is ignored with a warning.
- `frequencyType: hours|days` is deprecated: converted to minutes and warned.
- `alignTime`, `toleranceInSecs` are optional.

## Other fields

- `rowTemplateType`: `String` (default) or `Json`; `json` is converted and warned.
- `deduplication`: deprecated, ignored by OpenObserve, warned.
- `contextAttributes`: key/value pairs, usable as `{key}` in templates.
- `description`: at most 500 characters.

## Behaviour to rely on

- Updates keep the OpenObserve ID and keep settings the CRD does not cover
  (runbook URL, priority, tags, recovery settings made in the UI).
- On create, an alert with the same name in the target folder is adopted.
- Changing `spec.org` deletes from the old organization and creates in the new.
- An alert deleted by hand in OpenObserve is recreated on the next spec change.
