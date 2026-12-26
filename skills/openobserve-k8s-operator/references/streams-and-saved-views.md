# Streams and saved views

Source of truth: `api/v1/stream_types.go`, `internal/controller/stream_controller.go`,
`internal/webhook/stream_webhook.go`, `api/v1/savedview_types.go`,
`internal/controller/savedview_controller.go`; verified files: `examples/streams/`
and `examples/savedviews/` (applied by the e2e suite, with the adopt, refusal,
update, drift and deletion checks).

## Stream

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Stream
metadata:
  name: app-logs
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: app_logs               # [a-zA-Z0-9_:] only; immutable
  streamType: logs             # logs | metrics | traces | metadata; immutable
  dataRetentionDays: 14        # 0 = default retention
  maxQueryRange: 168           # hours; 0 = unlimited
  fullTextSearchKeys: [message]
  indexFields: [level]
  partitionKeys:
    - field: k8s_namespace_name          # type value (default) | prefix | hash
    - {field: k8s_pod_name, type: hash, hashBuckets: 8}
  deletionPolicy: Retain       # Retain (default) keeps stream and data; Delete deletes both
  adopt: false                 # true manages a stream that already exists
```

- Every setting is optional; unset keeps the server's value. A list that is
  set is managed as a whole (`[]` clears it). Other fields: `flattenLevel`,
  `bloomFilterFields`, `distinctValueFields`, `definedSchemaFields`,
  `storeOriginalData`, `indexOriginalData`, `indexAllValues`, `approxPartition`,
  `enableDistinctFields`, `enableLogPatternsExtraction`.
- An absent stream is created empty, then configured (the settings API needs
  the stream to exist; this is what the Terraform provider does).
- An existing stream (for example created by ingestion) gives
  `Ready=False`, reason `StreamExists`, until `adopt: true`.
- Deleting with `deletionPolicy: Delete` drops all the stream's data; the
  server deletes in the background, so it may stay listed briefly.
- Only the differences are written, on spec changes and every
  `RESYNC_INTERVAL_SECONDS`.
- Live status: `status.docCount`, `storageSizeBytes`, `compressedSizeBytes`
  (bytes, from the server's MiB) and `lastIngestedTime`, all from persisted
  files, so they lag ingestion. `Healthy=True` with data in the last 24 hours,
  `False` (`NoRecentData`) when older, `Unknown` (`NoData`) before any.

## SavedView

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: SavedView
metadata:
  name: error-logs
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: Error logs             # unique per viewType, ignoring case; renaming keeps the ID
  viewType: logs               # logs (default) | traces | metrics_explorer; immutable
  data:                        # the UI's search state; copy it from GET /api/{org}/savedviews/{id}
    data:
      stream: {streamType: logs, selectedStream: [default]}
      query: "level = 'error'"
      datetime: {type: relative, relativeTimePeriod: 15m}
    meta: {sqlMode: false}
```

- A view of the same type and name gives `Ready=False`, reason
  `SavedViewExists`, until `adopt: true`.
- Deleting the resource deletes the view; one deleted in the UI is created
  again on the next sync. Servers before v1.2.0 store every view as `logs`.
