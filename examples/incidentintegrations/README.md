# Incident integration examples (OpenObserve Enterprise v1.2.0 or later)

An `IncidentIntegration` is an inbound alert source. The server needs
`O2_INCIDENTS_ENABLED=true`.

| File | What it shows |
|------|---------------|
| `grafana.yaml` | A disabled Grafana source whose token and events path go to the Secret `grafana-incidents-token` |

```bash
kubectl apply -f examples/incidentintegrations/
kubectl -n o2operator get secret grafana-incidents-token -o jsonpath='{.data.url}' | base64 -d
```

Writing the Secret is off by default: enable it with the Helm value
`rbac.secretsWrite=true` or `manifests/06-secrets-write.yaml`
(`deploy.sh --enable-secret-write`); without it the resource reports
`SecretWriteForbidden` and creates nothing. The Secret is created and owned by
the resource and deleted with it. Raise
`spec.rotateToken` to issue a new token.
