# SLO examples

An `SLO` manages one service level objective: a target over a rolling window,
measured by one indicator. Every indicator Terraform's `openobserve_slo`
supports has an example; all are created disabled.

| File | Indicator |
|------|-----------|
| `checkout-availability.yaml` | `count.singleQuery`, plus an SLO alert that names the SLO by `sloRef` |
| `count-dual-query.yaml` | `count.dualQuery` |
| `count-promql.yaml` | `count.promql` |
| `time-slice-latency.yaml` | `timeSlice` |
| `alert-uptime.yaml` | `alert`, with its source alert |

```bash
kubectl apply -f examples/destinations/http-alert-destination.yaml
kubectl apply -f examples/slos/
kubectl -n o2operator get slos.openobserve.ai
```

## Behaviour

- The webhook applies the server's rules: windows of 7, 30 or 90 days, slices
  of 60 or 300 seconds (300 when grouped), a target above 0 and below 100 with
  at most three decimals, exactly one indicator.
- An SLO alert (`Alert` with `queryCondition.type: slo`) names the objective by
  `sloCondition.sloRef` (an SLO resource in the same namespace) or `sloId`.
  The alert waits with `Ready=False` (reason `SloNotReady`) until the SLO is
  synced, and is written again if the SLO's ID changes.
- Deleting an SLO deletes it in OpenObserve, which also deletes the SLO alerts
  that watch it; their resources are then removed without error.
- An SLO with the same name in the folder is not taken over unless
  `spec.adopt: true` (reason `SLOExists`).
