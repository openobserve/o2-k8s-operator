# Logging

The operator logs through controller-runtime with a zap backend, in zap's
development (console) format, to stdout.

## Setting the level

Set `O2OPERATOR_LOG_LEVEL` in the `openobserve-operator-config` ConfigMap
(default `info`) and restart:

```bash
kubectl -n o2operator patch configmap openobserve-operator-config \
  --type merge -p '{"data":{"O2OPERATOR_LOG_LEVEL":"debug"}}'
kubectl -n o2operator rollout restart deployment/openobserve-operator
```

For a quick change without editing the ConfigMap, a container `env` entry takes
precedence over `envFrom`:

```bash
kubectl -n o2operator set env deployment/openobserve-operator O2OPERATOR_LOG_LEVEL=debug2
```

| Value | Logs |
|-------|------|
| `error` | Errors only |
| `info` | Info and errors (default) |
| `debug` | Adds debug messages (verbosity 1), such as rate-limit retries |
| `debug2` | Adds verbosity 2, including every HTTP request the client sends |
| an integer `n` | Verbosity `n` |

Named levels are accepted in lower or upper case (`debug` or `DEBUG`). Any other
value that is not an integer means `info`.

When `O2OPERATOR_LOG_LEVEL` is not set at all, the standard controller-runtime
zap flags apply instead, for example `--zap-log-level=debug` or
`--zap-encoder=json` in the container arguments.

## Reading logs

```bash
kubectl -n o2operator logs deployment/openobserve-operator -f
kubectl -n o2operator logs -l app=openobserve-operator --prefix --tail=200
kubectl -n o2operator logs deployment/openobserve-operator --previous
```

Only the leader replica reconciles, so reconcile messages appear in one pod.
Webhook requests are served by whichever pod the Service routes to.

At startup the operator logs its version, git commit and build date (logger
`setup`), the concurrency settings, and each webhook path it registers. Requests
to OpenObserve log under `openobserve-client`. Reconcile and webhook messages
carry the controller and the resource's namespace and name.
