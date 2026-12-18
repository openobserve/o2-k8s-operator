# Local development

See [CONTRIBUTING.md](../../CONTRIBUTING.md) for the repository layout and the
checks to run before opening a pull request.

## Requirements

- Go 1.26 or later
- `kubectl`
- For `make e2e`: Docker and [kind](https://kind.sigs.k8s.io)
- For `make manifests`: [mikefarah yq](https://github.com/mikefarah/yq) v4
- For `make lint`: golangci-lint v2

## Build and test

```bash
make build      # bin/manager (operator) and bin/o2 (CLI)
make test       # unit tests
make lint
make fmt
make manifests  # regenerate manifests/crds.yaml and manifests/install.yaml
make docker-build IMG=o2operator:dev
```

## Running the operator outside the cluster

`make run` runs the operator against your current kubeconfig context with
webhooks disabled (`go run ./cmd/operator --enable-webhooks=false`). Install the
CRDs first:

```bash
kubectl apply -f manifests/crds.yaml
make run
```

Then create a Secret and `Config` (see [examples/configs](../../examples/configs/))
and apply resources from [examples](../../examples/). The operator reads the same
environment variables as in the cluster, for example:

```bash
O2OPERATOR_LOG_LEVEL=debug2 make run
```

Without webhooks, nothing validates resources before they are stored; errors
show up in the resource's `Ready` condition and in the operator's output
instead. Do not run `make run` against a cluster where the operator is already
deployed: both would reconcile the same resources.

## End-to-end suite

```bash
make e2e
```

`make e2e` runs `test/e2e/run.sh`, which:

1. Creates a kind cluster named `o2-operator-e2e`, or reuses it. It writes that
   cluster's kubeconfig to a temporary file and uses only that, so it never
   touches your current context.
2. Builds the operator image and loads it into kind.
3. Deploys OpenObserve (`public.ecr.aws/zinclabs/openobserve:latest`) and seeds
   the streams and users the examples refer to.
4. Installs the operator with `deploy.sh`, and creates the `Config`
   `openobserve-account` in namespace `o2operator`.
5. Applies the examples for alert templates, destinations, functions, alerts,
   pipelines and dashboards, waits for each to be Ready, and checks the result
   through the OpenObserve API. `functions/function-test-failure-example.yaml`
   must be rejected.
6. Checks that updates keep OpenObserve IDs, and runs the `o2` CLI checks.
7. Deletes everything and checks that OpenObserve is clean.

| Variable | Default | Effect |
|----------|---------|--------|
| `KIND_CLUSTER` | `o2-operator-e2e` | kind cluster to create or reuse |
| `OPENOBSERVE_IMAGE` | `public.ecr.aws/zinclabs/openobserve:latest` | OpenObserve server image |
| `LOCAL_PORT` | `15080` | Local port for the OpenObserve port-forward |
| `KEEP=1` | unset | Skip the final deletion and leave the resources in place |

The cluster is left running after the suite. To use it:

```bash
kind get kubeconfig --name o2-operator-e2e > /tmp/o2-e2e.kubeconfig
KUBECONFIG=/tmp/o2-e2e.kubeconfig kubectl -n o2operator get alerts.openobserve.ai
kind delete cluster --name o2-operator-e2e   # when done
```

## Changing a CRD

CRD schemas live in `manifests/01-*.crd.yaml` and must agree with the Go types
in `api/v1`. Change both, then run `make manifests` and commit the regenerated
`crds.yaml` and `install.yaml`.
