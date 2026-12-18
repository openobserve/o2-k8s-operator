# Troubleshooting

Commands assume the operator runs in namespace `o2operator`. Use full resource
names such as `alerts.openobserve.ai`: other operators in a cluster may also
define a resource called `alerts`.

## Resource names

| Kind | Resource | Short names |
|------|----------|-------------|
| `Config` | `configs.openobserve.ai` | `o2config` |
| `Alert` | `alerts.openobserve.ai` | `o2alert` |
| `AlertTemplate` | `alerttemplates.openobserve.ai` | `o2alerttemplate`, `alerttemplate` |
| `Destination` | `destinations.openobserve.ai` | `o2dest`, `o2destination` |
| `Function` | `functions.openobserve.ai` | `o2function`, `o2func` |
| `Pipeline` | `pipelines.openobserve.ai` | `o2pipeline` |
| `Dashboard` | `dashboards.openobserve.ai` | `o2dash`, `o2dashboard` |
| `PrometheusRuleBinding` | `prometheusrulebindings.openobserve.ai` | `prb` |

## Checking status

Every resource reports a `Ready` condition; when a sync fails, its message is
the error from OpenObserve.

```bash
kubectl get o2config,o2alert,o2pipeline,o2function,o2dash -n o2operator
kubectl describe alerts.openobserve.ai my-alert -n o2operator
kubectl get alerts.openobserve.ai my-alert -n o2operator \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}'

# Not Ready, across all namespaces
kubectl get alerts.openobserve.ai -A -o json | \
  jq -r '.items[] | select(any(.status.conditions[]?; .type=="Ready" and .status=="False")) | "\(.metadata.namespace)/\(.metadata.name)"'
```

Useful status fields:

| Kind | Fields |
|------|--------|
| `Alert` | `openobserveId`, `organization`, `lastSyncTime`, `observedGeneration` |
| `Dashboard` | `dashboardId`, `folderId`, `organization` |
| `Destination` | `destinationCategory` (`alert` or `pipeline`) |
| `Function` | `lastError`, `testResults`, `dependencies` |
| `Pipeline` | `openobservePipelineId`, `lastError`, `pausedAt` |
| `PrometheusRuleBinding` | `managedAlerts`, `failedRules`, `failures` |

If `metadata.generation` is ahead of `status.observedGeneration`, the latest spec
has not been synced yet; the `Ready` message says why.

```bash
kubectl logs -n o2operator deployment/openobserve-operator --tail=200 | grep my-alert
```

## The Config is not Ready

```bash
kubectl describe configs.openobserve.ai openobserve-account -n o2operator
```

- **Secret problems**: the Secret must be in the `Config`'s namespace. With
  `key: token` it needs `username` and `token`; otherwise `username` and
  `password`. `key` must be `token`, `username`, `password` or empty.
- **`authentication failed: invalid credentials`**: OpenObserve answered 401 or
  403 to `GET /api/organizations`. Check the credentials and, on OpenObserve
  Cloud, that the service account has a role.
- **Connection errors**: check that the endpoint is reachable from the operator
  pod. For a private or self-signed CA, set `caBundleSecretRef`.
- **`EndpointRefused`**: the endpoint uses `http://` or `tlsVerify: false`
  (allowed only with `O2_ALLOW_INSECURE_ENDPOINTS=true` on the operator), or is
  not in `O2_ALLOWED_ENDPOINTS`.
- **`ConfigNotPermitted`** on a resource: its `configRef` points at a `Config`
  in another namespace that does not list the resource's namespace in
  `spec.allowedNamespaces`.
- The operator reads `/config`, and `/api/{org}/config` if `/config` returns an
  HTTP error, so a proxy that exposes only `/api/*` works.

A failed `Config` is re-checked every 5 minutes. Editing it triggers a check
sooner, at most once a minute.

## The webhook rejects a resource

The message names the problem. Common causes:

- **A dependency is missing.** Templates must exist before destinations that use
  them, and destinations and functions before alerts and pipelines. Apply in that
  order, or apply again once the dependency is Ready.
- **`OpenObserveConfig ... is not ready`**: fix the `Config` first.
- **`Failed to connect to OpenObserve`**: alert, template and destination
  requests are validated against the live server and are rejected while it is
  unreachable.
- **`spec.name is the object's name in OpenObserve and cannot be changed`**:
  `spec.name` is immutable on `Pipeline`, `Function`, `AlertTemplate` and
  `Destination`. Create a new resource with the new name and delete the old one.
- **`Stream '...' is already in use by pipeline '...'`**: OpenObserve allows one
  real-time pipeline per source stream.
