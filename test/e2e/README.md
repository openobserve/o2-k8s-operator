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
   edits and folder changes keep IDs and that renames are refused.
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
7. Deletes every resource and confirms OpenObserve is clean. In Helm mode it
   then runs `helm uninstall` and checks the eleven CRDs are kept
   (`helm.sh/resource-policy: keep`) and no cluster-scoped object of the
   release remains.

| Variable | Default | Meaning |
|----------|---------|---------|
| `INSTALL_METHOD` | `helm` | `helm` (the Helm chart) or `manifests` (deploy.sh) |
| `CHART_DIR` | `../openobserve-helm-chart/charts/o2-k8s-operator` | Chart directory in a checkout of github.com/openobserve/openobserve-helm-chart |
| `KIND_CLUSTER` | `o2-operator-e2e` | Cluster to use or create |
| `OPENOBSERVE_IMAGE` | `public.ecr.aws/zinclabs/openobserve:latest` | Server image |
| `LOCAL_PORT` | `15080` | Local port for the OpenObserve port-forward |
| `KEEP` | `0` | `1` leaves the resources (and the Helm release) in place for inspection |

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

- Every object it creates (alerts, folders, dashboards, functions, templates,
  destinations, pipelines, streams, saved views) is named with a fresh prefix
  `o2e2e_<UTC yyyymmddHHMMSS>_<4 hex>`. Preflight snapshots every object type
  and aborts if anything with that prefix already exists.
- Alerts and pipelines are created disabled, destinations point at
  `https://example.com/`, and data is ingested only into the run's own streams.
  No users, roles, email destinations or organization settings are touched.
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
creates and a `SavedView`) becomes Ready; each set setting reaches the server,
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
