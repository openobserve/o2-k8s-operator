# End-to-end suite

`make e2e` (or `test/e2e/run.sh`) runs the operator against a real OpenObserve:

1. Creates or reuses the kind cluster `o2-operator-e2e`, with a private
   kubeconfig, so it never touches your current context.
2. Builds the operator image and loads it into the cluster.
3. Runs OpenObserve in the cluster (`openobserve.yaml`) and seeds the streams
   and users the examples reference.
4. Installs the operator with `deploy.sh`, creates the `openobserve-account`
   Config, and applies the examples in dependency order (all but `configs/`
   and `prometheusrules/`). `function-test-failure-example.yaml` must be
   rejected.
5. `checks.sh` confirms every resource exists in OpenObserve; `updates.sh`
   confirms edits and folder changes keep IDs and that renames are refused;
   `cli.sh` smoke-tests the `o2` CLI using only `OPENOBSERVE_*` variables.
6. Deletes every resource and confirms OpenObserve is clean.

| Variable | Default | Meaning |
|----------|---------|---------|
| `KIND_CLUSTER` | `o2-operator-e2e` | Cluster to use or create |
| `OPENOBSERVE_IMAGE` | `public.ecr.aws/zinclabs/openobserve:latest` | Server image |
| `LOCAL_PORT` | `15080` | Local port for the OpenObserve port-forward |
| `KEEP` | `0` | `1` leaves the resources in place for inspection |

The test server runs with `ZO_SKIP_SSRF_CHECKS=true`, because the examples
point at `example.com` hosts, and with SMTP enabled so email destinations can
be created. Nothing is sent.
