# Contributing

Thanks for helping. Bug reports and feature requests go in
[GitHub issues](https://github.com/openobserve/o2-k8s-operator/issues);
security problems go through a private
[security advisory](https://github.com/openobserve/o2-k8s-operator/security/advisories/new).
The `o2` CLI lives in [openobserve/o2-cli](https://github.com/openobserve/o2-cli)
and imports `api/v1`, `pkg/openobserve` and `pkg/promrule` from this module, so
keep their exported APIs stable.

## Layout

| Path | What |
|------|------|
| `api/v1` | CRD Go types |
| `cmd/operator` | Entry point |
| `internal/controller` | Reconcilers, one per kind |
| `internal/webhook` | Validating admission webhooks |
| `internal/configref` | Reads a `Config`'s Secrets |
| `internal/tools/crddocs` | `make docs`: renders `templates/` into `docs/` with field tables from the CRDs |
| `pkg/openobserve` | OpenObserve HTTP client, shared with the CLI |
| `pkg/promrule` | `PrometheusRule` to OpenObserve alert translation |
| `manifests/` | Install manifests; the numbered files are the source of every CRD |
| `templates/` | Doc templates: `index.md.tmpl`, `guides/`, `resources/` |
| `docs/` | Generated documentation; do not edit |
| `examples/` | One example per resource kind and variant; the e2e suite applies all except `configs/` and `prometheusrules/` |
| `skills/openobserve-k8s-operator` | Claude skill for writing these resources |
| `test/e2e` | kind + OpenObserve end-to-end suite |

The Helm chart is not here: it is `charts/o2-k8s-operator` in
[openobserve/openobserve-helm-chart](https://github.com/openobserve/openobserve-helm-chart).
Clone that repository next to this one (`../openobserve-helm-chart`) for
`make chart-parity` and the Helm mode of `make e2e`.

## Requirements

- Go 1.26 or later, `kubectl`
- [mikefarah yq](https://github.com/mikefarah/yq) v4 for `make manifests`
- golangci-lint v2 for `make lint`
- Helm 3.8+ and a checkout of openobserve-helm-chart for `make chart-parity` and the Helm e2e
- Docker and [kind](https://kind.sigs.k8s.io) for `make e2e`

## Before opening a pull request

```bash
make fmt lint test
make manifests docs   # then commit any change they make
make chart-parity     # if you changed manifests/ (RBAC, webhooks, ConfigMap)
make e2e              # if you changed controllers, webhooks, the client, manifests or examples
```

CI runs the same checks: build, vet, race tests, lint, generated-file drift for
`make manifests` and `make docs`, chart parity against the chart repository's
`main`, an image build, and the e2e suite with both `INSTALL_METHOD=helm` and
`INSTALL_METHOD=manifests`.
A pull request that changes only `docs/`, `templates/`, `skills/`, Markdown files,
`LICENSE`, `NOTICE` or `.github/dependabot.yml` runs only the docs check; pushes to
`main` run everything.

- CRD schemas live in `manifests/01-*.crd.yaml` and must agree with the Go types
  in `api/v1`. Change both, then run `make manifests docs`: that regenerates the
  bundles and the resource reference. The e2e Helm mode installs the chart with
  these CRDs; after the release, sync them into the chart repository with its
  `scripts/sync-crds.sh <tag>`.
- Documentation is written in `templates/`, not `docs/`. Resource pages take a
  hand-written introduction and `{{ example "path" }}` includes; the field
  tables come from the CRD schemas.
- A change to `manifests/02-rbac.yaml`, `04-webhook.yaml` or the keys of
  `02-configmap.yaml` needs the same change in the chart, in a pull request to
  openobserve-helm-chart. `scripts/chart-parity.sh` fails until it is there;
  run it with `CHART_DIR` pointing at your chart branch.
- New behaviour needs a test. The client and webhooks are tested against
  `httptest` servers that assert the exact request OpenObserve receives.
- Add a line under `## [Unreleased]` in `CHANGELOG.md` for anything a user would notice.
- Use [Conventional Commits](https://www.conventionalcommits.org) for pull request
  titles (`feat:`, `fix:`, `docs:`, `chore:`).

## Running the operator outside the cluster

`make run` runs the operator against your current kubeconfig context with
webhooks disabled. Install the CRDs first:

```bash
kubectl apply -f manifests/crds.yaml
O2_ALLOWED_ENDPOINTS=https://openobserve.example.com O2OPERATOR_LOG_LEVEL=debug2 make run
```

Without webhooks nothing validates resources before they are stored; errors
show up in each resource's `Ready` condition and in the operator's output. Do
not run `make run` against a cluster where the operator is already deployed:
both would reconcile the same resources.

## End-to-end suite

`make e2e` runs `test/e2e/run.sh`: a kind cluster `o2-operator-e2e` with a
private kubeconfig, OpenObserve, the operator installed with the chart
(`INSTALL_METHOD=helm`, the default) or `deploy.sh`
(`INSTALL_METHOD=manifests`), every example, server-side checks, update checks,
deletion, and in Helm mode `helm uninstall` with the CRDs kept. See
[test/e2e/README.md](test/e2e/README.md). The cluster is left running;
`kind delete cluster --name o2-operator-e2e` removes it.

`make e2e-remote` runs the same operator against a real Enterprise or Cloud
server from `O2_E2E_ENDPOINT`, `O2_E2E_ORG`, `O2_E2E_USERNAME` and
`O2_E2E_PASSWORD`. It creates only objects named `o2e2e_<time>_<random>`,
removes them, and fails unless everything else on the server is unchanged; see
the remote section of the e2e README.

## Releasing

1. Move the `## [Unreleased]` entries under a new `## [x.y.z] - YYYY-MM-DD`
   heading and add its link at the foot of `CHANGELOG.md`.
   `scripts/release-notes.sh vX.Y.Z` prints the exact release notes.
2. Merge to `main`, then tag: `git tag vX.Y.Z && git push origin vX.Y.Z`.

The release workflow refuses a tag that is not on `main` or has no CHANGELOG
entry. It pushes the operator image, attests it, and attaches `install.yaml`
and `crds.yaml` pinned to the new image (also attested) to the GitHub release.

3. Release the chart from openobserve-helm-chart: set `appVersion` to the new
   tag, run `charts/o2-k8s-operator/scripts/sync-crds.sh vX.Y.Z`, bump the chart
   `version`, and add an UPGRADING.md entry if the upgrade needs a manual step
   (see that chart's README, "Maintaining the chart"). Merging it publishes the
   chart to `https://charts.openobserve.ai`.
