# Manifests

> **Notice:** Helm (`openobserve/o2-k8s-operator` from `https://charts.openobserve.ai`) is the
> recommended install. The plain-manifest install (`install.yaml`, `deploy.sh`
> and these files) keeps working and will be deprecated in a future release.

Kubernetes manifests for the operator. The numbered files are the sources;
`crds.yaml` and `install.yaml` are generated from them by
`scripts/bundle-manifests.sh` (`make manifests`) and must not be edited by hand.

| File | Contents |
|------|----------|
| `00-namespace.yaml` | Namespace `o2operator` |
| `01-o2*.crd.yaml` | One CRD per kind: `Config`, `Alert`, `AlertTemplate`, `Destination`, `Function`, `Pipeline`, `Dashboard`, `PrometheusRuleBinding`, `Folder`, `Stream`, `SavedView`, `CompositeAlert`, `SLO`, `Synthetic`, `StatusPage`, `StatusPageDomain`, `AnomalyAlert`, `Downtime`, `RegexPattern`, `StreamPatternAssociation`, `OncallTeam`, `OncallOwnershipRule`, `IncidentIntegration` |
| `02-rbac.yaml` | ServiceAccount, ClusterRole and ClusterRoleBinding `openobserve-operator`; the ClusterRole for reading Secrets, bound, and the one for writing the Secrets IncidentIntegration owns, unbound |
| `02-configmap.yaml` | ConfigMap `openobserve-operator-config`: concurrency, rate limits, HTTP client, log level |
| `03-deployment.yaml` | Deployment (2 replicas, leader election), PodDisruptionBudget, metrics Service and webhook Service |
| `04-webhook.yaml` | `ValidatingWebhookConfiguration` `openobserve-validating-webhook` |
| `05-cert-manager.yaml` | cert-manager `Issuer` and `Certificate` for the webhook serving certificate |
| `06-secrets-write.yaml` | Optional, not in `install.yaml`: binds the Secret-write ClusterRole for IncidentIntegration tokens (`deploy.sh --enable-secret-write`); off by default |
| `crds.yaml` | Generated: all CRDs |
| `install.yaml` | Generated: everything above but `06-secrets-write.yaml`, in apply order, including `05-cert-manager.yaml` |

## Installing

- **With cert-manager**: apply the `install.yaml` attached to a
  [release](https://github.com/openobserve/o2-k8s-operator/releases). It sets the
  operator image to the release tag. The `install.yaml` in this directory uses
  the image in `03-deployment.yaml` (`ghcr.io/openobserve/o2-k8s-operator:latest`).
- **Without cert-manager**: run `./deploy.sh` from the repository root. It
  generates the webhook certificate and works on a temporary copy of these files.

See [Installation](../docs/guides/installation.md).

## Per-namespace Secret access

`02-rbac.yaml` binds `openobserve-operator-secrets` (`get` on Secrets)
cluster-wide. For production, replace that binding with a RoleBinding in each
namespace that holds `Config`s, the manifest equivalent of the chart's
`rbac.secretsClusterWide=false` and `rbac.secretNamespaces`:

```bash
kubectl delete clusterrolebinding openobserve-operator-secrets
```

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: openobserve-operator-secrets
  namespace: team-a            # repeat for every namespace that holds Configs
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: openobserve-operator-secrets
subjects:
- kind: ServiceAccount
  name: openobserve-operator
  namespace: o2operator        # the operator's namespace
```

Keep Secret writes off by not applying `06-secrets-write.yaml`. If
IncidentIntegrations need `tokenSecretRef`, bind
`openobserve-operator-secrets-write` the same way, with a RoleBinding in each of
those namespaces. Re-applying `02-rbac.yaml`, `install.yaml` or running
`deploy.sh` creates the ClusterRoleBinding again; delete it after each upgrade.
A `Config` in a namespace without the RoleBinding goes `Ready=False` with a
`forbidden` error. See
[Security: Production hardening](../docs/guides/security.md#production-hardening).

## Webhook certificate

The Deployment mounts the TLS Secret `openobserve-webhook-server-cert`. Every
webhook in `04-webhook.yaml` has a placeholder `caBundle` and the annotation
`cert-manager.io/inject-ca-from: o2operator/openobserve-webhook-serving-cert`:

- with cert-manager, `05-cert-manager.yaml` issues the Secret and cert-manager's
  CA injector fills `caBundle`;
- `deploy.sh` creates the Secret itself and writes `caBundle` into its copy of
  `04-webhook.yaml`.

## Regenerating

```bash
make manifests    # needs mikefarah yq v4
```

The CRD schemas must match the Go types in `api/v1`; change both together, then
run `make manifests docs` so the bundles and the resource reference follow, and
sync the chart's CRDs in openobserve-helm-chart (`scripts/sync-crds.sh`). The
release workflow builds its own `install.yaml` and `crds.yaml` with
`scripts/release-assets.sh`, which pins the image to the release.

## Configuration

`02-configmap.yaml` holds the operator's environment variables. See
[Configuration](../docs/guides/configuration.md) for every variable, its
default and the matching Helm value. The chart's ClusterRole must keep the same
rules as `02-rbac.yaml` and the webhooks of `04-webhook.yaml`; `scripts/chart-parity.sh`
fails when they differ. The chart copies the CRDs from `01-*.crd.yaml` with its
`scripts/sync-crds.sh`.
