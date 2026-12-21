# Synthetic check examples

A `Synthetic` manages one synthetic check: a probe of a target from one or
more locations on a schedule.

| File | What it shows |
|------|---------------|
| `http-check.yaml` | A disabled HTTP check of https://example.com with basic auth and a secure variable from a Secret |

```bash
kubectl apply -f examples/synthetics/
kubectl -n o2operator get synthetics.openobserve.ai
```

## Behaviour

- Synthetics must be switched on in the server (`ZO_SYNTHETICS_ENABLED`, on by
  default) and at least one location must be registered. Otherwise the check
  reports `Ready=False` with reason `SyntheticsDisabled`.
- `spec.locations` takes location IDs such as `aws-us-east-1`, not labels.
- Credentials (basic auth, bearer token, cookie values, secure variables) are
  read only from Secrets in the check's namespace, at every sync; a changed
  Secret reaches OpenObserve at the next spec change or resync
  (`RESYNC_INTERVAL_SECONDS`).
- `spec.type` and `spec.org` cannot be changed. Changing `spec.name` renames
  the check; changing the folder moves it. Both keep its ID.
- Names are not unique in OpenObserve, but the operator does not create a
  second check with an existing name: the resource reports `SyntheticExists`
  until `spec.adopt: true` is set, and adopting needs exactly one match.
