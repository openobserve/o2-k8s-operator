# Contributing

Thanks for helping. Bug reports and feature requests go in
[GitHub issues](https://github.com/openobserve/o2-k8s-operator/issues);
security problems go through a private
[security advisory](https://github.com/openobserve/o2-k8s-operator/security/advisories/new).

## Layout

| Path | What |
|------|------|
| `api/v1` | CRD Go types |
| `controllers/` | Reconcilers, one per kind |
| `webhooks/` | Validating admission webhooks |
| `pkg/openobserve` | OpenObserve HTTP client, shared by the operator and the CLI |
| `pkg/promrule` | `PrometheusRule` to OpenObserve alert translation |
| `cmd/operator`, `cmd/cli` | Entry points |
| `internal/cli` | `o2` commands |
| `manifests/` | Install manifests; `crds.yaml` and `install.yaml` are generated |
| `examples/` | One example per resource kind and variant; the e2e suite applies all except `configs/` and `prometheusrules/` |
| `test/e2e` | kind + OpenObserve end-to-end suite |

## Before opening a pull request

```bash
make fmt lint test
make manifests    # if you changed anything under manifests/
make e2e          # if you changed controllers, webhooks, the client, or examples
```

CI runs the same checks, plus a GoReleaser snapshot and an image build.

- CRD schemas live in `manifests/01-*.crd.yaml` and must agree with the Go types
  in `api/v1`. Change both, then run `make manifests`.
- New behaviour needs a test. The client and webhooks are tested against
  `httptest` servers that assert the exact request OpenObserve receives.
- Add a line under `## [Unreleased]` in `CHANGELOG.md` for anything a user would notice.
- Use [Conventional Commits](https://www.conventionalcommits.org) for pull request titles
  (`feat:`, `fix:`, `docs:`, `chore:`).

## Releasing

1. Move the `## [Unreleased]` entries under a new `## [x.y.z] - YYYY-MM-DD` heading
   and add its link at the foot of `CHANGELOG.md`.
2. Merge to `main`, then tag: `git tag vX.Y.Z && git push origin vX.Y.Z`.

The release workflow refuses a tag that is not on `main` or has no CHANGELOG
entry. It pushes the operator image, builds the CLI with GoReleaser, and
attaches `install.yaml` and `crds.yaml` pinned to the new image.
