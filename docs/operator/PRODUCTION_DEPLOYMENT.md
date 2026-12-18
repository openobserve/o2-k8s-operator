# Production settings

This page describes what the shipped manifests set up and which settings to
tune. For installation itself, see [Installing](MANUAL_DEPLOYMENT.md).

## What the Deployment sets up

`manifests/03-deployment.yaml` defines:

- **Deployment `openobserve-operator`**: 2 replicas with leader election
  (`--leader-elect=true`), so one replica reconciles and the other takes over if
  it stops. Rolling updates use `maxSurge: 1`, `maxUnavailable: 0`.
- **Scheduling**: preferred anti-affinity across nodes and a zone topology spread
  with `whenUnsatisfiable: ScheduleAnyway`, so pods still schedule on clusters
  without zone labels. Linux nodes only; control-plane taints are tolerated.
- **Resources**: requests 200m CPU / 256Mi memory, limits 1 CPU / 1Gi.
- **Security context**: non-root (UID 65534), read-only root filesystem, all
  capabilities dropped, `RuntimeDefault` seccomp profile. The image is built on
  distroless.
- **Probes**: liveness and startup on `/healthz`, readiness on `/readyz`, port 8081.
- **PodDisruptionBudget** `openobserve-operator-pdb` with `minAvailable: 1`.
- **Service `openobserve-operator-metrics`**: port 8080 (metrics) and 8081 (health).
- **Service `openobserve-webhook-service`**: port 443 to the webhook server on 9443.

The operator watches all namespaces. Its least-privilege ClusterRole is in
`manifests/02-rbac.yaml`, one commented rule per use: it updates only the
`openobserve.ai` kinds, reads Secrets by name (`get` only, never cached), and
only reads `PrometheusRule` objects.

### Container arguments

| Flag | Default in the binary | Set in the manifest |
|------|-----------------------|---------------------|
| `--leader-elect` | `false` | `true` |
| `--metrics-bind-address` | `:8080` | `:8080` |
| `--health-probe-bind-address` | `:8081` | `:8081` |
| `--webhook-port` | `9443` | `9443` |
| `--enable-webhooks` | `true` | `true` |

## Operator configuration

The Deployment loads every key of the ConfigMap `openobserve-operator-config`
(`manifests/02-configmap.yaml`) as an environment variable. Variables are read
at startup, so restart after a change:

```bash
kubectl -n o2operator edit configmap openobserve-operator-config
kubectl -n o2operator rollout restart deployment/openobserve-operator
```

A count or rate that is missing, not a number, or not greater than zero falls
back to the default, as does a duration that does not parse.

### Concurrency

Each controller processes this many resources in parallel.

| Variable | Default |
|----------|---------|
| `ALERT_CONTROLLER_CONCURRENCY` | 1 |
| `TEMPLATE_CONTROLLER_CONCURRENCY` | 1 |
| `DESTINATION_CONTROLLER_CONCURRENCY` | 1 |
| `PIPELINE_CONTROLLER_CONCURRENCY` | 1 |
| `FUNCTION_CONTROLLER_CONCURRENCY` | 1 |
| `CONFIG_CONTROLLER_CONCURRENCY` | 1 |
| `DASHBOARD_CONTROLLER_CONCURRENCY` | 1 |
| `PROMRULE_CONTROLLER_CONCURRENCY` | 1 |

### Intervals

| Variable | Default | Meaning |
|----------|---------|---------|
| `RECONCILE_INTERVAL_SECONDS` | 60 | How often each `Alert` is requeued |
| `PROMRULE_RECONCILE_INTERVAL_SECONDS` | 60 | How often each `PrometheusRuleBinding` resyncs |

### HTTP client

| Variable | Default | Meaning |
|----------|---------|---------|
| `O2_RATE_LIMIT_RPS` | 10 | Requests per second to each OpenObserve endpoint, shared by all controllers and webhooks |
| `O2_RATE_LIMIT_BURST` | 20 | Burst above the steady rate |
| `O2_HTTP_TIMEOUT` | `30s` | Timeout for one request |
| `O2_MAX_CONNS_PER_HOST` | 10 | Concurrent connections per host |
| `O2_MAX_IDLE_CONNS` | 100 | Idle connections kept in total |
| `O2_MAX_IDLE_CONNS_PER_HOST` | 10 | Idle connections kept per host |
| `O2_IDLE_CONN_TIMEOUT` | `90s` | How long an idle connection is kept |
| `O2_MAX_RESPONSE_BYTES` | 67108864 (64 MiB) | Largest response body read from OpenObserve; a larger one fails the request |

Durations use Go syntax (`30s`, `2m`).

### Security

| Variable | Default | Meaning |
|----------|---------|---------|
| `O2_ALLOWED_ENDPOINTS` | empty: **every `Config` is refused** | Required. Comma-separated URL prefixes a `Config` endpoint must match: scheme, host and port exactly, path as a prefix. Example: `https://openobserve.example.com,https://openobserve.openobserve.svc:5080` |
| `O2_ALLOW_ANY_ENDPOINT` | `false` | `true` accepts any endpoint instead of the allowlist. Anyone who can write a `Config` can then send its namespace's credentials anywhere |
| `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS` | empty | Namespaces whose `PrometheusRuleBinding`s may read rules from other namespaces through `namespaceSelector` (comma-separated, `*` for all) |
| `O2_ALLOW_INSECURE_ENDPOINTS` | `false` | `true` allows `http://` endpoints and `tlsVerify: false`. Use a `Config`'s `caBundleSecretRef` for a private CA instead |

