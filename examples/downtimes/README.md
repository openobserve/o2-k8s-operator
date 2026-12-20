# Downtime examples (OpenObserve Enterprise v1.2.0-rc1 or later)

A `Downtime` is a maintenance window that mutes the alerts, anomaly detections
and synthetic checks it targets. Both examples target named folders only, so
nothing else is muted.

| File | What it shows |
|------|---------------|
| `weekly-maintenance.yaml` | An alerts Folder and a weekly window (Saturdays 02:00-04:00 Berlin) that mutes it |
| `one-time-release.yaml` | A one-time window over two modules, by folder name |

```bash
kubectl apply -f examples/downtimes/weekly-maintenance.yaml
kubectl -n o2operator get downtimes.openobserve.ai
```

`one-time-release.yaml` also names the `anomaly-alerts` folder that the
anomaly alert examples create. Deleting a Downtime cancels it first when it is
active or scheduled.
