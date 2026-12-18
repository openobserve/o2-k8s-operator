# Security

## Reporting a vulnerability

Please report security issues privately through
[GitHub security advisories](https://github.com/openobserve/o2-k8s-operator/security/advisories/new)
rather than in a public issue.

## Verifying a release

Each release publishes `checksums.txt` with the SHA-256 of every CLI archive,
and GitHub build provenance for the archives and the operator image, made by
the release workflow from the tagged commit.

```shell
gh release download v2.0.0 -R openobserve/o2-k8s-operator -p 'o2_linux_amd64.tar.gz' -p checksums.txt
sha256sum --ignore-missing -c checksums.txt
gh attestation verify o2_linux_amd64.tar.gz -R openobserve/o2-k8s-operator
gh attestation verify oci://ghcr.io/openobserve/o2-k8s-operator:v2.0.0 -R openobserve/o2-k8s-operator
```

`install.sh` checks the archive against `checksums.txt` before installing.

## Pinning

Apply the `install.yaml` attached to a release rather than the one on `main`:
it names the operator image by its release tag. For stronger pinning, replace
the tag with the image digest shown on the release page.

## Credentials

The operator reads OpenObserve credentials only from the Kubernetes Secret a
`Config` references, and the CLI from `~/.o2/config.yaml` (created with mode
0600) or the `OPENOBSERVE_*` environment variables. Use a service account with
the narrowest role that covers the resources you manage.

## How releases are built

Releases are built by GitHub Actions from a `v*` tag, and the release job
refuses a tag whose commit is not on `main` or that has no CHANGELOG entry.
Actions are pinned to commits and GoReleaser to an exact version. Go
dependencies are pinned in `go.sum` and checked against the Go checksum
database.
