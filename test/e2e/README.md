# End-to-end suite

`make e2e` (or `test/e2e/run.sh`) runs the operator against a real OpenObserve:

1. Creates or reuses the kind cluster `o2-operator-e2e`, with a private
   kubeconfig, so it never touches your current context.
2. Builds the operator image and loads it into the cluster.
3. Runs OpenObserve in the cluster (`openobserve.yaml`) and seeds the streams
   and users the examples reference.
4. Installs the operator into namespace `o2operator`, with the Helm chart
   from [openobserve-helm-chart](https://github.com/openobserve/openobserve-helm-chart)
   (`INSTALL_METHOD=helm`, the default) or with `deploy.sh`
   (`INSTALL_METHOD=manifests`), allowing only the in-cluster OpenObserve URL.
   In Helm mode it then runs `helm upgrade --reuse-values` and checks the
   webhook's `caBundle` is unchanged and equals the certificate Secret's CA.
5. Creates the `openobserve-account` Config and applies the examples in
   dependency order (all but `configs/` and `prometheusrules/`).
   `function-test-failure-example.yaml` must be rejected.
6. Checks the operator logged no RBAC errors, `checks.sh` confirms every
   resource exists in OpenObserve (folders included), and `updates.sh` confirms
   edits and folder changes keep IDs, that renames are refused, and that a
   Destination header holding `REDACTED_BY_O2_EXPORT` is refused and leaves the
   server unchanged.
   `settings.sh` reads each optional alert setting, template kind and folder
   icon back from the server, checks a setting the server dropped is reported as
   `FieldsDropped` (with a Warning event) while the alert stays Ready, sets
   values through the API (as the UI would) and checks an operator update keeps
   the ones the spec leaves unset, checks a `Folder` that still holds alerts is
   not deleted (`FolderNotEmpty`), checks the `Stream` examples (one created and
   configured, one adopted), that an existing stream is refused without
   `adopt` (`StreamExists`) and left unchanged, that a stream update writes only
   the differences, and that `Retain` keeps and `Delete` deletes the stream;
   checks the `SavedView` example, its rename in place and the `SavedViewExists`
   refusal; and changes a template and a stream's retention in OpenObserve and
   waits for the resync to undo both (the suite runs the operator with
   `RESYNC_INTERVAL_SECONDS=60`).
   `objectives.sh` checks the `CompositeAlert` example (expression over the
   children's IDs, `Validated`, an edit and rename that keep the ID, the
   webhook refusing an unknown key, `CompositeAlertExists`, and a child being
   deleted only after the composite), every `SLO` indicator on the server, the
   SLO alert's `sloRef` resolving to the SLO's ID, an SLO update that keeps the
   ID and the definition generation, `SLOExists`, and the SLO's deletion taking
   its SLO alert with it; and the `Synthetic` example (credentials from its
   Secret, update keeping the ID, immutable type, `SyntheticExists`). The
   synthetics example needs the location `aws-us-east-1`, which the suite
   registers on the local server as root; on a server without synthetics the
   synthetic checks are reported as SKIP.
   `enterprise.sh` covers the Enterprise kinds against a second server in the
   cluster, `openobserve-enterprise.yaml` (`ENTERPRISE_IMAGE`, with
   `O2_INCIDENTS_ENABLED=true`) and its `openobserve-enterprise` Config: one
   object of each kind against the open source Config must report
   `EnterpriseRequired` and write nothing; the `AnomalyAlert`, `Downtime`,
   `RegexPattern`/`StreamPatternAssociation`, `OncallTeam`/`OncallOwnershipRule`
   and `IncidentIntegration` examples reach the server in the shape their spec
   gives (disabled where they can be), updates keep IDs, a downtime's
   `alertRefs` resolve to the alert's ID and the downtime is cancelled and
   deleted with its resource, a pattern in use waits (`PatternInUse`), an
   on-call member is read from a Secret, the incident token and events path go
   to a Secret the resource owns (never its status) and `rotateToken` replaces
   them (Secret writes are opt-in: before enabling them with
   `rbac.secretsWrite=true` or `manifests/06-secrets-write.yaml`, an
   IncidentIntegration must report `SecretWriteForbidden` and create nothing on
   the server), a Secret the operator did not create is refused (`SecretNotOwned`),
   every kind's `...Exists` refusal, and deleting every Enterprise resource
   leaves the server clean.
7. Deletes every resource and confirms OpenObserve is clean. In Helm mode it
   then runs `helm uninstall` and checks every openobserve.ai CRD is kept
   (`helm.sh/resource-policy: keep`) and no cluster-scoped object of the
   release remains.

| Variable | Default | Meaning |
|----------|---------|---------|
| `INSTALL_METHOD` | `helm` | `helm` (the Helm chart) or `manifests` (deploy.sh) |
| `CHART_DIR` | `../openobserve-helm-chart/charts/o2-k8s-operator` | Chart directory in a checkout of github.com/openobserve/openobserve-helm-chart |
| `KIND_CLUSTER` | `o2-operator-e2e` | Cluster to use or create |
| `OPENOBSERVE_IMAGE` | `public.ecr.aws/zinclabs/openobserve:latest` | Server image |
| `ENTERPRISE_IMAGE` | `public.ecr.aws/zinclabs/openobserve-enterprise:latest` | Enterprise server image for the Enterprise kinds |
| `ENTERPRISE_PORT` | `15081` | Local port for the Enterprise port-forward |
| `LOCAL_PORT` | `15080` | Local port for the OpenObserve port-forward |
| `KEEP` | `0` | `1` leaves the resources (and the Helm release) in place for inspection |
| `OPERATOR_IMAGE` | `o2operator:e2e` | Tag the operator image is built and loaded as; give parallel runs distinct tags |

In Helm mode the suite copies `CHART_DIR` to a temporary directory, replaces
its CRDs with this checkout's `manifests/01-*.crd.yaml` (the chart's
`scripts/sync-crds.sh`), runs `scripts/chart-parity.sh` against the copy, and
installs it with the locally built image. So a CRD change is tested with the
chart before it is released, and an RBAC or webhook change that the chart has
not picked up fails the suite. Clone the chart repository next to this one:

