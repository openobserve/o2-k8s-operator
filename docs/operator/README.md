# OpenObserve Kubernetes Operator

The operator reconciles Kubernetes custom resources into OpenObserve alerts,
alert templates, destinations, functions, pipelines and dashboards, and turns
Prometheus Operator `PrometheusRule` objects into OpenObserve alerts. It manages
configuration only; it does not install OpenObserve.

It works with the open-source edition of OpenObserve, OpenObserve Enterprise and
OpenObserve Cloud. Source, releases and issues are at
[openobserve/o2-k8s-operator](https://github.com/openobserve/o2-k8s-operator).

## Documentation

| Page | Contents |
|------|----------|
| [Installing](MANUAL_DEPLOYMENT.md) | Release `install.yaml` with cert-manager, or the numbered manifests by hand; uninstalling |
| [deploy.sh](DEPLOY_SCRIPT_USAGE.md) | Installing without cert-manager; script options |
| [Production settings](PRODUCTION_DEPLOYMENT.md) | Deployment defaults, concurrency, rate limits, metrics, upgrades |
| [Logging](LOGGING.md) | Log levels and how to change them |
| [Alert query types](ALERT_QUERY_TYPES.md) | Real-time, SQL, PromQL and custom alerts; schedules |
| [Troubleshooting](TROUBLESHOOTING.md) | Status, webhook rejections, stuck deletions |
| [Local development](LOCAL_DEVELOPMENT.md) | `make run`, `make e2e` |
| [Examples](../../examples/) | One example per resource kind and variant |
| [o2 CLI](../cli/README.md) | The command-line tool in the same repository |

There is no Helm chart.

## Requirements

- Kubernetes 1.28 or later
- OpenObserve 0.14 or later
- cert-manager, if you install from the release `install.yaml`
- The Prometheus Operator `PrometheusRule` CRD, only if you use `PrometheusRuleBinding`

## Resources

All kinds are in the `openobserve.ai/v1alpha1` API group and are namespaced.

| Kind | Short names | OpenObserve object |
|------|-------------|--------------------|
| `Config` | `o2config` | Connection and credentials for one OpenObserve organization |
| `Alert` | `o2alert` | Real-time and scheduled alerts (SQL, PromQL, custom conditions) |
| `AlertTemplate` | `o2alerttemplate`, `alerttemplate` | Notification templates |
| `Destination` | `o2dest`, `o2destination` | Alert destinations (HTTP, email, SNS) and pipeline destinations |
| `Function` | `o2function`, `o2func` | VRL functions |
| `Pipeline` | `o2pipeline` | Real-time and scheduled pipelines |
| `Dashboard` | `o2dash`, `o2dashboard` | Dashboards, placed in a folder |
| `PrometheusRuleBinding` | `prb` | Syncs selected `PrometheusRule` objects into OpenObserve alerts |

Every resource other than `Config` names its `Config` in `spec.configRef`
(`name`, plus `namespace` when the `Config` is in another namespace).

## Quick start

1. Install the operator. With cert-manager already in the cluster:

   ```bash
   kubectl apply -f https://github.com/openobserve/o2-k8s-operator/releases/latest/download/install.yaml
   ```

   Without cert-manager, use [deploy.sh](DEPLOY_SCRIPT_USAGE.md) with
   `--allowed-endpoints`.

   Then allow the OpenObserve URLs `Config`s may use; until this is set every
   `Config` is refused with reason `EndpointRefused`:

   ```bash
   kubectl -n o2operator patch configmap openobserve-operator-config --type merge \
     -p '{"data":{"O2_ALLOWED_ENDPOINTS":"https://openobserve.example.com"}}'
   kubectl -n o2operator rollout restart deployment/openobserve-operator
   ```

2. Create a Secret and a `Config`. A service account uses `key: token` and a
   Secret with `username` and `token`; a user account uses `key: password` and a
   Secret with `username` and `password`. See [examples/configs](../../examples/configs/).

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: openobserve-credentials
     namespace: o2operator
   type: Opaque
   stringData:
     username: ci-bot@example.com
     token: <service-account-token>
   ---
   apiVersion: openobserve.ai/v1alpha1
   kind: Config
   metadata:
     name: openobserve-account
     namespace: o2operator
   spec:
     endpoint: https://openobserve.example.com
     organization: default
     credentialsSecretRef:
       name: openobserve-credentials
       key: token
   ```

   ```bash
   kubectl -n o2operator get configs.openobserve.ai
   ```

   Wait for `READY` to be `True`.

3. Apply resources. Every file under [examples](../../examples/) uses the
   `Config` `openobserve-account` in namespace `o2operator` and the
   organization `default`, so they apply unchanged once that `Config` is Ready:

   ```bash
   kubectl apply -f examples/destinations/http-alert-destination.yaml
   kubectl apply -f examples/alerts/scheduled-sql-logs-alert.yaml
   kubectl -n o2operator get alerts.openobserve.ai
   ```

### Connecting to OpenObserve Cloud

- **Endpoint:** `https://api.openobserve.ai`
- **Organization:** use the organization identifier. It is shown in the Cloud UI
  and returned by `GET /api/organizations`. The display name also resolves.
- **Credentials:** Cloud uses SSO, so password login is not available. Create a
  service account in the organization and use its email and token with
  `key: token`.
- **Permissions:** the service account needs a role that grants access to the
  objects the operator manages (alerts, templates, destinations, functions,
  pipelines, dashboards and folders). Without one, every API call returns
  `403 Unauthorized Access` and resources fail to sync.

See [examples/configs/cloud-service-account-example.yaml](../../examples/configs/cloud-service-account-example.yaml).

## How a Config is checked

The operator validates a `Config` by first checking its endpoint against the
operator's policy (see [Security notes](#security-notes)), then reading the
server's `/config` endpoint and listing organizations with the credentials. When `/config` answers with an
HTTP error, for example behind a proxy that forwards only `/api/*`, it reads
`/api/{org}/config` instead. The reported `build_type` is logged and not
otherwise used.

Validation runs on create and update (at most once a minute), every 15 minutes
while the `Config` is Ready, and every 5 minutes while it is not. Resources that
reference a `Config` that is not Ready are not synced.

## How changes are applied

- A resource is pushed to OpenObserve when it is created and whenever its spec
  changes (`metadata.generation`). Label and annotation changes do not cause a push.
- Updating an `Alert` or `Dashboard` keeps its OpenObserve ID. Alert updates read
  the stored alert first, so settings the CRD does not cover (for example, ones
  made in the UI) are kept.
- Changing an alert's `folderName` or `folderId`, or a dashboard's `folderName`,
  moves it to the new folder; it is not recreated.
- On create, an alert with the same name in the target folder, or a dashboard
  with the same title in the target folder, is adopted instead of duplicated.
- `spec.name` cannot be changed on `Pipeline`, `Function`, `AlertTemplate` and
  `Destination` (CRD validation rule). Delete the resource and create a new one.
- Changing the organization of an alert or dashboard deletes it from the old
  organization and creates it in the new one.
- Requests that OpenObserve refuses with HTTP 429 `rate_limit_exceeded` are
  retried with backoff. See
  [Production settings](PRODUCTION_DEPLOYMENT.md#rate-limits-and-retries).
- Deleting a resource deletes the object from OpenObserve. A finalizer holds the
  Kubernetes resource while the operator does this.

### Deprecated fields

These are still accepted; the webhook returns a warning when they are used.

| Field | Behaviour |
|-------|-----------|
| `triggerCondition.frequencyType: hours` or `days` | Converted to minutes (x60 or x1440) and sent as `minutes`. Use `minutes` or `cron`. Applies to alerts and scheduled pipelines. |
| `rowTemplateType: json` | Sent as `Json`. Use `String` or `Json`. |
| `Alert` `spec.deduplication` | Ignored by OpenObserve. Use the organization's alert deduplication settings in OpenObserve. |
| PromQL alert without `queryCondition.promqlCondition` | `triggerCondition.operator` and `threshold` are used as the PromQL value comparison. Set `promqlCondition` instead. |

## Admission webhooks

The operator registers a validating webhook for `Config`, `Alert`,
`AlertTemplate`, `Destination`, `Function`, `Pipeline` and `Dashboard`
(`manifests/04-webhook.yaml`, `failurePolicy: Fail`, 10 second timeout).
`PrometheusRuleBinding` has no webhook.

- **Apply order matters.** Resources are checked against OpenObserve when they
  are created or updated, so apply the `Config` and its Secret first, then alert
  templates, destinations and functions, then alerts and pipelines. A resource
  whose dependency does not exist yet is rejected; apply it again once the
  dependency is Ready.
- **OpenObserve must be reachable.** Alert, alert template and destination
  requests are rejected while the referenced OpenObserve cannot be reached or
  rejects the credentials, or whose `configRef` points at a `Config` in another
namespace that does not grant theirs. Function requests are rejected when OpenObserve
  rejects the credentials or when `spec.test` is enabled and the test fails; if
  OpenObserve is only unreachable they are let through. Dashboard requests are
  rejected while the referenced `Config` is not Ready. Config and pipeline
  requests only log a warning when OpenObserve cannot be reached.
- **Dependencies block deletion.** A `Config` cannot be deleted while alerts or
  pipelines reference it, an `AlertTemplate` while a destination uses it, a
  `Destination` while an alert uses it, and a `Function` while OpenObserve
  reports pipelines using it.

## Security notes

- **Configs are namespace-scoped grants.** A resource may use only a `Config`
  in its own namespace. To share a `Config`, its owner lists the other
  namespaces in `spec.allowedNamespaces` (`"*"` allows every namespace). A
  resource whose `configRef` is not granted is rejected by the webhook, and the
  controller reports `Ready=False` with reason `ConfigNotPermitted` without
  calling OpenObserve. If a grant is removed after a resource was synced,
  deleting that resource waits (its finalizer stays) until the grant returns,
  so the OpenObserve object is not orphaned with credentials the namespace no
  longer has.
- **Credentials stay in the `Config`'s namespace and go only to approved
  endpoints.** The credentials Secret (and the optional CA Secret) are always
  read from the `Config`'s own namespace. The `Config` webhook only checks the
  spec and that the Secrets hold the expected keys; it never contacts the
  endpoint. The controller tests the connection and reports it in the `Ready`
  condition.
- **Endpoint allowlist (required).** Set `O2_ALLOWED_ENDPOINTS` in the
  operator's ConfigMap to the OpenObserve URLs your cluster may use
  (comma-separated prefixes; scheme, host and port must match exactly, the path
  is a prefix). Any other endpoint is rejected by the webhook and refused by the
  controller before credentials are read. While it is empty, which is how the
  manifests ship, every `Config` is refused. `O2_ALLOW_ANY_ENDPOINT=true`
  accepts any endpoint instead; avoid it on shared clusters.
- **Writing a `Config` is privileged.** A `Config` decides where the
  credentials Secret in its namespace is sent, so anyone who can create or edit
  `Config`s in a namespace can use that namespace's OpenObserve credentials
  against any allowed endpoint. Grant `configs.openobserve.ai` write access only
  to those who may use the credentials.
- **Redirects are not followed.** A 3xx answer from OpenObserve fails the
  request instead of forwarding the credentials to the new location; set the
  endpoint to the final URL.
- **PrometheusRuleBindings stay in their namespace.** A binding reads rules
  only from its own namespace unless its namespace is listed in
  `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS`; see
  [examples/prometheusrules](../../examples/prometheusrules/README.md#reading-rules-from-other-namespaces).
- **Encrypted transport by default.** `http://` endpoints and
  `tlsVerify: false` are refused unless the operator runs with
  `O2_ALLOW_INSECURE_ENDPOINTS=true`. For a private CA, put the PEM bundle in a
  Secret and set `spec.caBundleSecretRef` (`name`, optional `key`, default
  `ca.crt`).
- **Least-privilege RBAC.** The ClusterRole (`manifests/02-rbac.yaml`) grants
  read and update on the `openobserve.ai` kinds, `get` on Secrets (they are
  read by name and never cached or watched), read on `PrometheusRule`s, list on
  namespaces (for `PrometheusRuleBinding` namespace selectors), `get` on the
  `kube-system` namespace (cluster identity) and event creation. Each rule names
  the code that needs it. Secret `get` is a separate ClusterRole that can be
  bound per namespace; see
  [Hardened RBAC](PRODUCTION_DEPLOYMENT.md#hardened-rbac).
- **Bounded responses.** Response bodies from OpenObserve are capped at
  `O2_MAX_RESPONSE_BYTES` (default 64 MiB).
- The webhook serves TLS with a certificate from cert-manager or from `deploy.sh`.

## Contributing and issues

See [CONTRIBUTING.md](../../CONTRIBUTING.md). Report bugs and feature requests in
[GitHub issues](https://github.com/openobserve/o2-k8s-operator/issues).
