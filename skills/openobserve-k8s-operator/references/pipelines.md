# Pipelines and functions

Source of truth: `internal/webhook/pipeline_webhook.go`, `function_webhook.go`;
verified files: `examples/pipelines/` (all nine), `examples/functions/`
(`function-test-failure-example.yaml` must be rejected).

## Function

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Function
metadata:
  name: enrich
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: enrich_logs            # immutable; ^[a-zA-Z0-9_-]+$
  function: |
    .processed_by = "k8s-operator"
    .
  test:
    enabled: true
    events:
      - {level: info, message: hello}
```

- VRL must return the event: end the program with `.`
  (`function should return a value (typically ends with '.')`).
- With `test.enabled: true` the webhook runs the function on `test.events` on
  the server and rejects with `FUNCTION TEST FAILED` if it errors. It does not
  compare output. Events are YAML objects or JSON strings. If the server is
  unreachable the test is skipped; credential errors still reject.
- Deletion is refused while OpenObserve reports pipelines using it
  (`status.dependencies`).

## Pipeline

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Pipeline
metadata:
  name: route-errors
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: route-errors           # immutable; alphanumeric, dash, underscore
  enabled: true
  source:
    sourceType: realtime       # realtime | scheduled
    streamName: app_logs
    streamType: logs           # logs | metrics | traces
  nodes:
    - id: only-errors
      type: condition
      name: Errors only
      config:
        conditions:
          and:
            - {column: level, operator: "=", value: error, ignore_case: false}
    - id: enrich
      type: function
      name: Enrich
      config: {function: enrich_logs, after_flatten: false, num_args: 0}
    - id: out
      type: stream
      name: Errors stream
      config: {org_id: default, stream_name: error_logs, stream_type: logs}
  edges:
    - {source: only-errors, target: enrich}
    - {source: enrich, target: out}
```

Rules the webhook enforces:

- **Never add the source as a node.** The operator builds it from
  `spec.source` and connects it to every node with no incoming edge, so a
  single-output pipeline has `edges: []`.
- At least one node; unique, non-empty `id`, `name` and `type` per node; edges
  reference existing nodes, no self-edges, no cycles.
- `function` nodes name an existing `Function` `spec.name`; `remote_stream`
  nodes (`config.destination_name`) name an existing pipeline `Destination`.
- One real-time pipeline per source stream, across OpenObserve and the cluster
  (`Stream '...' is already in use by pipeline '...'`).
- **Scheduled** sources need `queryCondition` (`type: sql` with `sql`, or
  `type: promql` with `promql` and `promqlCondition`, plus
  `searchEventType: derivedstream`) and a `triggerCondition` whose `frequency`
  equals `period` (`For scheduled pipelines, frequency (..) and period (..)
  must be the same`). `frequencyType` `minutes` or `cron`; `hours|days` are
  converted and warned.
- If the server is unreachable, or `SKIP_API_VALIDATION=true`, only the cluster
  duplicate-stream check runs.

Status: `openobservePipelineId`, `lastError`, `pausedAt`.