Both are read on every check, but the operator reads its environment only at
start: after changing the ConfigMap, run
`kubectl -n o2operator rollout restart deployment/openobserve-operator`.

Writing a `Config` is privileged: it decides where the credentials Secret in
its namespace is sent. Limit `create`/`update` on `configs.openobserve.ai` to the
people who may use those credentials.

### Other

| Variable | Default | Meaning |
|----------|---------|---------|
| `O2OPERATOR_LOG_LEVEL` | `info` | See [Logging](LOGGING.md) |
| `SKIP_STREAM_VALIDATION` | unset | `true` stops the alert webhook from checking that the stream exists |
| `SKIP_API_VALIDATION` | unset | `true` stops the pipeline webhook from checking against OpenObserve; only the duplicate-stream check across pipelines in the cluster runs |
| `CLUSTER_NAME` | `kube-system` namespace UID | Cluster identity in the ownership tags of alerts created by `PrometheusRuleBinding`; set it when several clusters bind rules into one OpenObserve organization |

`CLUSTER_NAME` is not in the ConfigMap; add it to the ConfigMap or the
Deployment's `env`.

### Performance profiles

`scripts/apply-performance-profile.sh` replaces the ConfigMap with a preset and
restarts the operator:

```bash
scripts/apply-performance-profile.sh apply balanced   # minimal, balanced, high, extreme, custom
scripts/apply-performance-profile.sh show
```

It uses the namespace in `$NAMESPACE` (default `o2operator`) and sets the log
level, the HTTP client variables and the concurrency of the alert, template,
destination, pipeline, function and config controllers. Because it applies a
whole ConfigMap, keys it does not list, such as `DASHBOARD_CONTROLLER_CONCURRENCY`,
can be dropped and fall back to their defaults.

## Rate limits and retries

Requests are paced locally by `O2_RATE_LIMIT_RPS` and `O2_RATE_LIMIT_BURST`.
The limit belongs to each API client, and the operator creates a client per
reconcile and per webhook request, so it is not a cap on the operator's total
request rate. When OpenObserve still refuses a request with HTTP 429 and a
`rate_limit_exceeded` body, the client retries it up to 5 times. It waits for
`Retry-After` when the server sends one (giving up if that is more than a
minute), otherwise for an exponential backoff from 1 second up to 30 seconds,
with jitter. A 429 without `rate_limit_exceeded`, such as a login lockout, is not
retried.

If many resources are applied at once and OpenObserve rate-limits the operator,
lower `O2_RATE_LIMIT_RPS` or the controller concurrency rather than raising them.

## Metrics

Prometheus metrics are served on port 8080 at `/metrics`, and the pod template
carries `prometheus.io/scrape` annotations. Besides the standard
controller-runtime metrics (for example `controller_runtime_reconcile_total`
and `controller_runtime_reconcile_errors_total`), the operator exports:

- `o2_operator_promrule_alerts`
- `o2_operator_promrule_rule_failures`
- `o2_operator_promrule_ready`
- `o2_operator_promrule_sync_total`

```bash
kubectl -n o2operator port-forward svc/openobserve-operator-metrics 8080:8080
curl -s localhost:8080/metrics | grep o2_operator
```

The repository does not ship a `ServiceMonitor`; create one for the
`openobserve-operator-metrics` Service, port `metrics`, if you use the
Prometheus Operator.

## Hardened RBAC

The operator reads Secrets through its own ClusterRole,
`openobserve-operator-secrets` (`get` only). By default it is bound
cluster-wide, so the operator can read any Secret by name. To limit it to the
namespaces that hold `Config`s, replace the ClusterRoleBinding with a
RoleBinding in each of those namespaces:

```bash
kubectl delete clusterrolebinding openobserve-operator-secrets
```

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: openobserve-operator-secrets
  namespace: team-a            # one per namespace that holds Configs
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: openobserve-operator-secrets
subjects:
- kind: ServiceAccount
  name: openobserve-operator
  namespace: o2operator
```

A `Config` in a namespace without the RoleBinding goes `Ready=False` with a
`forbidden` error. Re-applying `install.yaml` or running `deploy.sh` creates
the ClusterRoleBinding again; delete it after each upgrade.

## Credentials

Each `Config` reads its credentials from a Secret in its own namespace. Use a
service account (`key: token`) rather than a user password where you can. The
Secret can be created by any tool that writes Kubernetes Secrets, such as
External Secrets Operator or Sealed Secrets. Rotate a credential by updating the
Secret.

## Upgrading

Read the [CHANGELOG](../../CHANGELOG.md) for the target version first.

- **Release `install.yaml`**: apply the new release's `install.yaml`. It carries
  the CRDs, so they are updated in the same step.
- **deploy.sh**: run it again from a checkout of the new version, with
  `--image` and `--tag` if you pin the image.
- **Numbered manifests**: apply the `01-*.crd.yaml` files first, then the rest.

```bash
kubectl -n o2operator rollout status deployment/openobserve-operator
```

## Backing up

The custom resources are the source of truth; keep them in Git. To export what
is in the cluster:

```bash
kubectl get configs.openobserve.ai,alerts.openobserve.ai,alerttemplates.openobserve.ai,destinations.openobserve.ai,functions.openobserve.ai,pipelines.openobserve.ai,dashboards.openobserve.ai,prometheusrulebindings.openobserve.ai -A -o yaml > openobserve-resources.yaml
```
