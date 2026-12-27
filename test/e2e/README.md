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
   `function-test-failure-example.yaml` must be rejected. A server that
   refuses pipeline destinations as Enterprise only (current open source
   releases) must make each pipeline destination example report
   `EnterpriseRequired`; those are then deleted, and the pipeline example that
   sends to one (`promql-query-pipeline3.yaml`) is skipped, as is the
   `statuspages.sh` in-use check below.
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
   `livestatus.sh` ingests into a managed `Stream` and waits for its
   `status.docCount` and `Healthy`, waits for an `Alert` over that data to read
   back a fired `status.state`, its trigger time in microseconds and
   `Healthy=False` with `Ready` untouched, checks the
   `openobserve.ai/status-readback: "false"` annotation removes them, and that
   an `Alert` whose SQL names a missing column is refused at admission with the
   server's message under `spec.queryCondition.sql` (the suite runs the operator
   with `STATUS_READBACK_INTERVAL_SECONDS=20` and OpenObserve with
   `ZO_MAX_FILE_RETENTION_TIME=10` and `ZO_CALCULATE_STATS_INTERVAL=10`).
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
   synthetic and status page checks are reported as SKIP.
   `statuspages.sh` checks the `StatusPage` examples: the draft page and its
   component over the Synthetic's check ID, an edit that reorders and adds
   components while keeping the page and component IDs, a logo reported as
   `EnterpriseRequired` on the open source server, the password page unlocked
   by its Secret's password and, after the Secret changes, by the new one only,
   the password cleared when the page is made public, `StatusPageExists`, and
   deletion. It also checks the webhook refuses to delete a pipeline
   destination a `Pipeline` still uses, when the server accepts both.
   `enterprise.sh` covers the Enterprise kinds against a second server in the
   cluster, `openobserve-enterprise.yaml` (`ENTERPRISE_IMAGE`, with
   `O2_INCIDENTS_ENABLED=true`, `ZO_STATUS_PAGE_DOMAIN_TLS=proxy`, and
   `ZO_WEB_URL` set to its Service, which proxy mode needs to answer the
   operator's requests as its API) and its
   `openobserve-enterprise` Config: one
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
   every kind's `...Exists` refusal, a status page made public with a logo
   and favicon, then password-protected and rotated through its Secret, a
   `StatusPageDomain` claimed in proxy mode with its TXT record in the status,
   waiting for DNS after the operator's verification, immutable, and released
   with its resource, and deleting every Enterprise resource leaves the server
   clean.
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
| `O2_E2E_CA_FILE` | PEM CA to trust for the endpoint (a server with a private CA): curl uses it, and the `Config` gets it through `caBundleSecretRef` |

The target is usually shared, so the script enforces its own safety rules:

- Every object it creates (alerts, composite alerts, SLOs, synthetic checks,
  folders, dashboards, functions, templates, destinations, pipelines, streams,
  saved views) is named with a fresh prefix
  `o2e2e_<UTC yyyymmddHHMMSS>_<4 hex>`. Preflight snapshots every object type
  and aborts if anything with that prefix already exists. The snapshot is
  kept only when every listing was read in full as exactly one JSON document
  holding its list, and nothing has the prefix; a failed, partial or
  malformed snapshot, or a collision, aborts with nothing created and nothing
  deleted.
- **Cleanup deletes only from the run's ledger** (`remote-ledger.sh`). Each
  object the server confirms creating is recorded by its server ID, kind,
  organization and prefixed name: the IDs the operator wrote into the status
  of the run's resources (read after the fixtures are ready, before the
  deletes and at teardown), and the streams the run ingested into, with the
  server's bookkeeping entries for them. Teardown deletes only ledger
  objects, by ID, and only after a fresh read shows the object still carries
  a name recorded for it; nothing is chosen by prefix, name or listing. A
  missing, unreadable or malformed ledger, or a read that cannot tell
  whether an object is there, deletes nothing and fails the run. Incident
  integrations are the one kind checked by ID alone (their senders route),
  since the only read that names one is the list, which creates the
  organization's default integration. Listings are read only to report
  leftovers.
- Alerts, composites, SLOs, synthetic checks and pipelines are created
  disabled, destinations and the synthetic's target point at
  `https://example.com/`, and data is ingested only into the run's own streams.
  No users, roles, email destinations or organization settings are touched.
- The run's status page (`remote/96-statuspage.yaml`) stays in draft, so it is
  never published, and shows only the run's disabled synthetic check. Its
  custom domain claim (`remote/96-statuspagedomain.yaml`) is for
  `<run prefix with hyphens>.o2e2e.invalid`, a hostname no DNS can verify, so
  it is never served; the domain is recorded as `SKIP` where custom domains
  are off, and must report `EnterpriseRequired` on an open source server. The
  snapshot lists status pages, and each page's live claims under the page's
  name; a reply that is not exactly one complete list, a page without its ID
  or name, or a claim without its ID or hostname fails the snapshot. The
  ledger records the run's claims; a page of the run is deleted only while
  every live claim on it is one of them, since deleting a page releases its
  claims.
- SLOs are created only when the account may also read, update and delete one
  by ID (a request for a missing ID answers 404); otherwise the SLO checks are
  recorded as `DIFF ... SKIP` with the reason, since a test SLO could not be
  removed. The server's own objects tied to the run are in the ledger too:
  the metadata stream `trace_time_index_<run stream>`, recorded when the
  run's traces are accepted. The organization-wide `logs/slo_slices` stream,
  which the server creates with an organization's first SLO, is never
  recorded or deleted; if it appears during the run it is reported as `DIFF`.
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
  integrations are deleted through their resources only; no read confirms an
  integration's name without listing, so one still there after its resource
  is gone fails the run for manual cleanup and is never deleted by the sweep.
- Teardown always runs: it records the status IDs of the resources of the
  run's `Config` whose recorded server and organization are the run's,
  deletes the custom resources through the operator, deletes what is left of
  the ledger's objects, and takes a second snapshot. A ledger object is
  deleted only after a fresh read shows its exact recorded ID (compared as a
  string, and listed once) under a name recorded for it; IDs that are not
  plain identifiers are never recorded, so they never reach a URL. Only
  pattern associations of the run's own patterns are removed. A refused delete
  fails the run. It fails if any object of the run is left (only a stream the
  run's delete was accepted for may still be listed), or if any other object
  that was there before is gone (`GONE`). Objects others created during the
  run are listed as `NEW` and reported as `DIFF`: the run creates only
  prefixed objects and deletes nothing outside its ledger, so on a shared
  server they are someone else's.
- Credentials reach curl only on its standard input and the cluster only as a
  Secret; everything the script prints is scrubbed of the endpoint, host,
  organization, username and password. Reply bodies of authenticated requests
  stay in memory: they are never written to a file or printed, only parsed.
  Requests are spaced and HTTP 429 responses are retried with backoff and
  counted.

It checks, per run: the server's `build_type` is accepted and the `Config` is
Ready; every kind (`remote/*.yaml`: three folders (the third is the binding's, so the ledger records it), a custom and a content
template, alert and pipeline destinations, a function with test events, six
alerts including one with every optional notification setting, two pipelines,
two dashboards, a `PrometheusRule` with its binding, a `Stream` the operator
creates, a `SavedView`, a `CompositeAlert` over two disabled alerts, an `SLO`
over a stream of the run with a disabled SLO alert naming it by `sloRef`, and a
disabled `Synthetic` of https://example.com from a public location the server
lists, and a draft `StatusPage` showing it) becomes Ready, the composite's expression reaches the server over its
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
