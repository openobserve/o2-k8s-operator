# Changelog

All notable changes to this project will be documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.0.0] - UNRELEASED

The operator and the `o2` CLI are open source under the Apache License 2.0, and
both now work with the open-source edition of OpenObserve as well as
Enterprise and Cloud.

### Security

- **A resource can use only a `Config` in its own namespace** unless the
  `Config` lists the namespace in the new `spec.allowedNamespaces` (`"*"` for
  all). Ungranted references are rejected by the webhook and reported as
  `ConfigNotPermitted` by the controllers, which then make no OpenObserve call.
- **`http://` endpoints and `tlsVerify: false` are refused** unless the
  operator runs with `O2_ALLOW_INSECURE_ENDPOINTS=true`. The new
  `spec.caBundleSecretRef` on `Config` trusts a private CA.
- **`O2_ALLOWED_ENDPOINTS` is required.** `Config` endpoints must match an
  admin-approved URL prefix; while the allowlist is empty (the shipped default)
  every `Config` is refused and no credentials are read or sent.
  `O2_ALLOW_ANY_ENDPOINT=true` is the explicit opt-out. `deploy.sh` takes
  `--allowed-endpoints` and `--allow-insecure-endpoints`.
- **Redirects are not followed.** A 3xx from OpenObserve fails the request
  instead of forwarding credentials to another location (operator and CLI).
- **`PrometheusRuleBinding`s read rules only from their own namespace** unless
  the namespace is listed in `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS`.
- Secret `get` is its own ClusterRole, `openobserve-operator-secrets`, which can
  be bound per namespace instead of cluster-wide.
- **The `Config` webhook no longer contacts the endpoint** with the Secret's
  credentials; the controller's connection test sets the `Ready` condition.
- **Least-privilege RBAC.** The ClusterRole no longer grants write access to
  pods, deployments, Secrets, namespaces, webhook configurations, CSRs or
  ingresses; Secrets are `get` only and are no longer cached cluster-wide.
- Response bodies are capped at `O2_MAX_RESPONSE_BYTES` (default 64 MiB).

### Migration notes

- **Set the endpoint allowlist after upgrading.** Existing installs have no
  `O2_ALLOWED_ENDPOINTS`, so every `Config` goes `Ready=False` with reason
  `EndpointRefused` and nothing syncs until you set it in the
  `openobserve-operator-config` ConfigMap and restart the operator (or pass
  `--allowed-endpoints` to `deploy.sh`). Re-applying `install.yaml` resets the
  ConfigMap; set it again after each upgrade.
- **Cross-namespace `PrometheusRuleBinding`s** (`namespaceSelector: {}` or a
  selector matching other namespaces) stop syncing with
  `CrossNamespaceNotAllowed` until their namespace is listed in
  `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS`. Alerts they already created are kept.

- **Configs referenced from other namespaces:** add those namespaces to the
  `Config`'s `spec.allowedNamespaces` before upgrading, or the resources stop
  syncing with `ConfigNotPermitted`. A synced resource whose grant is missing
  keeps its finalizer on deletion until the grant is restored.
- **`http://` endpoints or `tlsVerify: false`:** switch to `https://` (with
  `caBundleSecretRef` for a private CA), or set
  `O2_ALLOW_INSECURE_ENDPOINTS: "true"` in the `openobserve-operator-config`
  ConfigMap and restart the operator. Otherwise the `Config` goes `Ready=False`
  with reason `EndpointRefused`.
- If you manage the operator's RBAC yourself, compare it with
  `manifests/02-rbac.yaml`; the operator needs nothing beyond it.

### Changed

- **Source, releases and issues move to `openobserve/o2-k8s-operator`.** The
  Go module is `github.com/openobserve/o2-k8s-operator`. CLI releases up to
  v1.4.0 stay at `openobserve/o2-cli`.
- **CLI archives are named `o2_<os>_<arch>.tar.gz`** (`.zip` on Windows), with
  `checksums.txt`; `install.sh` verifies the checksum before installing. The
  Homebrew package is a cask: `brew install --cask openobserve/tap/o2`.
- **The release `install.yaml` needs cert-manager** for the webhook
  certificate and names the operator image by its release tag. `deploy.sh`
  still installs without cert-manager, and no longer rewrites the manifests in
  your checkout.
- The operator image is also published to `ghcr.io/openobserve/o2-k8s-operator`,
  is built on distroless, and carries build provenance.
- The deployment no longer requests the `system-cluster-critical` priority
  class, and its zone spread no longer leaves pods Pending on clusters without
  zone labels.