- **Function test failed**: with `spec.test.enabled: true`, the function is run
  on `spec.test.events` by OpenObserve and must succeed.
- **Email destination errors**: recipients must be users of the organization,
  and SMTP must be configured in OpenObserve.

Warnings (not rejections) are printed by `kubectl apply` for deprecated fields:
`frequencyType: hours|days`, `rowTemplateType: json`, `deduplication`, and a
PromQL alert without `promqlCondition`. See
[Deprecated fields](README.md#deprecated-fields).

If every request fails with a TLS or `x509` error, the webhook's `caBundle` does
not match its certificate. With cert-manager, check the `Certificate`
`openobserve-webhook-serving-cert` is Ready; with `deploy.sh`, run it again
without `--skip-certs`.

## A resource does not update in OpenObserve

- The operator pushes a resource when its spec changes. Changing a label or
  annotation does not push it again.
- An alert or dashboard deleted from OpenObserve by hand is recreated the next
  time the resource's spec changes.
- Alert updates keep fields the CRD does not cover, as stored in OpenObserve.
  Fields the CRD covers are overwritten from the spec.

To force a push without a real change, delete and re-apply the resource. For an
alert or dashboard this creates a new OpenObserve ID.

## Rate limiting

`rate_limit_exceeded` responses (HTTP 429) are retried up to 5 times with
backoff; `kubectl logs` at `O2OPERATOR_LOG_LEVEL=debug` shows each retry. If
syncs still fail with 429, lower `O2_RATE_LIMIT_RPS` or the controller
concurrency. See [Production settings](PRODUCTION_DEPLOYMENT.md#rate-limits-and-retries).

## A deletion is stuck

Deletion waits on a finalizer while the operator removes the object from
OpenObserve. Some deletions are blocked on purpose:

| Deleting | Blocked while |
|----------|---------------|
| `Config` | alerts or pipelines reference it |
| `AlertTemplate` | a destination uses it |
| `Destination` | an alert uses it |
| `Function` | OpenObserve reports pipelines using it |

Delete the dependants first. If a resource stays in `Terminating`:

```bash
kubectl describe alerts.openobserve.ai my-alert -n o2operator
kubectl get alerts.openobserve.ai my-alert -n o2operator -o jsonpath='{.status.deletionRetryCount}'
kubectl logs -n o2operator deployment/openobserve-operator --tail=200 | grep my-alert
```

As a last resort, remove the finalizer. The object is then left in OpenObserve
and must be deleted there by hand.

```bash
kubectl patch alerts.openobserve.ai my-alert -n o2operator \
  -p '{"metadata":{"finalizers":[]}}' --type=merge
```

## The operator is not running

```bash
kubectl -n o2operator get pods -l app=openobserve-operator
kubectl -n o2operator describe pods -l app=openobserve-operator
kubectl -n o2operator logs deployment/openobserve-operator --previous
```

- **Pods stay in `ContainerCreating`**: the Secret
  `openobserve-webhook-server-cert` does not exist. Install cert-manager and
  `manifests/05-cert-manager.yaml`, or run `deploy.sh`.
- **`cannot read the kube-system namespace`**: the operator reads the
  `kube-system` namespace UID at startup to identify the cluster. Grant that, or
  set `CLUSTER_NAME`.
- **Image pull errors**: check the image name and tag in the Deployment.

## When the operator is gone

If the operator has been removed but custom resources remain with finalizers,
or the webhook blocks every change, remove the webhook configuration and the
finalizers. Objects in OpenObserve are not deleted.

```bash
kubectl delete validatingwebhookconfiguration openobserve-validating-webhook

for kind in alerts pipelines functions destinations alerttemplates dashboards prometheusrulebindings configs; do
  kubectl get "${kind}.openobserve.ai" -A -o custom-columns=NS:.metadata.namespace,NAME:.metadata.name --no-headers |
  while read -r ns name; do
    kubectl patch "${kind}.openobserve.ai" "$name" -n "$ns" -p '{"metadata":{"finalizers":[]}}' --type=merge
  done
done
```

Reapply `manifests/04-webhook.yaml` (with a valid `caBundle`) when the operator
is reinstalled. `./deploy.sh --uninstall` does this cleanup as part of removing
the operator, CRDs and namespace.

## Reporting a problem

Open an issue at
[openobserve/o2-k8s-operator](https://github.com/openobserve/o2-k8s-operator/issues)
with the operator version (logged at startup), the OpenObserve version, the
resource YAML with secrets removed, its status, and operator logs at
`O2OPERATOR_LOG_LEVEL=debug`.
