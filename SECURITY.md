# Security

## Reporting a vulnerability

Please report security issues privately through
[GitHub security advisories](https://github.com/openobserve/o2-k8s-operator/security/advisories/new)
rather than in a public issue.

## Verifying a release

The release workflow builds everything from the tagged commit and records GitHub
build provenance for:

- the operator image, `ghcr.io/openobserve/o2-k8s-operator:vX.Y.Z`;
- the release's `install.yaml` and `crds.yaml`.

With the [GitHub CLI](https://cli.github.com):

```shell
# Image
gh attestation verify oci://ghcr.io/openobserve/o2-k8s-operator:v2.0.0 -R openobserve/o2-k8s-operator

# Plain manifests
gh release download v2.0.2 -R openobserve/o2-k8s-operator -p install.yaml -p crds.yaml
gh attestation verify install.yaml -R openobserve/o2-k8s-operator
gh attestation verify crds.yaml -R openobserve/o2-k8s-operator
```

Each command must report that the artifact was built by
`openobserve/o2-k8s-operator`'s release workflow.

## Pinning

- **Helm**: pass `--version` (the chart's own version) and set `image.digest`
  to pin the operator image by digest. The chart is published from
  [openobserve/openobserve-helm-chart](https://github.com/openobserve/openobserve-helm-chart);
  its `appVersion` names the operator release it installs.
- **Manifests**: apply the `install.yaml` attached to a release rather than the
  one on `main`: it names the operator image by its release tag. For stronger
  pinning, replace the tag with the image digest.

## Credentials

The operator reads OpenObserve credentials only from the Kubernetes Secret a
`Config` references, in the `Config`'s own namespace, and sends them only to
endpoints in its allowlist. Use a service account with the narrowest role that
covers the resources you manage. See
[docs/guides/security.md](docs/guides/security.md) for the endpoint allowlist,
namespace grants and RBAC hardening.

## How releases are built

Releases are built by GitHub Actions from a `v*` tag, and the release workflow
refuses a tag whose commit is not on `main` or that has no CHANGELOG entry. The
jobs that publish run in the `release` environment, use actions pinned to
commits and tools pinned to exact versions, and use no shared build cache. Go
dependencies are pinned in `go.sum` and checked against the Go checksum
database.