- Built with Go 1.26, Kubernetes client libraries 0.37 and controller-runtime 0.25.

### Added

- **`o2 status`** shows the endpoint, organization, server edition and version,
  and whether the credentials work.
- **The CLI reads `OPENOBSERVE_ENDPOINT`, `OPENOBSERVE_USERNAME`,
  `OPENOBSERVE_PASSWORD` and `OPENOBSERVE_ORG_ID`**, the same variables as the
  Terraform provider, plus `O2_PROFILE`, and needs no config file when they
  are set. Flags win over variables, and variables over the profile. When the
  endpoint comes from a flag or variable and differs from the profile's, the
  profile's credentials are not sent to it, and its certificate is verified
  even if the profile sets `tls_verify: false`; `OPENOBSERVE_TLS_VERIFY=false`
  turns verification off explicitly.
- `o2 configure set`, `o2 pipeline pause|resume`, `o2 dashboard get` and
  `o2 function test` work; they used to report success without doing anything.
- `scheduled` alerts and pipelines accept `frequencyType: cron` with a cron
  expression.
- SNS alert destinations (`sns_topic_arn`, `aws_region`).
- Requests refused by OpenObserve's rate limiter (HTTP 429 `rate_limit_exceeded`)
  are retried with backoff, honouring `Retry-After` and never past the
  caller's deadline.
- `make e2e`: kind, OpenObserve, the operator and every example, checked
  against the OpenObserve API, followed by a CLI smoke test.

### Fixed

- **Editing a `Dashboard` no longer deletes it and creates a new one.** The
  dashboard keeps its ID, links and history; a `folderName` change moves it.
- **Changing an `Alert`'s folder moves it** instead of deleting and
  recreating it. If the alert's current folder cannot be read, the sync fails
  and is retried rather than reporting the alert in a folder it was never
  moved to. Updates find the alert by its ID rather than by name across the
  organization, so a same-named alert elsewhere is never touched.
- **Deleting a `Dashboard` or `Pipeline` removes only the object it created.**
  It used to delete every dashboard in the folder with the same title, and the
  first pipeline with the same name, including ones the operator never made.
- An upgraded operator never moves or deletes an alert or dashboard because an
  organization name now resolves differently; objects move between
  organizations only when `spec.org` changes.
- `O2_RATE_LIMIT_RPS` and `O2_RATE_LIMIT_BURST` limit the operator's total
  request rate per OpenObserve endpoint; they used to apply per reconcile.
- A custom alert's `groupBy` can be cleared.
- **Alert updates keep settings made in the UI** that the resource does not
  set, such as runbook URL, priority, tags and recovery settings.
- Alert destination updates keep the server's `output_format`,
  `destination_type_name` and `metadata` when the resource does not set them.
- `rowTemplateType: json` and `frequencyType: hours|days` were rejected by
  current servers. They are now sent as `Json` and as minutes, with a warning
  from the webhook; use `Json` and `minutes` or `cron`.
- Custom alert `conditions` are sent as written (v1 `and`/`or` trees or v2
  `version: 2`); the operator no longer rewrites them into a shape the server
  rejects.
- PromQL alerts send `queryCondition.promqlCondition`; the trigger threshold
  is the number of matching series, as OpenObserve defines it.
- VRL on custom alerts is base64-encoded as the server expects.
- Function tests state the language, so the server no longer mistakes VRL for
  JavaScript.
- Pipeline destinations with an object `output_format` (Elasticsearch bulk,
  string separated) no longer break pipeline validation.
- `spec.name` on `Pipeline`, `Function`, `AlertTemplate` and `Destination`
  cannot be changed: renaming used to leave the old object behind in
  OpenObserve.
- Organizations are matched by name, then identifier; two organizations with
  the same name are an error instead of a guess.
- **CLI:** errors print once, on stderr, without the usage text; informational
  messages go to stderr so `-o json|yaml` output can be piped; read, update and
  delete commands never create folders; folders are found by ID, then name;
  `o2 alert update` never deletes an alert in another organization; folder
  updates keep the field you did not pass; `org get --summary` and
  `org create` print real values; pipeline names match case-insensitively.
- **CLI:** `~/.o2/config.yaml` is written with mode 0600, passwords and tokens
  are read without echo, and `configure get` masks them.

### Removed

- The edition check. The operator and the CLI used to refuse the open-source
  edition; both work with it now, and a feature the server does not support
  is reported as needing Enterprise.
- `o2 function delete --force`, which the server ignored. A refused delete now
  lists the pipelines that use the function.
- `spec.deduplication` on `Alert` is deprecated: OpenObserve ignores it, and
  the webhook warns.
