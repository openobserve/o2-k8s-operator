# Composite alert examples

A `CompositeAlert` fires on a boolean expression over the states of other
alerts, so it never re-runs their queries. Children are named by key in the
expression and resolved either from an `Alert` resource in the same namespace
(`alertRef`) or from an OpenObserve alert ID (`alertId`).

| File | What it shows |
|------|---------------|
| `errors-and-latency.yaml` | Two disabled scheduled alerts and a disabled composite that fires when both fire |

```bash
kubectl apply -f examples/destinations/http-alert-destination.yaml
kubectl apply -f examples/compositealerts/
kubectl -n o2operator get compositealerts.openobserve.ai
```

## Behaviour

- The expression uses `&&`, `||`, `!` and parentheses over brace-wrapped keys,
  with 2 to 10 distinct children. The webhook parses it, and once every child
  has an ID it is checked by OpenObserve (`/alerts/composites/validate`); the
  controller checks it again on every sync and records the verdict and any
  advisory warning (such as `child_disabled`) in the `Validated` condition.
- `status.expression` is the form OpenObserve stores, over alert IDs, and
  `status.children` lists what each key resolved to.
- A composite waits with `Ready=False` (reason `ChildNotReady`) until every
  `alertRef` is synced, and is written again when a child's ID changes.
- OpenObserve refuses to delete an alert a composite still uses. Deleting both
  at once works: the alert's deletion is retried every minute until the
  composite is gone.
- An alert or composite with the same name in the folder is not taken over
  unless `spec.adopt: true` (reason `CompositeAlertExists`).
