# Anomaly alert examples (OpenObserve Enterprise)

An `AnomalyAlert` is a detector trained on a stream's history that flags
buckets outside the learned band. Both examples are created disabled: a
disabled detector is neither trained nor run, so it costs nothing until it is
enabled. They name the Config `openobserve-enterprise`, a Config pointing at an
Enterprise server.

| File | What it shows |
|------|---------------|
| `request-volume.yaml` | Row count per 5 minutes with a fixed band width, fired on values above the band |
| `error-latency-custom-sql.yaml` | The custom SQL query mode with an alert budget instead of a band width |

```bash
kubectl apply -f examples/anomalyalerts/
kubectl -n o2operator get anomalyalerts.openobserve.ai
```

On an open source server the resources report `Ready=False`, reason
`EnterpriseRequired`.
