# Security

## Reporting a vulnerability

Please report security issues privately through
[GitHub security advisories](https://github.com/openobserve/o2-k8s-operator/security/advisories/new)
rather than in a public issue.

## Verifying a release

The release workflow builds everything from the tagged commit and records GitHub
build provenance for:

- the operator image, `ghcr.io/openobserve/o2-k8s-operator:vX.Y.Z`;
- the Helm chart, `oci://ghcr.io/openobserve/charts/o2-k8s-operator`, version
  `X.Y.Z`;
- the release's `install.yaml` and `crds.yaml`.

With the [GitHub CLI](https://cli.github.com):

```shell
# Image
gh attestation verify oci://ghcr.io/openobserve/o2-k8s-operator:v2.0.0 -R openobserve/o2-k8s-operator

# Helm chart, as stored in the registry
gh attestation verify oci://ghcr.io/openobserve/charts/o2-k8s-operator:2.0.0 -R openobserve/o2-k8s-operator

# Helm chart, as a downloaded archive
helm pull oci://ghcr.io/openobserve/charts/o2-k8s-operator --version 2.0.0
gh attestation verify o2-k8s-operator-2.0.0.tgz -R openobserve/o2-k8s-operator

# Plain manifests
gh release download v2.0.0 -R openobserve/o2-k8s-operator -p install.yaml -p crds.yaml
gh attestation verify install.yaml -R openobserve/o2-k8s-operator
gh attestation verify crds.yaml -R openobserve/o2-k8s-operator
```

Each command must report that the artifact was built by
`openobserve/o2-k8s-operator`'s release workflow.

## Pinning

- **Helm**: always pass `--version`. `helm pull` and `helm install` print the
  chart's digest; install by digest
  (`oci://ghcr.io/openobserve/charts/o2-k8s-operator@sha256:...`) for the
  strongest pin. The chart names the operator image by its release tag; set
  `image.digest` to pin the image by digest as well.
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
