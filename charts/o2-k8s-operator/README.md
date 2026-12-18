# o2-k8s-operator Helm chart

Installs the [OpenObserve Kubernetes operator](https://github.com/openobserve/o2-k8s-operator):
the eight `openobserve.ai` CRDs, the operator Deployment, its RBAC, and the
validating admission webhook. The operator turns `Config`, `Alert`,
`AlertTemplate`, `Destination`, `Function`, `Pipeline`, `Dashboard` and
`PrometheusRuleBinding` resources into objects in OpenObserve.

| | |
|---|---|
| Chart | `oci://ghcr.io/openobserve/charts/o2-k8s-operator` |
| Kubernetes | >= 1.28 |
| Helm | >= 3.8 |

## Install

```bash
helm install o2-k8s-operator oci://ghcr.io/openobserve/charts/o2-k8s-operator \
  --version 2.0.0 --namespace o2operator --create-namespace \
  --set 'config.allowedEndpoints={https://openobserve.example.com}'
```

`config.allowedEndpoints` is required in practice: while it is empty (and
`config.allowAnyEndpoint` is false) the chart installs, but every `Config` is
refused with reason `EndpointRefused` and no credentials are read or sent. The
install notes say so. For an in-cluster OpenObserve over plain HTTP add
`--set config.allowInsecureEndpoints=true`.

From a checkout: `helm install o2-k8s-operator charts/o2-k8s-operator ...`.

Everything is created in the release namespace. Resource names start with the
release's full name: the release name if it contains `o2-k8s-operator`,
otherwise `<release>-o2-k8s-operator` (`fullnameOverride` replaces it).

## Upgrade

```bash
helm upgrade o2-k8s-operator oci://ghcr.io/openobserve/charts/o2-k8s-operator \
  --version <version> --namespace o2operator --reuse-values
```

- The image defaults to the chart's `appVersion`, so upgrading the chart
  upgrades the operator.
- A change to any `config.*` value rolls the pods: the pod template carries a
  checksum of the ConfigMap, because the operator reads its settings only at
  start.
- The webhook certificate Helm generated on install is reused (see below).

### CRD upgrades

The CRDs are rendered from `templates/crds/`, not Helm's `crds/` directory,
because Helm never upgrades CRDs in `crds/`. So `helm upgrade` applies new CRD
schemas together with the operator that needs them. They are annotated
`helm.sh/resource-policy: keep` (`crds.keep`), so neither an upgrade that drops
them nor `helm uninstall` deletes them, which would delete every custom
resource. Set `crds.install=false` to manage the CRDs outside Helm (for example
with the release's `crds.yaml`); then apply the new CRDs before upgrading the
chart.

## Uninstall

Delete the custom resources first while the operator still runs, so it removes
their objects from OpenObserve, then uninstall:

```bash
kubectl delete dashboards.openobserve.ai,pipelines.openobserve.ai,alerts.openobserve.ai,prometheusrulebindings.openobserve.ai --all -A
kubectl delete functions.openobserve.ai,destinations.openobserve.ai --all -A
kubectl delete alerttemplates.openobserve.ai --all -A
kubectl delete configs.openobserve.ai --all -A
helm uninstall o2-k8s-operator --namespace o2operator
```

The CRDs stay (`crds.keep`). Delete them yourself once nothing uses them:
`kubectl delete crd -l app.kubernetes.io/part-of=o2-k8s-operator`.

## Webhook certificate

| `webhook.certManager.enabled` | Certificate |
|---|---|
| `false` (default) | Helm generates a CA and a serving certificate (`genCA`, `genSignedCert`, valid `webhook.certValidityDays`) into the Secret `<fullname>-webhook-cert`, and sets every webhook's `caBundle` to that CA. On upgrade the chart reads the Secret back with `lookup` and reuses it, so neither the certificate nor `caBundle` changes. Delete the Secret and upgrade to rotate. `helm template` and `--dry-run=client` cannot read the cluster and always show a new pair. |
| `true` | cert-manager (installed separately) issues the certificate from the chart's self-signed `Issuer`, or from `webhook.certManager.issuerRef`, and fills `caBundle` through the `cert-manager.io/inject-ca-from` annotation. |

`webhook.enabled=false` passes `--enable-webhooks=false` and renders no webhook
configuration, Service or certificate. Resources are then checked only by the
CRD schemas, and problems surface in their `Ready` condition.

## RBAC

The ClusterRole has exactly the rules of `manifests/02-rbac.yaml`, one per call
the operator makes (`scripts/chart-test.sh` fails on drift). Secrets are read
by name (`get` only):

- `rbac.secretsClusterWide=true` (default): ClusterRole and ClusterRoleBinding
  `<fullname>-secrets`.
- `rbac.secretsClusterWide=false`: nothing cluster-wide. Each namespace in
  `rbac.secretNamespaces` gets a Role and RoleBinding `<fullname>-secrets`; for
  other namespaces that hold `Config`s, create the same pair yourself (see
  [Security](../../docs/guides/security.md#hardened-secret-access)). A `Config`
  without access goes `Ready=False` with a `forbidden` error.

## Values

`values.schema.json` validates every value and rejects unknown top-level keys.

| Key | Default | Description |
|-----|---------|-------------|
| `nameOverride` | `""` | Replaces the chart name in resource names and the `app.kubernetes.io/name` label |
| `fullnameOverride` | `""` | Replaces the resource name prefix; `openobserve-operator` keeps the manifest install's names |
| `replicaCount` | `2` | Operator replicas; leader election keeps one active |
| `image.repository` | `ghcr.io/openobserve/o2-k8s-operator` | Also published as `public.ecr.aws/zinclabs/o2operator` |
| `image.tag` | `""` | Empty uses the chart's `appVersion` |
| `image.digest` | `""` | `sha256:...`; used instead of the tag when set |
| `image.pullPolicy` | `IfNotPresent` | `Always`, `IfNotPresent` or `Never` |
| `imagePullSecrets` | `[]` | e.g. `[{name: regcred}]` |
| `serviceAccount.create` | `true` | When false, `serviceAccount.name` must name an existing one |
| `serviceAccount.name` | `""` | Empty uses the full name |
| `serviceAccount.annotations` | `{}` | |
| `rbac.secretsClusterWide` | `true` | Bind `get` on Secrets cluster-wide |
| `rbac.secretNamespaces` | `[]` | With `secretsClusterWide=false`: namespaces that get a Secret Role and RoleBinding |
| `leaderElection.enabled` | `true` | `--leader-elect`; keep on with more than one replica |
| `config.allowedEndpoints` | `[]` | `O2_ALLOWED_ENDPOINTS`: URL prefixes a `Config` endpoint must match. Required |
| `config.allowAnyEndpoint` | `false` | `O2_ALLOW_ANY_ENDPOINT`: accept any endpoint |
| `config.allowInsecureEndpoints` | `false` | `O2_ALLOW_INSECURE_ENDPOINTS`: allow `http://` and `tlsVerify: false` |
| `config.promruleCrossNamespaceBindings` | `[]` | `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS`: namespaces whose bindings may read other namespaces' rules (`*` for all) |
| `config.maxResponseBytes` | `67108864` | `O2_MAX_RESPONSE_BYTES` |
| `config.logLevel` | `info` | `O2OPERATOR_LOG_LEVEL`: `error`, `info`, `debug`, `debug2` or an integer |
| `config.concurrency.{alert,template,destination,pipeline,function,config,dashboard,promrule}` | `1` | `*_CONTROLLER_CONCURRENCY` |
| `config.rateLimit.rps` | `10` | `O2_RATE_LIMIT_RPS`, per OpenObserve endpoint |
| `config.rateLimit.burst` | `20` | `O2_RATE_LIMIT_BURST` |
| `config.http.timeout` | `30s` | `O2_HTTP_TIMEOUT` |
| `config.http.maxConnsPerHost` | `10` | `O2_MAX_CONNS_PER_HOST` |
| `config.http.maxIdleConns` | `100` | `O2_MAX_IDLE_CONNS` |
| `config.http.maxIdleConnsPerHost` | `10` | `O2_MAX_IDLE_CONNS_PER_HOST` |
| `config.http.idleConnTimeout` | `90s` | `O2_IDLE_CONN_TIMEOUT` |
| `config.reconcileIntervalSeconds` | `60` | `RECONCILE_INTERVAL_SECONDS` |
| `config.promruleReconcileIntervalSeconds` | `60` | `PROMRULE_RECONCILE_INTERVAL_SECONDS` |
| `config.clusterName` | `""` | `CLUSTER_NAME`; empty uses the `kube-system` namespace UID |
| `config.skipStreamValidation` | `false` | `SKIP_STREAM_VALIDATION=true` |
| `config.skipApiValidation` | `false` | `SKIP_API_VALIDATION=true` |
| `config.extraEnv` | `{}` | Extra variables in the ConfigMap |
| `webhook.enabled` | `true` | Register the admission webhook |
| `webhook.port` | `9443` | Webhook server port in the pod |
| `webhook.failurePolicy` | `Fail` | `Fail` or `Ignore` |
| `webhook.timeoutSeconds` | `10` | 1 to 30 |
| `webhook.certManager.enabled` | `false` | Use cert-manager for the serving certificate |
| `webhook.certManager.issuerRef` | `{}` | Existing issuer, e.g. `{kind: ClusterIssuer, name: my-ca}` |
| `webhook.certValidityDays` | `3650` | Validity of the certificate Helm generates |
| `crds.install` | `true` | Install and upgrade the CRDs |
| `crds.keep` | `true` | Annotate the CRDs `helm.sh/resource-policy: keep` |
| `metrics.port` | `8080` | Metrics port (`/metrics`) and metrics Service port |
| `metrics.service.annotations` | Prometheus scrape annotations | |
| `healthPort` | `8081` | Probe port (`/healthz`, `/readyz`) |
| `extraArgs` | `[]` | Extra container arguments, e.g. `[--zap-encoder=json]` |
| `pdb.enabled` | `true` | PodDisruptionBudget, rendered only with more than one replica |
| `pdb.minAvailable` | `1` | |
| `resources` | requests 200m / 256Mi, limits 1 CPU / 1Gi | |
| `podSecurityContext` | `{}` | |
| `securityContext` | non-root 65534, read-only root filesystem, no capabilities, `RuntimeDefault` seccomp | Same as `manifests/03-deployment.yaml` |
| `podAnnotations` | `{}` | Merged over the Prometheus scrape annotations |
| `podLabels` | `{}` | |
| `priorityClassName` | `""` | |
| `nodeSelector` | `kubernetes.io/os: linux` | |
| `tolerations` | control-plane and master `NoSchedule` | |
| `affinity` | preferred anti-affinity across nodes | Rendered with `tpl`, so it may use `{{ .Release.Name }}` |
| `topologySpreadConstraints` | zone spread, `ScheduleAnyway` | Rendered with `tpl` |
| `terminationGracePeriodSeconds` | `30` | |

## Moving from the manifests or deploy.sh

The plain-manifest install keeps working and will be deprecated in a future
release. The two installs name their objects differently and Helm cannot adopt
objects it did not create, so remove the manifest install's operator objects
(keeping the CRDs and namespace), let Helm adopt the CRDs, and install the
chart. The steps are in
[Upgrading](../../docs/guides/upgrading.md#moving-from-the-manifests-to-helm).

## Testing the chart

```bash
helm lint --strict charts/o2-k8s-operator
scripts/chart-test.sh          # helm template across a values matrix + kubeconform + assertions
INSTALL_METHOD=helm make e2e   # kind + OpenObserve + this chart + every example
```
