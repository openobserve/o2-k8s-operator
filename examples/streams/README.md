# Stream examples

A `Stream` manages the settings of one OpenObserve stream: retention, query
range, flattening, partition keys, full-text, index, bloom-filter,
distinct-value and user-defined-schema fields, and the original-data and
pattern-extraction switches. A setting the spec leaves out keeps the server's
value; a list the spec sets is managed as a whole (`[]` clears it).

| File | Stream | What it shows |
|------|--------|---------------|
| `managed-logs-stream.yaml` | `k8s_app_logs` | a stream created by the operator, deleted with the resource (`deletionPolicy: Delete`) |
| `adopt-existing-stream.yaml` | `app_logs` | a stream ingestion created, taken over with `adopt: true` and kept on deletion |

```bash
kubectl apply -f examples/streams/
kubectl -n o2operator get streams.openobserve.ai
```

## Behaviour

- `spec.name`, `spec.streamType` and `spec.org` cannot be changed. Names use
  only letters, digits, `_` and `:`, the characters OpenObserve keeps.
- A stream that does not exist yet is created empty and then configured, the
  way the Terraform provider does, so its settings are in place before the
  first record arrives.
- A stream that already exists is not touched: the resource reports
  `Ready=False` with reason `StreamExists` until you set `spec.adopt: true`.
- `deletionPolicy: Retain` (default) leaves the stream and its data when the
  resource is deleted; `Delete` deletes both.
- Every sync, and every `RESYNC_INTERVAL_SECONDS`, the settings the spec sets
  are compared with the server's and only the differences are written.
