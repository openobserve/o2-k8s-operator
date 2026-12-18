# Config and security

Source of truth: `internal/configref/configref.go` (policy, grants),
`internal/webhook/config_webhook.go`, `internal/controller/openobserveconfig_controller.go`,
`manifests/02-rbac.yaml`, and the chart's `values.yaml`.

## Config

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: o2-service-account
  namespace: team-a
type: Opaque
stringData:
  username: operator-bot@example.com
  token: <service-account-token>
---
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: openobserve-account
  namespace: team-a
spec:
  endpoint: https://openobserve.example.com   # must match the operator's allowlist
  organization: default                       # Cloud: the organization identifier
  credentialsSecretRef:
    name: o2-service-account
    key: token                                # token -> username+token; password/username/empty -> username+password
  allowedNamespaces: [team-b]                 # optional: other namespaces whose resources may use this Config ("*" = all)
  caBundleSecretRef:                          # optional: private CA, PEM, key default ca.crt
    name: openobserve-ca
```

- The Secret is read from the `Config`'s namespace only. `key` other than
  `token`, `username`, `password` or empty is rejected.
- OpenObserve Cloud: endpoint `https://api.openobserve.ai`, a service account
  (SSO means no password login) with a role covering alerts, templates,
  destinations, functions, pipelines, dashboards and folders.
- The webhook never contacts the endpoint. The controller checks the policy,
  reads `/config` (or `/api/{org}/config` behind an `/api`-only proxy) and lists
  organizations. Re-check: on change (at most once a minute), every 15 min
  while Ready, every 5 min while not.

## Operator policy

| Helm value | Variable | Default |
|---|---|---|
| `config.allowedEndpoints` | `O2_ALLOWED_ENDPOINTS` | empty: refuse every Config |
| `config.allowAnyEndpoint` | `O2_ALLOW_ANY_ENDPOINT` | `false` |
| `config.allowInsecureEndpoints` | `O2_ALLOW_INSECURE_ENDPOINTS` | `false` |
| `config.promruleCrossNamespaceBindings` | `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS` | empty |
| `config.maxResponseBytes` | `O2_MAX_RESPONSE_BYTES` | 64 MiB |

Order of checks for a `Config` endpoint: must be an `http(s)` URL; `http://` and
`tlsVerify: false` refused unless insecure is allowed; then the allowlist,
unless allow-any. An allowlist entry matches scheme, host and port exactly and
the path on segment boundaries. Every refusal is `Ready=False`, reason
`EndpointRefused`, and no Secret is read.

Other guarantees: redirects (3xx) are never followed; a resource may use a
`Config` in another namespace only when that `Config` lists its namespace
(`ConfigNotPermitted` otherwise, no server call). Writing `Config`s is
privileged; restrict `create`/`update` on `configs.openobserve.ai`.

## RBAC

The ClusterRole (identical in `manifests/02-rbac.yaml` and the chart, tested):
`get list watch update` on the eight kinds, `update` on their `status` and
`finalizers`, `get` on namespace `kube-system`, `list` namespaces, `get list
watch` on `prometheusrules`, `create patch` on events. Leader election: a Role
on `leases`. Secrets: `get` only, cluster-wide by default; Helm
`rbac.secretsClusterWide=false` with `rbac.secretNamespaces=[...]` limits it to
Role+RoleBinding pairs in those namespaces.

## Helm install facts

- Chart `openobserve/o2-k8s-operator` from `helm repo add openobserve https://charts.openobserve.ai`
  (source: github.com/openobserve/openobserve-helm-chart, `charts/o2-k8s-operator`).
- Everything in the release namespace; names `<fullname>`, `<fullname>-config`,
  `<fullname>-webhook`, `<fullname>-webhook-cert`,
  `<fullname>-validating-webhook`.
- Webhook cert: Helm-generated and reused via `lookup` (default), or
  cert-manager (`webhook.certManager.enabled`, optional `issuerRef`).
- `webhook.enabled=false` -> `--enable-webhooks=false`, nothing webhook-related
  rendered.
- Settings changes roll the pods (checksum annotation).
