# OpenObserve Kubernetes Operator and o2 CLI

[![CI](https://github.com/openobserve/o2-k8s-operator/actions/workflows/ci.yml/badge.svg)](https://github.com/openobserve/o2-k8s-operator/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

Manage [OpenObserve](https://openobserve.ai) configuration as code:

- **The operator** reconciles Kubernetes custom resources into OpenObserve alerts,
  alert templates, destinations, functions, pipelines and dashboards, and turns
  Prometheus Operator `PrometheusRule` objects into OpenObserve alerts. Use it for
  GitOps with Argo CD or Flux.
- **The `o2` CLI** creates, lists, updates and deletes the same objects from a
  terminal or a CI job, using the same YAML files.

The operator manages configuration only; it does not install OpenObserve. Both
work with the open-source edition, OpenObserve Enterprise and OpenObserve Cloud.

## Requirements

| Tool        | Version |
|-------------|---------|
| Kubernetes  | >= 1.28 |
| OpenObserve | >= 0.14 |
| Go          | >= 1.26 (development only) |

## Install the operator

With [cert-manager](https://cert-manager.io) in the cluster, apply the bundle
attached to a release. It names the operator image by its release tag:

```bash
kubectl apply -f https://github.com/openobserve/o2-k8s-operator/releases/latest/download/install.yaml
```

Then tell the operator which OpenObserve URLs `Config`s may use. Until
`O2_ALLOWED_ENDPOINTS` is set, every `Config` is refused and no credentials
are read or sent:

```bash
kubectl -n o2operator patch configmap openobserve-operator-config --type merge \
  -p '{"data":{"O2_ALLOWED_ENDPOINTS":"https://openobserve.example.com"}}'
kubectl -n o2operator rollout restart deployment/openobserve-operator
```

Re-applying `install.yaml` (for example on upgrade) resets the ConfigMap, so
run the patch again afterwards.

Without cert-manager, `deploy.sh` creates the webhook certificate itself and
writes the allowlist for you:

```bash
git clone https://github.com/openobserve/o2-k8s-operator && cd o2-k8s-operator
./deploy.sh --allowed-endpoints https://openobserve.example.com   # plus --image <repo> --tag <tag>
```

Write access to `Config` objects is privileged: a `Config` decides where the
credentials Secret in its namespace is sent. Grant it only to the people who
may use those credentials.

Images are published to `ghcr.io/openobserve/o2-k8s-operator` and
`public.ecr.aws/zinclabs/o2operator` for `linux/amd64` and `linux/arm64`.
See [docs/operator](docs/operator/README.md) for production settings,
concurrency and rate limits, and troubleshooting.

## Quick start

Store credentials in a Secret and point a `Config` at your OpenObserve. A
service account token goes under the `token` key, a user password under `password`:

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

Then declare what OpenObserve should contain:

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: high-error-rate
  namespace: o2operator
spec:
  configRef:
    name: openobserve-account
  name: high-error-rate
  streamName: app_logs
  streamType: logs
  isRealTime: false
  enabled: true
  queryCondition:
    type: sql
    sql: SELECT count(*) AS total FROM "app_logs" WHERE level = 'error'
  triggerCondition:
    period: 15
    operator: ">="
    threshold: 100
    frequency: 5
    frequencyType: minutes
    silence: 60
  destinations:
    - slack-alerts
```

```bash
kubectl apply -f alert.yaml
kubectl -n o2operator get alerts
```

The [examples](examples/) cover every resource kind.

## Resources

| Kind | OpenObserve object |
|------|--------------------|
| `Config` | Connection and credentials for one OpenObserve organization |
| `Alert` | Real-time and scheduled alerts (SQL, PromQL, custom conditions) |
| `AlertTemplate` | Notification templates |
| `Destination` | Alert destinations (HTTP, email, SNS) and pipeline destinations |
| `Function` | VRL functions |
| `Pipeline` | Real-time and scheduled pipelines |
| `Dashboard` | Dashboards, placed in a folder |
| `PrometheusRuleBinding` | Syncs `PrometheusRule` objects into OpenObserve alerts |

An admission webhook validates each resource against the live server before it
is stored. Each resource reports a `Ready` condition carrying the server's
error when a sync fails.

## The o2 CLI

```bash
curl -fsSL https://raw.githubusercontent.com/openobserve/o2-k8s-operator/main/install.sh | sh
# or
brew install --cask openobserve/tap/o2
```

Configure a profile interactively, or use environment variables, which take
precedence over the profile:

```bash
o2 configure                      # writes ~/.o2/config.yaml

export OPENOBSERVE_ENDPOINT="https://openobserve.example.com"
export OPENOBSERVE_USERNAME="ci-bot@example.com"
export OPENOBSERVE_PASSWORD="<password or service account token>"
export OPENOBSERVE_ORG_ID="default"

o2 alert list
o2 alert create -f examples/alerts/scheduled-sql-logs-alert.yaml
o2 dashboard list
```

See [docs/cli](docs/cli/README.md) for every command.

## Development

```bash
make build      # bin/manager and bin/o2
make test       # unit tests
make lint       # golangci-lint v2
make manifests  # regenerate manifests/crds.yaml and manifests/install.yaml
make e2e        # kind + OpenObserve + operator, applies every example
```

`make e2e` creates or reuses a kind cluster named `o2-operator-e2e` and uses its own
kubeconfig, so it never touches your current context. See
[CONTRIBUTING.md](CONTRIBUTING.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