```bash
git clone https://github.com/openobserve/openobserve-helm-chart ../openobserve-helm-chart
```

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

## Remote mode: a real Enterprise or Cloud server

`make e2e-remote` (`test/e2e/remote.sh`) runs the operator in the kind cluster
`o2-operator-e2e`, installed with the Helm chart as above (this checkout's CRDs,
`config.allowedEndpoints` set to the target, insecure endpoints off), against a
real OpenObserve:

| Variable | Meaning |
|----------|---------|
| `O2_E2E_ENDPOINT` | `https://` URL of the server |
| `O2_E2E_ORG` | Organization identifier |
| `O2_E2E_USERNAME`, `O2_E2E_PASSWORD` | User or service account; the password may be a token |
| `CHART_DIR`, `KIND_CLUSTER` | As above |
| `KEEP_CLUSTER=1` | Keep the kind cluster (server objects are always removed) |

The target is usually shared, so the script enforces its own safety rules:

- Every object it creates (alerts, composite alerts, SLOs, synthetic checks,
  folders, dashboards, functions, templates, destinations, pipelines, streams,
  saved views) is named with a fresh prefix
  `o2e2e_<UTC yyyymmddHHMMSS>_<4 hex>`. Preflight snapshots every object type
  and aborts if anything with that prefix already exists.
- Alerts, composites, SLOs, synthetic checks and pipelines are created
  disabled, destinations and the synthetic's target point at
  `https://example.com/`, and data is ingested only into the run's own streams.
  No users, roles, email destinations or organization settings are touched.
- SLOs are created only when the account may also read, update and delete one
  by ID (a request for a missing ID answers 404); otherwise the SLO checks are
  recorded as `DIFF ... SKIP` with the reason, since a test SLO could not be
  removed. The server's own objects tied to the run are cleaned up too: the
  metadata stream `trace_time_index_<run stream>` (guarded by the run prefix
  of the stream it indexes), and `logs/slo_slices`, which the server creates
  with an organization's first SLO and which is deleted only when the
  preflight did not have it and no SLO is left.
