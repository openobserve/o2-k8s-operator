# End-to-end suite

`make e2e` (or `test/e2e/run.sh`) runs the operator against a real OpenObserve:

1. Creates or reuses the kind cluster `o2-operator-e2e`, with a private
   kubeconfig, so it never touches your current context.
2. Builds the operator image and loads it into the cluster.
3. Runs OpenObserve in the cluster (`openobserve.yaml`) and seeds the streams
   and users the examples reference.
4. Installs the operator into namespace `o2operator`, with the Helm chart
   (`INSTALL_METHOD=helm`, the default) or with `deploy.sh`
   (`INSTALL_METHOD=manifests`), allowing only the in-cluster OpenObserve URL.
   In Helm mode it then runs `helm upgrade --reuse-values` and checks the
   webhook's `caBundle` is unchanged and equals the certificate Secret's CA.
5. Creates the `openobserve-account` Config and applies the examples in
   dependency order (all but `configs/` and `prometheusrules/`).
   `function-test-failure-example.yaml` must be rejected.
6. Checks the operator logged no RBAC errors, `checks.sh` confirms every
   resource exists in OpenObserve, and `updates.sh` confirms edits and folder
   changes keep IDs and that renames are refused.
7. Deletes every resource and confirms OpenObserve is clean. In Helm mode it
   then runs `helm uninstall` and checks the eight CRDs are kept
   (`helm.sh/resource-policy: keep`) and no cluster-scoped object of the
   release remains.

| Variable | Default | Meaning |
|----------|---------|---------|
| `INSTALL_METHOD` | `helm` | `helm` (charts/o2-k8s-operator) or `manifests` (deploy.sh) |
| `KIND_CLUSTER` | `o2-operator-e2e` | Cluster to use or create |
| `OPENOBSERVE_IMAGE` | `public.ecr.aws/zinclabs/openobserve:latest` | Server image |
| `LOCAL_PORT` | `15080` | Local port for the OpenObserve port-forward |
| `KEEP` | `0` | `1` leaves the resources (and the Helm release) in place for inspection |

Run each method on a fresh cluster: the two installs name their objects
differently, so the suite refuses to install over the other one.

```bash
INSTALL_METHOD=helm make e2e
kind delete cluster --name o2-operator-e2e
INSTALL_METHOD=manifests make e2e
kind delete cluster --name o2-operator-e2e
```

The test server runs with `ZO_SKIP_SSRF_CHECKS=true`, because the examples
point at `example.com` hosts, and with SMTP enabled so email destinations can
be created. Nothing is sent.
