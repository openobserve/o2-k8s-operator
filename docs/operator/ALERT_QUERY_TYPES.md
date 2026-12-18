# Alert query types

An `Alert` is either real-time (`isRealTime: true`) or scheduled
(`isRealTime: false`, the default). Scheduled alerts use one of three query
types in `queryCondition.type`: `custom`, `sql` or `promql`. The admission
webhook enforces the rules below; [examples/alerts](../../examples/alerts/) has
one file for each combination.

| | Real-time | Scheduled `custom` | Scheduled `sql` | Scheduled `promql` |
|---|---|---|---|---|
| `conditions` | allowed | allowed | not allowed | not allowed |
| `aggregation` | not allowed | allowed | not allowed | not allowed |
| `sql` | not allowed | not allowed | required | not allowed |
| `vrlFunction` | not allowed | not allowed | allowed | not allowed |
| `promql` | not allowed | not allowed | not allowed | required |
| `promqlCondition` | not allowed | not allowed | not allowed | recommended |
| `multiTimeRange` | not allowed | allowed | allowed | not allowed |
| `streamType` | any | any | any | `metrics` only |

## Real-time alerts

Real-time alerts are evaluated as data arrives and must use `type: custom` with
filter `conditions`:

```yaml
spec:
  isRealTime: true
  queryCondition:
    type: custom
    conditions:
      and:
        - column: level
          operator: "="
          value: error
```

## Scheduled custom alerts

`conditions` filter the stream and `aggregation` optionally groups and
compares the result:

```yaml
spec:
  queryCondition:
    type: custom
    conditions:
      or:
        - column: level
          operator: "="
          value: error
    aggregation:
      groupBy: [k8s_namespace_name]
      function: count        # count, sum, avg, min or max
      having:
        column: _count
        operator: ">="       # =, !=, >, >=, <, <=
        value: 10
```

`conditions` take a v1 tree (`{and: [...]}` or `{or: [...]}`, nestable) or the v2
form `{version: 2, conditions: {...}}`. The older UI shape with `label` and
`items` keys is rejected, because OpenObserve no longer accepts it.

## Scheduled SQL alerts

```yaml
spec:
  queryCondition:
    type: sql
    sql: SELECT count(*) AS total FROM "app_logs" WHERE level = 'error'
  triggerCondition:
    operator: ">="
    threshold: 100
```

`triggerCondition.operator` and `threshold` compare against the number of rows
the query returns.

## Scheduled PromQL alerts

PromQL alerts need `streamType: metrics`. The value comparison goes in
`queryCondition.promqlCondition`:

```yaml
spec:
  streamType: metrics
  streamName: cpu_usage_seconds_total
  queryCondition:
    type: promql
    promql: avg(rate(cpu_usage_seconds_total[5m])) by (instance)
    promqlCondition:
      column: value
      operator: ">="
      value: 0.8
      ignoreCase: false
  triggerCondition:
    operator: ">="
    threshold: 1
```

`promqlCondition` needs `column`, `operator` and `value`. With it set,
`triggerCondition.operator` and `threshold` are the number of matching series
needed to fire; they default to `>=` and `1`.

Without `promqlCondition`, the operator uses `triggerCondition.operator` and
`threshold` as the PromQL value comparison, sends a series gate of `>= 1`, and
the webhook returns a warning. Older manifests written that way keep working,
but setting `promqlCondition` is clearer.

## Multiple time ranges

`multiTimeRange` compares the query against earlier windows. Each `offset` is a
number followed by `m`, `h` or `d`. When it is set, `conditions` must be empty.

```yaml
queryCondition:
  type: sql
  sql: SELECT count(*) AS total FROM "app_logs"
  multiTimeRange:
    - offset: 1h
    - offset: 1d
```

## Schedule

`triggerCondition` sets when a scheduled alert runs and what it looks at:

| Field | Meaning |
|-------|---------|
| `frequencyType` | `minutes` (default) or `cron` |
| `frequency` | Minutes between evaluations, 1 to 1440 |
| `cron` | Cron expression; required when `frequencyType` is `cron`, ignored (with a warning) otherwise |
| `period` | Look-back window in minutes, at most 1440 |
| `silence` | Minutes to wait after firing before notifying again |
| `operator`, `threshold` | Fire condition (see the query types above) |
| `timezone` | Time zone for cron schedules, for example `UTC` |
| `toleranceInSecs` | Tolerance window, in seconds |
| `alignTime` | Align evaluations to time boundaries |

`frequencyType: hours` and `days` are deprecated. They are still accepted,
converted to minutes (`frequency` x 60 or x 1440) and sent as `minutes`, and the
webhook returns a warning. Use `minutes` or `cron`. Scheduled pipelines use the
same `triggerCondition` rules.

## Other alert fields

- `rowTemplateType` is `String` (default) or `Json`. `json` is accepted,
  deprecated, and sent as `Json`.
- `deduplication` is deprecated and ignored by OpenObserve. Configure
  deduplication for the organization in OpenObserve instead.
- `contextAttributes` are sent as key/value pairs; each `key` can be used as a
  `{key}` placeholder in templates.
- `destinations` lists 1 to 10 destination names, which must exist in the
  organization.
