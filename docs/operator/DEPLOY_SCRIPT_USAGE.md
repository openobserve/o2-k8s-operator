# deploy.sh

`deploy.sh` installs the operator from the numbered files in `manifests/` without
needing cert-manager: it generates a self-signed CA and webhook certificate
itself. It copies the manifests to a temporary directory and edits only that
copy, so your checkout is never modified.

Run it from the repository root, with `kubectl` pointing at the target cluster
and `openssl` installed:

```bash
git clone https://github.com/openobserve/o2-k8s-operator && cd o2-k8s-operator
./deploy.sh
```

## Options

| Option | Default | Effect |
|--------|---------|--------|
| `--image <repo>` | image in `manifests/03-deployment.yaml` (`public.ecr.aws/zinclabs/o2operator:latest`) | Sets the operator image to `<repo>:<tag>` |
| `--tag <tag>` | `latest` | Image tag; used only together with `--image` |
| `--image-pull-policy <policy>` | `Always` (from the manifest) | `Always`, `IfNotPresent` or `Never` |
| `--namespace <name>` | `o2operator` | Namespace for the operator and its resources |
| `--skip-certs` | off | Do not generate the certificate or Secret; see below |
| `--allowed-endpoints "<url>,<url>"` | the value already in the cluster, else empty | Writes `O2_ALLOWED_ENDPOINTS`: the OpenObserve URL prefixes `Config`s may use. Required on a first install; with no allowlist every `Config` is refused |
| `--allow-insecure-endpoints` | the value already in the cluster, else off | Writes `O2_ALLOW_INSECURE_ENDPOINTS=true`, allowing `http://` endpoints and `tlsVerify: false` |
| `--dry-run` | off | Runs every `kubectl apply` with `--dry-run=client`; no certificates are generated |
| `--uninstall` | off | Removes the operator; see [Uninstall](#uninstall) |
| `-h`, `--help` | | Prints usage |

## What it does

1. Applies the namespace, the CRDs, and waits for the CRDs to be established.
2. Applies RBAC and the `openobserve-operator-config` ConfigMap, with
   `O2_ALLOWED_ENDPOINTS` and `O2_ALLOW_INSECURE_ENDPOINTS` from the options
   above. Without them, the values already in the cluster are kept, so a
   re-deploy does not reset the allowlist. When the ConfigMap changes, the
   operator is restarted to pick it up.
3. Unless `--skip-certs` or `--dry-run` is given, generates a CA and a serving
   certificate (valid for 10 years) for `openobserve-webhook-service.<namespace>.svc`,
   stores it in the Secret `openobserve-webhook-server-cert`, and writes the CA
   into every `caBundle` of the webhook configuration.
4. Applies the webhook configuration and the Deployment, then waits up to 120
   seconds for the rollout.

Running it again regenerates the certificate and re-applies every manifest, so
it also serves as an upgrade: `./deploy.sh --image <repo> --tag <new-tag>`.

`--skip-certs` still applies `04-webhook.yaml`, whose `caBundle` is a
placeholder. Use it only when cert-manager manages the certificate: apply
`manifests/05-cert-manager.yaml` yourself, and cert-manager's CA injector fills
`caBundle` through the `cert-manager.io/inject-ca-from` annotation. That
annotation and `05-cert-manager.yaml` name the `o2operator` namespace, so this
combination works only in the default namespace.

## Examples

```bash
./deploy.sh --allowed-endpoints https://openobserve.example.com  # first install
./deploy.sh                                                   # re-deploy, keeps the allowlist
./deploy.sh --image ghcr.io/openobserve/o2-k8s-operator --tag vX.Y.Z
./deploy.sh --image o2operator --tag dev --image-pull-policy IfNotPresent   # locally built image
./deploy.sh --allowed-endpoints http://openobserve.openobserve.svc:5080 --allow-insecure-endpoints  # in-cluster http
./deploy.sh --namespace openobserve-operator
./deploy.sh --dry-run
./deploy.sh --uninstall
```

## Uninstall

`./deploy.sh --uninstall` (combine with `--namespace` if you used one):

1. Deletes the `ValidatingWebhookConfiguration`.
2. Scales the operator to zero replicas.
3. Clears finalizers on resources already being deleted, then deletes the
   Deployment, ConfigMap and RBAC.
4. Deletes every custom resource in all namespaces and clears any finalizers
   that remain.
5. Deletes the CRDs and the namespace.

Because the operator is stopped before the custom resources are deleted, the
alerts, pipelines, dashboards and other objects they created stay in
OpenObserve. To remove them as well, delete the custom resources first, as
described in [Installing](MANUAL_DEPLOYMENT.md#uninstalling), then run
`./deploy.sh --uninstall`.