- The Enterprise kinds are probed read-only first (a list route; for incident
  integrations the senders route of a missing ID, because listing them makes
  the server create the organization's built-in `default` integration). A kind
  whose feature is off is recorded as `SKIP` with the reason; on an open source
  server every Enterprise fixture is applied and must report
  `EnterpriseRequired`. Their fixtures (`remote/97-*.yaml`) touch only this
  run's objects: a disabled anomaly alert on a run stream with one day of
  training, a one-time downtime a month ahead with no banner or notifications
  whose targets are one run alert (`alertRefs`) and the run's own folder, a
  pattern applied at search time to a run stream, an on-call team whose only
  member is the Config's own account (read from its Secret) with an ownership
  rule on a service value only the run uses, and a disabled incident
  integration whose token goes to a Secret the operator owns (the run installs
  the chart with `rbac.secretsWrite=true`, which is off by default). Incident
  integrations are swept by the IDs the run recorded, never by listing them.
- Teardown always runs: it deletes the custom resources through the operator,
  then sweeps the server for objects whose name starts with the prefix (every
  delete is guarded by that check), takes a second snapshot and fails unless
  every other object, names and counts per type, is exactly as before. Objects
  that appeared or disappeared meanwhile are listed as `NEW` or `GONE`.
- Credentials reach curl only on its standard input and the cluster only as a
  Secret; everything the script prints is scrubbed of the endpoint, host,
  organization, username and password. Requests are spaced and HTTP 429
  responses are retried with backoff and counted.

It checks, per run: the server's `build_type` is accepted and the `Config` is
Ready; every kind (`remote/*.yaml`: two folders, a custom and a content
template, alert and pipeline destinations, a function with test events, six
alerts including one with every optional notification setting, two pipelines,
two dashboards, a `PrometheusRule` with its binding, a `Stream` the operator
creates, a `SavedView`, a `CompositeAlert` over two disabled alerts, an `SLO`
over a stream of the run with a disabled SLO alert naming it by `sloRef`, and a
disabled `Synthetic` of https://example.com from a public location the server
lists) becomes Ready, the composite's expression reaches the server over its
children's IDs, the SLO alert carries the SLO's ID, and edits to each keep the
ID (on a server without synthetics the synthetic is recorded as SKIP); each set setting reaches the server,
or is reported as `FieldsDropped` when this server drops it, and values set
through the API survive an operator update; an existing stream of the run is
refused without `adopt` (`StreamExists`) and left unchanged, then adopted, and
kept by `Retain` when its resource is deleted; a stream update and a saved view
rename keep identity; a duplicate saved view is refused (`SavedViewExists`); a `Folder` holding alerts is not deleted; a changed template is restored
by the resync; on Enterprise, `createsIncident` reaches the server; the server shows each object,
alerts disabled in their folder; a dashboard edit and folder move, an alert
folder move and an alert field update keep the OpenObserve ID; `spec.name` is
immutable; deleting the resources removes them from the server.

The `PrometheusRule` CRD (prometheus-operator v0.81.0) is installed into kind
for the binding, which creates its alert disabled (`defaults.enabled: false`).

## Organization and fleet kinds (`orgkinds.sh`, `remote-org.sh`)

`run.sh` ends with `orgkinds.sh`, against the in-cluster OSS and Enterprise servers only: every org kind is refused
on a default install; after `config.orgKinds={all}` (Helm) or the ConfigMap patch (manifests) and the consent
annotation, it checks OrgSettings (one field written, a UI-set field kept, a second object refused, Observe mode
leaving the body hash unchanged with `Drifted=True`, delete leaving the values), AlertCalibrationConfig and
FleetSettings with `resetOnDelete` false and true, OncallRoutingConfig by `defaultTeamRef`, the fleet kinds
(validation failure, versions 1 and 2, an exported `FleetConfig` still holding `REDACTED_BY_O2_EXPORT` refused with
nothing published, `ConfigInUse`, token in its Secret, revoked on delete), `EnterpriseRequired`
on OSS, and `KindDisabled` after turning the setting off. `OPERATOR_IMAGE` tags the operator image, so parallel runs
on one Docker daemon do not overwrite each other's build.

On shared servers `remote-org.sh` writes nothing org-wide: it checks that the webhook refuses the kinds while the
setting is off, then, with `config.orgKindsObserveOnly=true`, applies Observe fixtures and asserts the sha256 of the
settings, alert calibration, fleet settings and routing GET bodies is unchanged before, during and after.
## Identity kinds (identity.sh)

`run.sh` calls `identity.sh` after the Enterprise kinds. On the local servers only, it checks that a default install
refuses all four identity kinds, enables them (Helm `config.identityKinds={all}`, or the ConfigMap key
`O2_ENABLE_IDENTITY_KINDS=all` and a restart), checks consent on the `Config`, then on OSS and Enterprise creates,
disables, deletes and re-adopts an `IngestionToken` (posting a record with its token) and creates, rotates and deletes
an `OpenObserveServiceAccount` (a second `Config` signs in with its Secret; the old token gets 401). Roles and groups
report `EnterpriseRequired` on OSS and `FeatureDisabled` on plain Enterprise; for the real thing the script deploys
`openfga.yaml` and `openobserve-enterprise-fga.yaml` on demand and removes them afterwards. Last it turns the setting
off with an object present (`KindDisabled`, server untouched), back on, and deletes it. In remote mode
`remote-identity.sh` only checks that the webhook refuses both kinds while they are off and that no run-prefixed token
or account exists (read-only lists, printed as booleans).
