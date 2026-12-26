# Changelog

All notable changes to this project will be documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.5.0] - 2026-12-26

### Added

- **Live status read-back** (#30): after a successful `Enforce` sync, `Alert`, `SLO` and `Stream` read their live state
  from OpenObserve into status and a new `Healthy` condition, at most every `STATUS_READBACK_INTERVAL_SECONDS`
  (default 300; `0` reads on every successful sync). One list call per kind and organization serves every resource
  for 30 seconds (`GET /api/v2/{org}/alerts`, `GET /api/{org}/slos`, `GET /api/{org}/streams?type=`), through the
  read-only client, so the read-back never writes to OpenObserve, never changes `Ready`, and a failed read sets only
  `Healthy=Unknown` (`ReadbackFailed`). Status is written only when a live field or `Healthy` changed. No resource is
  judged by a list older than its own last sync (it waits for the next pass, which one list serves); a failed read, or one that does not find the resource, is retried
  after a minute; and `Healthy` and the live fields are removed once read-back stops (DryRun, a failed sync, or opt-out).
  - `Alert`: `status.state` (`firing`, `ok`, `error`, `disabled`, `silenced`), `status.lastTriggeredAt` and
    `status.lastSatisfiedAt` (now filled, in Unix microseconds as the server reports them; their schema was missing
    from the CRD), and `status.lastTriggeredTime` / `status.lastSatisfiedTime`. A firing alert is `Healthy=False`
    (`Firing`); printer columns `State` and `Last Triggered`.
  - `SLO`: `status.attainment`, `status.errorBudgetRemaining`, `status.burnRate` (strings rounded to three decimals)
    and `status.measuredAt`; `Healthy=False` (`BudgetExhausted`) at a budget of 0 or less; printer columns
    `Attainment` and `Budget Left`.
  - `Stream`: `status.docCount`, `status.storageSizeBytes`, `status.compressedSizeBytes` (bytes, from the server's
    MiB) and `status.lastIngestedTime`; `Healthy=True` with persisted data from the last 24 hours; printer columns
    `Docs` and `Size`.
  - `STATUS_READBACK_ENABLED=false` (Helm `config.statusReadback.enabled`), or the annotation
    `openobserve.ai/status-readback: "false"` on one resource, turns it off and removes `Healthy` and the live fields.
  - New condition reasons: `BudgetExhausted`, `DataRecent`, `EvaluationFailed`, `Firing`, `NoData`, `NoRecentData`,
    `NotEvaluated`, `NotFiring`, `NotMeasured`, `ReadbackFailed`, `Silenced`, `StatusUnavailable`, `WithinBudget`;
    `Disabled` also marks a disabled alert.
- **Query validation at admission** (#30): the `Alert` webhook checks `queryCondition.sql` with
  `POST /api/{org}/result_schema` and `queryCondition.promql` with `POST /api/{org}/prometheus/api/v1/parse_tree`, and
  the `SLO` webhook checks `dualQuery` SQL and `promql` expressions the same way. Both endpoints only parse; no search
  runs. A change is refused only on the server's `400`, quoted under the field path
  (`spec.queryCondition.sql: <message>`); a timeout, connection error, `5xx`, `401`, `403`, `404`, or SQL over a stream
  the spec names with no schema yet is accepted with an admission warning. All checks of one review share a 4-second
  budget. An update that keeps a query, on the same `configRef` and `org`, does not check it again.
  `VALIDATE_QUERIES=false` (Helm `webhook.validateQueries`) turns it off.
- `pkg/openobserve`: `ListAlertLiveStates`, `ListSLOLiveStates`, `CheckSQL`, `CheckPromQL` and `IsQueryRejected`.
- A guide, [Live status and query validation](docs/guides/live-status.md), with an Argo CD health check that uses
  `Healthy`.

## [2.4.0] - 2026-12-25

### Added

- **`managementPolicy: DryRun` for every kind** (#31): `spec.managementPolicy` is `Enforce` (the default when unset,
  unchanged behaviour) or `DryRun` on every kind, and `Enforce`, `Observe` or `DryRun` on the four org singletons.
  DryRun is validated by the webhook as Enforce is, runs Enforce's read-only pre-write checks (checks that need a POST
  run in Enforce only), reads the server through `o2.ReadOnly()` (only GET and HEAD leave the process),
  writes nothing to OpenObserve, and records what Enforce would change in the new `status.plannedChanges` (`action`
  `Create`, `Update`, `NoChange` or `Unknown`; at most 100 `changes` of `path`, `server`, `desired`, `secret`, each
  value cut to 256 characters; `observedGeneration`, `computedAt`, `truncated`, `message`). `Ready` is `False` with
  reason `DryRun`, or `PlanFailed` when the plan cannot be computed. Secret-derived values are never shown. A folder
  Enforce would create is a planned change, a reference not on the server yet is named in `message`, and deleting a
  DryRun resource deletes nothing (a `LeftInOpenObserve` Warning when its status records an object an earlier Enforce
  wrote; org singletons are released silently, as in Observe). A `Config` keeps the `Ready` its connection check gives,
  since dependents need it, and plans `NoChange`. The plan is cleared when the policy leaves DryRun. DryRun guarantees
  that nothing is written; `plannedChanges` is best-effort, and its known limits are listed in the AI agents guide
  (lagging server lists, values read only through writes, duplicate generated alerts, `0` and unset compared alike).
  A DryRun delete removes only the resource's own operator finalizer.
- `pkg/plan`: the comparison and redaction `o2 diff` uses, with every kind's comparison rules, shared by the operator
  and the CLI so both produce the same diff.
- **Condition reasons are API** (#31): every condition and event reason is an exported constant in `api/v1`
  (`ReasonSynced`, `ReasonDryRun`, `ReasonLeftInOpenObserve`, ...), documented with its meaning, whether the operator
  retries, and its fix in the generated [Condition reasons](docs/guides/condition-reasons.md) guide. Reasons are
  added, never renamed or removed.
- **Agent skill** (#31): the skill's description names every kind, its inventory lists all of them with Enterprise-only
  kinds marked, and it covers DryRun and condition reasons. Each release attaches
  `openobserve-k8s-operator-skill.zip`; the new [Using the operator with AI agents](docs/guides/ai-agents.md) guide
  covers installing it, the DryRun review flow and least-privilege RBAC.

### Fixed

- `scripts/sync-skill-examples.sh` cleans the skill's `org-kinds/` and `identity/` examples before copying, so a
  removed example no longer lingers.

## [2.3.0] - 2026-12-24

### Added

- **`Destination` header values from Secrets** (#29): `spec.headersFrom` lists `{name, valueFrom: {name, key}}` for
  `http` destinations, at most 64. The Secret must be in the destination's namespace and labelled
  `openobserve.ai/destination-headers=true` (`api/v1.DestinationHeadersLabel`); it is read uncached, by name. A
  missing, unreadable or unlabelled Secret, a missing key, or a value that is shorter than 8 bytes, not UTF-8, over
  8 KiB or holds a control character gives `Ready=False` reason `SecretError` naming the Secret and key, and nothing
  is sent. The webhook refuses a name listed twice or also in `headers` (in any letter case), a name that is not an
  HTTP token, and `headersFrom` on `email` and `sns` destinations; a pipeline destination's required header may come
  from it, and the operator then checks that an `Authorization` value has the service's prefix and that the value
  holds a credential that is not only spaces. After a successful sync the Secrets are reread within 5 minutes, and
  no later than the next resync, and
  the destination is written when the server's headers differ, so a rotation is picked up; a failed sync uses the
  usual error backoff, which delays the rotation. Values never reach status, events or logs. For a destination with
  `headersFrom`, no reply text from OpenObserve (body, message or redirect target) reaches a condition, event, log
  or admission denial on any path, including delete: each failure is told by its kind and HTTP status in fixed
  text. As a second layer, any error text left is scrubbed of the values in one pass, in raw, JSON-escaped,
  URL-escaped and base64 form. Destinations without `headersFrom` behave as before.
- `pkg/openobserve`: `IsHTTPToken`, `HeaderValueProblem`, `HeadersFromErrors`, `HasHeaderFrom`, `RedactValues`,
  `MinHeaderValueBytes`, `MaxHeaderValueBytes`, `DropReply` and `ReplyDroppedError` (an error told only by its
  classification and HTTP status), `CheckDestinationRead` and `ErrNotThisDestination`.

### Changed

- `pkg/openobserve`: `CreateDestination` and `UpdateDestination` refuse, without sending anything, a destination whose
  `spec.headersFrom` was not resolved into `spec.headers`, instead of sending it without those headers.
- `pkg/openobserve`: `UpdateDestination` writes nothing when its read before the update answers with another
  destination, with none, or with one without its type, since the update keeps that read's unset fields
  (`output_format`, `metadata`, the prebuilt type name); it used to copy or drop them. Every OpenObserve release
  returns `type` on that read.

## [2.2.0] - 2026-12-24

### Added

- **Name and key patterns on references** (#333): `configRef.name` on `StatusPage`, `StatusPageDomain` and
  `Destination`, and `passwordSecretRef.name` and `.key` on `StatusPage`, must be a DNS subdomain name and a Secret
  key, at most 253 characters; an empty `passwordSecretRef.key` still means `password`.
- `api/v1`: `SecretKeyRef {name, key}`; `SyntheticSecretKeyRef` stays as an alias.
- `pkg/openobserve`: `ReplyReadError`, `APIError` (the client's error replies now carry their HTTP status as
  `Code`), `HTTPStatus` and `IsTemporary`.

### Changed

- **Finalizers are kept on temporary delete errors, for every kind** (#33). One rule decides: a timeout, a network
  failure, a reply cut short, a 429 or 5xx, a `Config` that is not ready, and a `Config` or credentials Secret that
  exists but cannot be read are temporary (`Ready` reason `DeleteFailed`, retried every 30 seconds, every minute for
  `Folder`, `SavedView` and `Stream`, so a `Config` that recovers is seen; such a retry is not a reconcile error, so
  `controller_runtime_reconcile_errors_total` does not count it); a 403 or another refusal keeps the finalizer too
  (`DeleteRefused`, retried every 5 minutes). The finalizer is released when the delete succeeds, the object is
  already gone (a 404 status, never reply text), or the object was never synced. It is released without the delete, with a `Warning` event `LeftInOpenObserve` naming the
  object left on the server, when the `Config` or its credentials Secret was deleted (also once the `Config` went not
  ready because of it), or when the resource's namespace is being deleted and the delete was refused, or failed
  temporarily or as in use for more than 2 minutes. The event never carries a reply body or a redirect target.
  `PrometheusRuleBinding` cleanup follows the same rule and reports it on `Ready`. A reply is classified by its HTTP
  status when it has one: a 503 whose text quotes a 404 or a 409 is temporary, never absence or a conflict, for
  deletes, destination lookups and the synthetics check. A `Function` is not deleted while its dependency list could
  not be read in full.
- **In-use deletes are retried every minute.** A delete refused because something uses the object (a 409, a regex
  pattern a stream field uses, or a function the operator finds pipelines using: `AlertInUse`, `TemplateInUse`,
  `FunctionInUse`, `DashboardInUse`, `PipelineInUse`, `DestinationInUse`, `PatternInUse`, `FolderNotEmpty`) is tried
  again within a minute on every kind, so a dependent deleted with the same namespace releases it first. A deleting
  object's same failure is written to the status once on every kind. Before, an unready `Config`, a client or organization lookup that failed,
  or three failed attempts (`Alert`, `AlertTemplate`, `Function`, `Dashboard`, `Pipeline`, `Destination`) released
  the finalizer or stopped retrying, leaving the object behind in OpenObserve. A delete whose organization cannot be
  resolved is retried instead of being sent to the organization's name. Those six kinds no longer reconcile on their
  own status writes while being deleted; their `status.deletionRetryCount` counts the distinct failures recorded,
  in-use refusals aside.
- A `Folder` is deleted from the organization it was written to. One that still holds objects, or whose delete
  OpenObserve refuses with a 400 or 409, reports `FolderNotEmpty`; a failed delete reports `DeleteFailed` while the
  failure may pass, and a 403 `DeleteRefused`.
- **A `Destination` organization move writes the new organization first** and deletes the old copy afterwards, so a
  move whose write fails keeps the old one; an old copy that cannot be deleted gives a `Warning` event
  `OldCopyLeftInOpenObserve`: delete it in OpenObserve by hand. A failed destination lookup or write no longer sets
  `status.lastSyncTime`, so it cannot postpone the next drift resync.
- **The destination delete check counts only recorded pipelines** (#41). The webhook refuses a delete while a
  `Pipeline` last written to the destination's server and organization sends to it, and names only how many, not the
  pipelines or their namespaces. A `Pipeline` whose `Config` cannot be read no longer blocks the delete.
- **`StatusPage` quiet retries are bounded by time** (#39): a transient failure on a synced page is retried quietly for
  90 seconds after the first failure in a row, not three reconciles, so a burst of watch events cannot use it up, and
  a report whose status write fails does not start a new window. Transient errors are recognized by type and HTTP
  status, never by text: a 429 or 5xx, a reply cut short, and every transport failure (DNS, dial, unreachable host or
  network, reset, timeout) except a certificate error, a TLS alert from the server or a refused redirect; a request
  the client refuses to send, such as a header value with a newline, is not transient. A failed draft write is
  retried every 10 seconds, including the draft write before an edit and the one after a failed publication. The
  Secret-block path returns either a result or an error.
- **`StatusPage` reference checks** (#38): a synthetics route the server does not serve reports `SyntheticsDisabled`,
  rechecked every 5 minutes, instead of `InvalidReference`.
- **`StatusPageDomain` claim state** (#37): a claim read back through an older server's verify route records its
  verification time only once the hostname and live state are confirmed; a page replaced by one that has not synced
  yet clears the verified and serving state while it keeps the claim; and clearing it now clears every observed field
  (verification, failure reason, serving, holder, checked, verified, expiry and verify times), keeping the claim ID
  and DNS record.

### Fixed

- **A reply that is cut short is an error** (#44). Every reply is read in full before the client returns; a failure
  names the method and path, never the body. A 2xx write reply cut short says the write may have been applied instead
  of counting as success, a read that decoded a complete value from a reply cut short fails, a 404 cut short is not
  proof of absence, and a reply cut short exactly at `O2_MAX_RESPONSE_BYTES` is not mistaken for a complete one. A
  missing destination is a typed 404 (`HTTPStatus`).
- **Secret values that are not UTF-8 are refused** (#34) for `Synthetic` (`variables[].valueFrom`,
  `cookies[].valueFrom`, `auth.secretRef`), on-call team people (`emailFrom`) and the `StatusPage` password, with
  `SecretError` naming the Secret and key, never the value, and nothing is sent. JSON encoding would otherwise replace
  the bytes and OpenObserve would store another value.
- **Alerts in the default folder** (#10): a plain `Alert` sends `folder=default` on update and delete, and one created
  by v1.4.0, whose status has no folder, looks its folder up before the delete, also when its spec names none, since
  it may have been moved in the UI. A lookup that may pass is retried; one refused for good sends the delete to the
  default folder and logs why.
- The `Config` controller's debug log no longer carries the raw error when `/config` cannot be read, so a redirect
  target never reaches it (#41).
- A `Config` whose endpoint an Enterprise server in status page proxy mode answers as a custom status page domain
  (404 "This domain isn't connected to a status page yet.") now says so and how to fix it: point the `Config` at the
  server's own URL, or add the endpoint's host name to `ZO_STATUS_PAGE_DOMAIN_APP_HOSTS` (or
  `ZO_STATUS_PAGE_DOMAIN_OPERATIONAL_HOSTS`) on the server. The e2e Enterprise server, which has no other URL, sets
  `ZO_WEB_URL` to its Service.
- A `Destination` the server's edition refuses (current open source releases answer pipeline destinations with 403
  "Not supported in the open source version") reports `Ready` reason `EnterpriseRequired` and is rechecked every 5
  minutes, instead of `CreateFailed` or `UpdateFailed` with error backoff. The e2e suite accepts that reason for the
  pipeline destination examples on such a server and skips the pipeline example that sends to one.
- e2e: the password rotation checks require the documented 401 for the old password and retry outages and throttling;
  the missing-`passwordSecretRef` admission check requires the validation message (#40).

### Upgrading

- Apply this release's CRDs before the new operator starts: the reference name and key patterns are new.
- A resource that is deleted while its `Config` is unready or a Secret exists but cannot be read now waits in
  `Terminating` until the delete can run, instead of leaving the object in OpenObserve. Remove the finalizer by hand
  only to leave the object there.

## [2.1.0] - 2026-12-22

### Added

- **`StatusPage` kind.** Manages a status page: title, visibility (`draft`, `public`, or `password` with the password
  read from a Secret labelled `openobserve.ai/status-page-password: "true"`; any other Secret is refused), branding,
  display options and components, whose checks are named by `Synthetic` resource (`syntheticRefs`: the Synthetic's
  current generation must be synced, its `Config` must name the page's server and organization, and the check with
  that ID on the page's server must have the Synthetic's name and pinned folder, or the page is `ChildNotReady` and
  nothing is written) or by ID. **A published page is never edited in place:** any change sets it to `draft` with a
  visibility-only write and confirms that, writes the settings and password, then the components, reads the whole page
  back, rereads the resource and Secret past the cache, and only then sets the target visibility. A failure at any
  step leaves it `draft` and `Ready=False`; **a published page is therefore offline for a few seconds while it
  changes.** A password rotation is confirmed by reading the password cleared, then set. When a known spec or Secret
  change cannot be applied (a component that does not resolve, an unusable Secret), the page is set to `draft` (event
  `Restricted`). The reply to a write carrying the password is never read; errors keep only the HTTP status, a
  classification and fixed text, and no reply text reaches the status, conditions, events or log. A create must
  return a new page ID of the spec's name, a 404 counts as a deleted page only when the page list confirms it, and
  the finalizer stays until the page is deleted or confirmed gone. A `Config` re-pointed at another server or
  organization reports `ServerChanged` instead of abandoning the page. The status records the Secret's uid,
  resourceVersion and key, never the value, and a password page rereads its Secret every 2 minutes whatever
  `RESYNC_INTERVAL_SECONDS` is. Any update to the password Secret, metadata included, changes its resourceVersion and
  takes a published page offline for the edit sequence, so do not manage it with tooling that rewrites it periodically. On a synced page whose spec and Secret are not known to change, a transient read
  failure (a timeout, a reset connection, a 429 or 5xx) is retried at most 3 times in a row with a `CheckRetrying`
  event before it is reported; any other error, such as rejected credentials, is reported at once. A logo or favicon an open source server drops is reported as `EnterpriseRequired`;
  it is never treated as drift, so it never takes a published page offline, and after an upgrade it is written with
  the next spec change. A page drafted because a change cannot be applied is drafted once per cause and only read on
  later rechecks. `status.publicURL` is set only while the
  page is public or password.
  The webhook refuses page and component names with surrounding whitespace. The CRD refuses duplicate component names, more than 100 `syntheticRefs` or `syntheticIds` per component, check IDs
  `.` and `..`, and images over 256 KiB or not canonical base64. Needs OpenObserve v1.1.0 or later with synthetics
  on; otherwise `SyntheticsDisabled`. Concurrency: `STATUSPAGE_CONTROLLER_CONCURRENCY`.
- **`StatusPageDomain` kind (Enterprise).** Claims a custom hostname for a status page and shows the DNS record to
  publish (TXT in proxy TLS mode, CNAME with built-in TLS) in `status.dnsRecord`, the only place its verification
  token appears. A pending or failed claim is verified every 15 minutes, which keeps it from expiring. A claim is
  gone only when OpenObserve refuses its ID and the page's complete list then leaves it out or shows it released; it is
  then claimed again by a later reconcile with a `DomainReclaimed` event. A new claim whose ID the page already
  listed is refused. A claim is deleted only after the page's list shows it for the spec's hostname, and a `Config`
  re-pointed elsewhere reports `ServerChanged`. The CRD refuses an empty page reference, a page ID that is not
  printable ASCII without spaces or is `.` or `..`, and a malformed hostname. Conditions `Synced`, `Verified` and
  `Ready`. Concurrency: `STATUSPAGEDOMAIN_CONTROLLER_CONCURRENCY`.
- `pkg/openobserve`: status page and custom domain client methods (including `CheckStatusPageDomain`), and
  `StatusPageSpecFromServer` and `StatusPageDomainSpecFromServer` for exports; an exported password page names the
  Secret `StatusPagePasswordSecretName(name, id)`, the page name plus a hash of its ID. `ListStatusPages` and
  `ListStatusPageDomains` refuse a reply without its list, with repeated IDs, or with a total that differs from the
  list. Status page and domain errors are `StatusPageAPIError` values with fixed text; `IsNotFoundError` counts one only
  when a list confirmed the 404. New helpers: `GetStatusPageState`, `IsStatusPageDomainTaken`, `IsValidServerID`.

### Changed

- **A pipeline destination cannot be deleted while a `Pipeline` uses it.** The `Destination` webhook refused a delete
  only while an `Alert` on the same server and organization used it; it now also refuses one while a `Pipeline` there
  names it in a `remote_stream` node. The server's 409 still covers pipelines the operator does not manage. Both
  checks compare resolved organization identifiers, so an organization named by its display name in one resource and
  by its identifier in the other is the same organization, and a name is resolved before an identifier, as the
  controllers do. The check uses the server and organization the destination was last written to, which is where its
  finalizer deletes it. Both alerts and pipelines are checked whatever the spec's destination type, since an edit
  that changes it may not be written yet, and they are checked even when OpenObserve answers that the destination does
  not exist, since a 404 from anything in between proves nothing. A user whose
  `Config` now names another organization or server is also checked where it was last written.
- **The client's debug log no longer names the account.** Requests logged at verbosity 1 said which user name from the
  `Config`'s Secret they authenticated as; they now say only whether a password or a token is used.
- **The support matrix lists pipeline destinations as supported** through `Destination` (`type: http` with
  `destinationTypeName`) and `o2 destination`, Enterprise or Cloud only. The destination page has a "Pipeline
  destinations" section. It lists o2-cli's status page support as read only (`list`, `get`, `export`; domains `list`
  and `verify`).

### Security

- **A `Config` endpoint can no longer hold a user name or password.** An endpoint such as `https://user:pass@host`
  was stored in every resource's `status.endpoint`, and shown in conditions, events and logs. The `Config` CRD
  (`spec.endpoint` pattern) and webhook now refuse it, an existing `Config` with one reports `Ready=False` with
  `EndpointRefused` and is not used until the credentials move to `credentialsSecretRef`, and every endpoint the
  operator stores or prints drops the user name and password (`CanonicalEndpoint`). Refusals no longer print the
  endpoint as given.
- **A redirect from OpenObserve no longer shows its target.** Status page and domain errors say the server redirected
  and to set the endpoint to the final URL, without the `Location` the server chose.

### Upgrading

- **Apply this release's CRDs before the new operator starts**: `manifests/crds.yaml` as a whole, or the chart's
  CRDs (`helm upgrade` applies them unless `crds.install=false`): `StatusPage` and `StatusPageDomain` are new, and
  `Config`'s `spec.endpoint` refuses a user name or password.
- Apply the RBAC and webhook changes of this release too; the operator watches `statuspages` and
  `statuspagedomains`.

## [2.0.2] - 2026-12-21

### Fixed

- **`manifests/` and `deploy.sh` default to the published image.** `manifests/03-deployment.yaml` (and the
  `manifests/install.yaml` built from it) pointed at `public.ecr.aws/zinclabs/o2operator:latest`, which v2 does not
  publish, so a `deploy.sh` or `kubectl apply -f manifests/` install without `--image` could not pull the operator.
  They now use `ghcr.io/openobserve/o2-k8s-operator:latest`. The release's `install.yaml` and the Helm chart were
  not affected.

## [2.0.1] - 2026-12-21

### Security

- **A credentials Secret with an empty `username`, `password` or `token` is refused.** The key only had to be present,
  so an empty value built a client that sent requests without credentials. Admission now refuses such a `Config`, and
  an existing one reports `Ready=False` naming the Secret and key; the resources that use it send nothing, and a
  resource deleted meanwhile keeps its finalizer until the credentials are usable.

### Fixed

- **A failed lookup is retried, never taken as "not found".** A `Dashboard`, `Alert` or `Function` without a recorded
  ID created a new object when the same-name lookup failed (for example with HTTP 503), which could duplicate an
  existing one. It now reports `LookupFailed` and retries; only a successful lookup allows a create.
- **A `Pipeline` keeps its finalizer when the pipeline list fails.** Deleting the resource while the list endpoint
  failed removed the finalizer without deleting the remote pipeline. The error is now retried like a failed delete.
- **A `Folder` created with an empty response records its ID.** A server that answered the create with an empty body
  left the folder `Ready` without an ID, and the next sync reported its own folder as `FolderExists`. The ID is now
  read back by name.
- **A `Folder`, `Dashboard`, `Alert` or `AlertTemplate` keeps the object it created when a concurrent edit conflicts
  with the status write.** The new ID, or the template's organization and endpoint, was dropped, so deleting the
  resource before the next sync left the dashboard, alert or template behind in OpenObserve. The write is now retried
  on a fresh read.
- **A failed `Folder`, `Dashboard`, `Alert`, `AlertTemplate`, `IngestionToken`, `OpenObserveServiceAccount`,
  `OpenObserveRole` or `OpenObserveGroup` recovers with `RESYNC_INTERVAL_SECONDS=0`.** After a `Config` error or
  removed identity consent, an unchanged resource stayed `Ready=False` after the cause was fixed; one that is not
  `Ready` is now synced again.
- **An adopted `OpenObserveServiceAccount` whose token OpenObserve does not return is not `Ready`.** It reported
  `Adopted` without writing `spec.tokenSecretRef`; it now reports `TokenUnavailable` until `spec.rotateToken` is
  raised to issue a token.
- **The `Pipeline` cluster duplicate check compares the server and organization each pipeline really uses.** An
  omitted `configRef.namespace` now resolves to the pipeline's own namespace, so two namespace-local `Config`s on
  different servers no longer reject each other's pipelines; an omitted `spec.org` resolves to the `Config`'s
  organization, so a duplicate between a pipeline that inherits it and one that names it is caught; two `Config`s on
  the same endpoint count as one server; and an omitted `source.streamType` counts as `logs`.
- **Organization singletons treat `https://host` and `https://host:443` as one server.** Admission and reconciliation
  share one endpoint normaliser that also drops the scheme's default port, so a second `OrgSettings` (or other
  singleton) on the same organization through an equivalent endpoint is refused. A `status.endpoint` recorded with the
  default port still matches its `Config`, so upgrading does not re-create synced objects.
- **`UpdateDashboardRaw` and `UpdatePipelineRaw` keep large integers exact.** The body was decoded into floats, so
  integers above 2^53 (for example nanosecond timestamps) were rounded; the members are now passed through unchanged.
- **`Client.Do` stops an in-flight request when its context is canceled.** The context was only used for rate-limit
  waits; it now also bounds the HTTP exchange, together with the request's own context.
- **A PromQL alert in rule mode no longer gets advice to set `promqlCondition`.** Rule mode sends no value comparison,
  so the warning about `operator` and `threshold` did not apply.
- **`kubectl get functions -o wide` no longer has a `Dependencies` column.** It was declared an integer but selected
  the dependency objects, which the API server cannot print as a count, so it showed nothing useful. The
  dependencies stay in `status.dependencies` (`kubectl get function <name> -o yaml`).

## [2.0.0] - 2026-12-21

The operator is open source under the Apache License 2.0 and now works with
the open-source edition of OpenObserve as well as Enterprise and Cloud. It is
installed with a Helm chart, and lives in its own repository.

### Ownership, adoption and deletion safety

- **A `Pipeline` updates and deletes only the pipeline whose ID it recorded.** Sync matched by name and took the
  first same-name pipeline, replacing the recorded ID, so deleting the resource then deleted another pipeline. The
  recorded ID now wins; without one a single same-name pipeline is adopted, and several are refused with
  `AmbiguousName`.
- **A `Stream` owns the organization and name in its status.** When the `Config`'s organization changed, an existing
  stream of the same name in the new organization was treated as owned, its settings were overwritten and
  `deletionPolicy: Delete` deleted it and its data. It now reports `StreamExists` until `spec.adopt: true`, and the
  status keeps naming the old stream. A stream created while a concurrent edit conflicts with the status write keeps
  its ownership (the write is retried on a fresh read), and a stream whose `Config` recovers clears its failure even
  with `RESYNC_INTERVAL_SECONDS=0`.
- **A rejected write no longer grants deletion.** `AlertTemplate` and `Destination` deleted the same-name server object
  on removal once any sync had been attempted, even one OpenObserve refused; they now delete only after a successful
  create or update.
- **Ownership is recorded only after OpenObserve accepts the write, and names the server it went to.** An adopted
  `Alert`, `Function` or `Pipeline` recorded the existing object's ID before the adoption update, so deleting the
  resource after a rejected update deleted it; a `Stream` adopted with `spec.adopt` did the same when its settings
  write failed. A `Destination` moving to another organization deleted the old organization's destination even when no
  write there had succeeded, and an `AlertTemplate` or `Function` deleted the template or function in the organization
  its spec names now rather than the one it was written to. Ownership is now recorded only after a successful create
  or update, in the organization it was written to and with the `Config`'s endpoint (`status.endpoint` on `Stream`,
  `Alert`, `Function`, `Pipeline`, `Destination` and `AlertTemplate`; `AlertTemplate` also gains
  `status.organization`). When the `Config` points at another server, the resource is synced there as a new object
  and deletion never reaches the new server's same-name object (before, a `Stream` with `deletionPolicy: Delete`
  deleted another server's stream and its data); the old server's object is left in place. Resources synced by an
  earlier release have no `status.endpoint`; each is synced once after the upgrade, which records the current server.
- **A `PrometheusRuleBinding` organization change waits for a usable rule set.** Changing the organization together
  with a selector that matches nothing, or with a rule that fails to translate, deleted the old organization's alerts
  and reported `Ready=True`. The move now waits with `Ready=False`, reason `OrgChangeWaiting`, keeping the old
  organization and its alerts.
- **Credentials are not released while their `Config` is unready.** Deleting an `IngestionToken`,
  `OpenObserveServiceAccount`, `FleetToken` or `IncidentIntegration` while its `Config` was `Ready=False` removed the
  finalizer (an ingestion token also reported `TokenDisabled`) without calling OpenObserve, leaving the credential
  working. Deletion now waits; only a deleted `Config` or credentials Secret releases it, with a `Warning` event
  `TokenNotDisabled` for an ingestion token and `IntegrationNotDeleted` for an incident integration.
- **A `FleetToken` keeps the token it issued.** A status write lost to a concurrent edit left the issued token
  unrecorded, the retry hit `TokenNameTaken` and deletion revoked nothing. The write is retried on a fresh read, a
  lost status is recovered from the owned Secret, and deletion also revokes the token that Secret names.
- **An `IngestionToken` keeps the token it issued.** A status write lost to a concurrent edit left the token
  unrecorded, the retry reported `IngestionTokenExists` and deletion disabled nothing. The write is retried on a
  fresh read, and a token whose value the owned Secret holds is recognised as owned, also on delete.
- **An `IngestionToken` whose organization changes needs `spec.adopt: true` for a same-name token there.** A
  previously managed token skipped the adoption check, so an unrelated token in the new organization was enabled or
  disabled.
- **A rotated token is recorded only once its Secret holds it.** `OpenObserveServiceAccount` and
  `IncidentIntegration` recorded the rotation before the Secret write, so a failed write left the revoked token
  (and URL) in the Secret behind `Ready=True`. The retry now rotates again and delivers the new token.
- **A `FleetToken` never revokes its token into an immutable Secret.** The preflight accepted an immutable Secret,
  then revoked the working token and issued one it could not store. It now reports `SecretImmutable` first, and the
  dry-run probe carries changed data.
- **Email `Destination` admission no longer creates destinations in OpenObserve.** Recipient and SMTP checks
  POSTed test destinations, even for `kubectl apply --dry-run=server`, although the webhook declares
  `sideEffects: None`. OpenObserve's own checks now surface in `Ready` when the destination is created.
- **`deploy.sh --uninstall` honours `--namespace` and refuses `--dry-run`.** Uninstall deleted the manifests of the
  default `o2operator` namespace, and `--dry-run` did not stop its deletes and finalizer patches.
- **A `PrometheusRuleBinding` keeps its alerts until an organization change can complete.** The old organization's
  alerts were deleted before discovery, so a missing PrometheusRule CRD or unreadable rules removed them while
  reporting that nothing changed. They are now deleted only after the new organization's rules are collected. An
  alert of a removed rule whose delete fails is reported in `status.failures` and as `PartiallySynced`, not `Synced`.
- **A service account the `Config` signs in with is never deleted.** The `SelfReference` check now also runs on
  delete; the finalizer stays until the `Config` uses another account.
- **A `Function` whose test failed is never published on retry.** A failed test result suppressed the test on the
  next attempt, which stored the function and reported `Ready=True`. The test now runs for each new generation and
  after a failure, and the function is stored only once the current generation's test passed (or cannot run).
- **Deleting an `Alert` no longer waits for its destinations.** The finalizer refused to delete once a destination was
  gone, so an alert deleted together with its destination stayed `Terminating`; it is deleted by its stored ID.

### Exported credentials and token Secrets

- **A spec that still holds `REDACTED_BY_O2_EXPORT` is never synced.** `o2 export` withholds credentials of
  `FleetConfig` yaml, `Destination` headers, metadata and URLs, and `Synthetic` config and Secret names. `o2 apply`
  fills them from the server, but the operator sent them as literal values: an exported `FleetConfig` (which has
  `adopt: true`) could publish the placeholder over working credentials. The webhook now refuses such a spec, naming
  each field, and the controller reports `Ready=False` reason `UnresolvedCredentials` without calling OpenObserve.
- **A Secret holding `REDACTED_BY_O2_EXPORT` is never sent either.** The spec check above could not see Secret values,
  so a Secret produced from an export reached OpenObserve as a credential. The operator now checks each request once
  its Secrets are resolved and before anything is written: `Synthetic` auth, cookies and variables and `OncallTeam`
  `emailFrom` report `UnresolvedCredentials` naming the field, Secret and key (never the value) and recheck every 30
  seconds; a `Config` whose credentials Secret holds the placeholder reports `UnresolvedCredentials`, contacts nothing,
  and its dependents send nothing; the kinds that keep their finalizer when the organization cannot be resolved keep it
  here too rather than orphan the server object. The webhooks that read a `Config`'s credentials refuse it the same way.
- **Collector yaml redaction catches more credentials** (`pkg/openobserve`, used by `o2 export`): a literal next to an
  `${env:...}` or `${file:...}` reference (only a value that is nothing but one reference, optionally after `Bearer`,
  `Basic`, `Token` or `Splunk`, stays), every header value except plain ones such as `Content-Type`, `Accept`,
  `User-Agent`, `organization` and `stream-name`, list items under a credential key, a header list's `value`, the
  password or lone user name and credential query values of any URL, and an anchor (scalar, list or mapping) whose
  alias sits at a credential path. `o2 apply` restores each of them from the server, URL parts included.
- **Withheld credentials are never restored into another endpoint** (`pkg/openobserve`, used by `o2 apply`). The new
  `SameCredentialOrigin` compares scheme, host, port (default ports included) and user name, and every restore path
  uses it: `FleetConfigYAMLRestore` refuses when any URL value, endpoint-like key (`endpoint`, `url`, `host`,
  `brokers`, `targets`, `site`, `authenticator` and the like) of the document moved, was added, or was removed from
  a component that remains, so a header or shared authenticator token does not follow an edited exporter;
  `KeepSyntheticCredentials` refuses a changed target, `config.port`, `config.username`, basic-auth user name,
  browser step URL origin or cookie domain; the new `KeepDestinationSecrets` refuses a changed URL origin, SNS topic
  or region, fills only the withheld URL parts, and refuses a header or metadata value the server does not have.
  Errors name fields, never values.
- **TLS settings are compared exactly before credentials are restored** (`pkg/openobserve`, used by `o2 apply`). The
  TLS comparison lowercased values and dropped `-` and `_`, so a `ca_file` of `/etc/ingest-ca.pem` changed to
  `/etc/ingestca.pem`, or an `insecure: ${env:TLS_FLAG}` changed to `${env:tls_flag}`, still had the server's
  credentials restored although either can name another CA or setting. Values now match only byte for byte; only the
  known boolean, mode and TLS version literals are read without case, and a version must be a TLS version literal
  (a reference such as `${env:V12}` no longer reads as 1.2).
- **Withheld credentials are never restored over weaker TLS** (`pkg/openobserve`, used by `o2 apply`). Restoring
  compared only the endpoint's origin, so a `FleetConfig` that kept its endpoint but set `tls.insecure: true` got the
  server's credentials, which then travelled in clear text or to an unverified peer. `FleetConfigYAMLRestore` now
  refuses, naming each path, when any document setting that disables security (`insecure`, `insecure_skip_verify`,
  `skip_verify`, `disable_tls`, `ignore_cert*` and the like) turns on or is added, one that enables it (`tls_enabled`,
  `use_tls`, `ssl`, `verify`, `verify_ssl` and the like) turns off or is removed, a non-empty `tls`/`ssl`/
  `tls_settings`/`tls_config` mapping is removed, emptied or replaced by a scalar, `min_version` is lowered, a URL's
  `sslmode`/`tls`/`ssl`/`encrypt` parameter is lowered, or a trust anchor or peer name (`ca_file`, `ca_pem`, `ca`,
  `ca_cert*`, `server_name`, `server_name_override`, `insecure_server_name`) changes, is added or is removed; a value
  given by reference counts as weaker. `KeepDestinationSecrets` refuses `skipTlsVerify` false to true and the same URL
  parameters. Strengthening (`insecure` true to false, `sslmode` raised) still restores.
- **Multi-document collector yaml is handled whole.** Redaction, restore and the webhook and controller placeholder
  checks read every document (`yaml.Decoder`), keep their order and separators, and name a later document's paths as
  `spec.yaml:<path> (document N)`; before, a credential in a later document was exported in clear and passed the
  webhook, and redacting the first document dropped the rest. A placeholder outside any value (a key) is refused as
  `spec.yaml`.
- **An endpoint's config references are compared exactly** (`SameCredentialOrigin`, used by `o2 apply`). Before,
  the whole host was lowercased, so `https://${env:HOST}` and `https://${env:host}`, which can resolve to different
  servers, counted as one origin and the server's credentials were restored into the other. Now only literal scheme
  and host text ignores case (`api.${env:REGION}.Example.com` matches `api.${env:REGION}.example.com`); references
  (`${env:...}`, `${file:...}`, `${...}`, `$NAME`), a port given by reference and a scheme given by reference must
  match as written, and a `:`, `/`, `?`, `#` or `@` inside a reference no longer cuts the URL. A URL whose scheme is a
  reference now has its password withheld too.
- **A URL inside surrounding whitespace is redacted.** A collector yaml block scalar (`|`, `>`, `|+`) ends with a
  newline and a quoted value can hold spaces, which made the URL classifier skip the value and export its password
  and credential query values in clear; a `Destination` URL with surrounding whitespace was exported in clear the same
  way. Redaction, restore and the origin check now look inside the whitespace and keep it as written.
- **A synthetic check's target URL no longer exports its credentials.** `o2 export` (and `o2 synthetic get`, through
  `RedactSyntheticCredentials`) wrote `target` as stored, so `https://user:password@host` or a `?token=` value was
  exported in clear. Its password, a lone user name and credential query values now become `REDACTED_BY_O2_EXPORT`
  (surrounding whitespace kept); `KeepSyntheticCredentials` fills them from the server only when the target's origin
  is unchanged, and a create refuses them.
- **A browser step can no longer carry restored credentials to another origin** (`KeepSyntheticCredentials`, used by
  `o2 apply`). A step `url` without `scheme://` was taken to stay on the page's origin, but browsers read
  `//evil.example`, `\\evil.example`, `/\evil.example`, `/<tab>/evil.example`, `https:evil.example` and
  `javascript:`, `data:`, `blob:` or `file:` URLs otherwise, so an edited export could send the server's auth header,
  cookies and secure variables elsewhere. Step URLs are now resolved as browsers resolve them (tab and newlines
  dropped, surrounding controls trimmed) and, while a credential is restored, a reference with a backslash, a leading
  `//`, a remaining control or space, a non-`http(s)` scheme or one without `//`, a user name, or a percent-encoded or
  non-ASCII host not written as stored is refused naming the field; paths, `?query` and `#fragment` stay allowed. A host
  given by a `{{variable}}`, in a step or the target, must keep its text and the variable its value. A step added or
  changed to run another check (`subtest`) or an action or field the server does not replay is refused, and so is any
  loosened TLS or redirect setting (`follow_redirects`, `tls.insecure_skip_verify`, `tls.expected_fingerprint`,
  `tls.server_name`, `verify_chain`, `verify_hostname`, `insecure_skip_verify`, `skip_tls_verify`,
  `ignore_https_errors`, a restored cookie's `secure`), and so is a `locations` entry the stored check does not have,
  compared as stored, since that probe would receive the credentials (removing or reordering is fine). A file that
  holds no placeholder is applied as before.
- **Collector yaml redaction has a tested credential inventory and per-component rules.** Known settings are withheld
  by component type whatever the key words say (`basicauth` `htpasswd.inline`, `sqlquery`/`sqlserver` `datasource`,
  `datadog` `api.key`, `kafka` SASL passwords and more), and AWS access keys and `application_key`, `account_key`,
  `license_key` style keys are now credentials. Redaction stays classification-based: a custom component's
  credential under a name no rule recognises is exported as it is, so review exported yaml before sharing it
  (`docs/resources/fleet_config.md` lists what is covered).
- **A token Secret replaced between the ownership check and the write is refused** with `SecretNotOwned` for
  `IngestionToken`, `OpenObserveServiceAccount`, `FleetToken` and `IncidentIntegration`; the operator re-reads and
  checks ownership right before it writes, and the write carries that read's resourceVersion.

### Organization and fleet kinds (opt-in)

- **New kinds, off by default:** `OrgSettings`, `AlertCalibrationConfig`, `FleetSettings` and `OncallRoutingConfig`
  (one per organization) and `FleetConfig`, `Fleet` and `FleetToken` (Enterprise v1.2.0 fleet management). A cluster
  admin enables them with `O2_ENABLE_ORG_KINDS` (Helm `config.orgKinds`); a `Config` must consent with the annotation
  `openobserve.ai/org-wide-kinds: org`. A disabled kind's webhook refuses it and existing objects report
  `KindDisabled`; missing consent gives `OrgWideNotAllowed`.
- **One per organization:** the webhook refuses a second singleton for the same endpoint and organization in any
  namespace; the controller's check makes the older object win (`DuplicateSingleton`).
- **Observe mode:** `spec.managementPolicy: Observe` (or `O2_ORG_KINDS_OBSERVE_ONLY=true`, Helm
  `config.orgKindsObserveOnly`) reads through a client that refuses any method but GET and HEAD, fills
  `status.observed` and reports a `Drifted` condition.
- `OrgSettings` manages only the fields set; `AlertCalibrationConfig` and `FleetSettings` reset to the defaults on
  delete only with `resetOnDelete: true`; `OncallRoutingConfig` clears the default team on delete.
- `FleetConfig` validates each yaml change and publishes it as the next immutable version (`ValidationFailed`,
  `ConfigInUse`); `Fleet` sets its overrides and, from `fleetConfigRef`, the version it runs; `FleetToken` writes its
  token to an owned Secret, rotates by revoking and issuing anew, and revokes on delete.

### Identity kinds (opt-in)

- New kinds `IngestionToken`, `OpenObserveServiceAccount`, `OpenObserveRole` and `OpenObserveGroup`, off by default:
  a cluster admin enables them with `O2_ENABLE_IDENTITY_KINDS` (Helm `config.identityKinds`), and each `Config`
  they use needs the annotation `openobserve.ai/org-wide-kinds: identity`. A disabled kind's webhook refuses
  creates and spec changes, and its objects report `KindDisabled` without any call to OpenObserve.
- Ingestion tokens and service account tokens are written to Secrets the operator owns (Secret write opt-in,
  `rbac.secretsWrite`); a service account's Secret is a ready `Config` credentials Secret, and `rotateToken`
  rotates it. Deleting an `IngestionToken` disables the token: OpenObserve has no delete API.
- Roles and groups (Enterprise with OpenFGA) are written as deltas; `users` is owned only when set.

### Production hardening guidance

- **Cluster-wide Secret read stays the default, with a documented way out.** The Security and Installation guides,
  the README and `manifests/README.md` gain a production hardening section with the exact values
  (`rbac.secretsClusterWide=false`, `rbac.secretNamespaces=[...]`, `rbac.secretsWrite=false`) and the manifest
  equivalent (a RoleBinding per namespace in place of the ClusterRoleBinding `openobserve-operator-secrets`). The
  chart ships `values-production.yaml` with these and the other hardened settings, and its install notes print a
  one-line hint while `rbac.secretsClusterWide` is true. No default or RBAC rule changed.

### Fixed (review gate)

- **Webhooks compare the whole spec before skipping validation.** An update that changed only a `Function`'s `test`,
  `numArgs`, `params` or `transType`, or only a `Destination`'s `outputFormat` (or another field outside the old
  list), was treated as metadata-only and admitted unchecked; a failing function test or a Splunk `outputFormat: json`
  now is refused on update as it is on create.
- **Destination deletion sees every reference on the same server.** An alert's `recoveryDestinations` and
  `warningDestinations` now hold a destination as `destinations` does, and an alert whose `Config` points at another
  OpenObserve endpoint no longer blocks deleting a same-named destination.
- **A dashboard needs a non-empty `tabs` list**, as documented; a definition without `tabs` was admitted.
- **A `Config` change is validated at once, and only the validated generation counts.** Dependents wrote through a
  `Config` whose `Ready=True` described an earlier generation while revalidation waited out its one-minute cooldown.
- **`Config` validation needs the organization list.** A 200 answer that is not `{"data": [...]}`, such as a proxy's
  HTML sign-in page, now reports `Ready=False` instead of `Validated`.
- **A `Downtime` follows a replaced `Alert`.** When an `alertRefs` Alert gets a new OpenObserve ID, the downtime is
  updated to target it instead of waiting for a spec change or resync.
- **A failed dashboard adoption is retried.** When the update of an adopted dashboard failed, the generation was still
  marked synced and the error swallowed; the dashboard ID is now recorded only after the update succeeds.
- **Token Secrets follow key changes without rotating.** Changing an `IncidentIntegration`'s `urlKey` or a
  `ServiceAccount`'s `usernameKey` rewrites the Secret from the stored token; an `IncidentIntegration` whose `tokenKey`
  and `urlKey` collide is refused by the webhook and the controller, and an immutable token Secret stops the
  integration with `SecretImmutable` before any token is issued or rotated.
- **An immutable token Secret stops `IngestionToken` and `ServiceAccount` too**, with reason `SecretImmutable`, before
  a token is created or rotated that could not be stored.
- **`UpdatePipelineRaw` and `UpdateDashboardRaw` reject a JSON `null` body** (`pkg/openobserve`, used by `o2`)
  instead of panicking.
- **`scripts/apply-performance-profile.sh` patches only its own keys.** It applied a whole ConfigMap, which dropped
  the endpoint allowlist and every other key it did not list; the `custom` profile now takes whole numbers only.
- **`deploy.sh --uninstall` cleans every kind.** Eleven kinds (the identity and organization kinds) were left with
  their finalizers, so CRD deletion could hang; the list now comes from the CRD manifests, by fully qualified name.

### CRD validation without the webhook

- **Every CRD requires `spec`.** Removing `spec` (for example a merge patch with `spec: null`) skipped every rule
  under it, so with the webhook disabled a `Stream` could be renamed by clearing and restoring its spec, and a
  `Config` with no spec was accepted. Such a create or update is now refused with `spec: Required value`.
- **An immutable optional field can no longer be cleared and set again.** A `self == oldSelf` rule only runs
  while both versions set the field, so `spec.org` (on every kind that has it), and `FleetConfig`'s `configId` and
  `description` and `IngestionToken`'s `description` could be changed by removing them first. `spec` now refuses
  adding or removing them after creation (`spec.org cannot be added or removed; ...`).

### Repository split

- **The `o2` CLI moved to [openobserve/o2-cli](https://github.com/openobserve/o2-cli).**
  Its install script, Homebrew cask, release archives, documentation and change
  history are there. This repository holds the operator and its manifests,
  and the Helm chart moved to
  [openobserve/openobserve-helm-chart](https://github.com/openobserve/openobserve-helm-chart);
  the CLI imports this module's `api/v1`, `pkg/openobserve` and
  `pkg/promrule` packages, whose import paths are unchanged.

### Helm chart

- **The Helm chart `openobserve/o2-k8s-operator` is the recommended install**
  (`helm repo add openobserve https://charts.openobserve.ai`). It is maintained
  in [openobserve/openobserve-helm-chart](https://github.com/openobserve/openobserve-helm-chart)
  with its own version (0.1.0 installs this release, `appVersion` `v2.0.0`).
  Everything is created in the release namespace; every operator setting is a
  validated value (`values.schema.json` rejects unknown keys); a changed setting
  rolls the pods. The webhook certificate is generated by Helm and reused on
  every upgrade, or issued by cert-manager (`webhook.certManager.enabled`). The
  CRDs are templates copied from `manifests/`, so `helm upgrade` updates them,
  and are kept on `helm uninstall`. Secret access can be limited to listed
  namespaces (`rbac.secretsClusterWide=false`, `rbac.secretNamespaces`). This
  repository's CI checks the chart's RBAC, webhooks and settings against
  `manifests/` (`scripts/chart-parity.sh`), and the e2e suite installs the chart
  with this repository's CRDs as well as with `deploy.sh`.
- **The plain-manifest install (`install.yaml`, `deploy.sh`, `manifests/`) is
  marked for deprecation.** It keeps working in this release and will be
  deprecated in a future one; `deploy.sh` prints a notice.
  [Upgrading](https://github.com/openobserve/o2-k8s-operator/blob/main/docs/guides/upgrading.md#moving-from-the-manifests-to-helm)
  explains how to move an install to Helm.
- Documentation is reorganised: `docs/index.md`, task guides under
  `docs/guides/`, and a field reference per kind under `docs/resources/`,
  generated from the CRD schemas (`make docs`). `docs/operator/` is gone. A
  Claude skill for writing the resources is in `skills/openobserve-k8s-operator/`.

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
  instead of forwarding credentials to another location.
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
  `--allowed-endpoints` to `deploy.sh`, or `config.allowedEndpoints` to the
  Helm chart). Re-applying `install.yaml` resets the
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
  Go module is `github.com/openobserve/o2-k8s-operator/v2`.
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

- **`CompositeAlert`** (`compositealerts.openobserve.ai`): an alert that fires
  on a boolean expression (`&&`, `||`, `!`) over the states of 2 to 10 other
  alerts, at parity with the Terraform provider. Children are named by key and
  resolved from an `Alert` resource in the same namespace (`alertRef`) or an
  OpenObserve ID (`alertId`); the expression is checked by the webhook and by
  OpenObserve (`/alerts/composites/validate`) in the webhook and before every
  write, and `status.expression` and `status.children` show what the server
  stored. An Alert a composite still uses is deleted once the composite is
  gone (its deletion is retried every minute, reason `AlertInUse`).
- **`SLO`** (`slos.openobserve.ai`): a service level objective with every
  indicator the Terraform provider supports (count by single query, dual query
  or PromQL; time slice; alert-based, by `alertRef` or `alertId`), checked
  against the server's rules for windows, slices, targets and grouping. SLO
  alerts name it with `queryCondition.sloCondition.sloRef` (the SLO resource's
  name) as an alternative to `sloId`; the alert waits until the SLO is synced
  and is written again when its ID changes. On Enterprise and Cloud an account
  that may create SLOs but not read, update or delete one by ID is detected
  before anything is created (`SLOAccessDenied`).
- **`Synthetic`** (`synthetics.openobserve.ai`): an HTTP, TCP, TLS, SSH or
  browser synthetic check. Basic and bearer credentials, cookie values and
  secure variables are read only from Secrets in the check's namespace. A
  server with synthetics switched off or no registered location is reported
  as `Ready=False`, reason `SyntheticsDisabled`.
- Composite alerts, SLOs and synthetics are adopted only with `spec.adopt:
  true` (`CompositeAlertExists`, `SLOExists`, `SyntheticExists`), keep their ID
  on rename and folder moves, and report `Ready` and `Synced` conditions. Helm
  values and ConfigMap keys `COMPOSITEALERT_CONTROLLER_CONCURRENCY`,
  `SLO_CONTROLLER_CONCURRENCY` and `SYNTHETIC_CONTROLLER_CONCURRENCY`.
- **Enterprise kinds**, at parity with the Terraform provider: **`AnomalyAlert`**
  (`anomalyalerts.openobserve.ai`, anomaly detection on a stream with filters or
  custom SQL; `scheduleInterval` is sent only when it changes, since the server
  restarts detection on it), **`Downtime`** (`downtimes.openobserve.ai`,
  one-time, daily or weekly maintenance windows whose targets name folders by
  `folderNames` and alerts by `alertRefs`; deletion cancels an active or
  scheduled window first, and an ended one is never created again),
  **`RegexPattern`** and **`StreamPatternAssociation`**
  (`regexpatterns.openobserve.ai`, `streampatternassociations.openobserve.ai`,
  sensitive data redaction; a pattern in use waits for its associations,
  reason `PatternInUse`), **`OncallTeam`** (`oncallteams.openobserve.ai`, a team
  with its members, schedule, escalation policy and channel inline; people by
  `email` or `emailFrom` a Secret key), **`OncallOwnershipRule`**
  (`oncallownershiprules.openobserve.ai`, by `teamRef` or `teamId`) and
  **`IncidentIntegration`** (`incidentintegrations.openobserve.ai`; the token
  and the events path go to a Secret the operator creates and owns, never to
  status, and `rotateToken` issues a new one). Each is adopted only with
  `spec.adopt: true`, ports the Terraform provider's validators to its webhook,
  and on a server without the feature reports `Ready=False` with reason
  `EnterpriseRequired` (open source) or `FeatureDisabled` (switched off) instead
  of failing. Writing Secrets is **off by default** (least privilege): the
  ClusterRole `openobserve-operator-secrets-write` (create and update on
  Secrets, used only for IncidentIntegration tokens) ships unbound, and is bound
  only with the Helm value `rbac.secretsWrite=true` (cluster-wide, or per
  `rbac.secretNamespaces`) or `manifests/06-secrets-write.yaml`
  (`deploy.sh --enable-secret-write`). Without it an IncidentIntegration with
  `tokenSecretRef` reports `SecretWriteForbidden` and creates nothing on the
  server, so no token is issued that could not be stored, and a token is never
  rotated while its Secret cannot be updated. Helm
  values and ConfigMap keys `ANOMALYALERT_`, `DOWNTIME_`, `REGEXPATTERN_`,
  `STREAMPATTERNASSOCIATION_`, `ONCALLTEAM_`, `ONCALLOWNERSHIPRULE_` and
  `INCIDENTINTEGRATION_CONTROLLER_CONCURRENCY`.
- **`Stream`** (`streams.openobserve.ai`): the settings of one stream
  (retention, maximum query range, flattening, partition keys, full-text,
  index, bloom-filter, distinct-value and user-defined-schema fields, and the
  original-data, approximate-partition, distinct-field and log-pattern
  switches), at parity with the Terraform provider. A stream that does not
  exist yet is created empty and then configured; an existing one is taken
  over only with `spec.adopt: true` (`Ready=False`, reason `StreamExists`,
  otherwise). Only the settings a spec sets are managed, and only the
  differences are written. `spec.deletionPolicy` is `Retain` (default, keeps
  the stream and its data) or `Delete`.
- **`SavedView`** (`savedviews.openobserve.ai`): a saved view of the logs,
  traces or metrics explorer, with its content as the UI saves it. A rename
  keeps the view's ID; an existing view of the same type and name is taken
  over only with `spec.adopt: true` (`SavedViewExists` otherwise).
- **Alerts report settings the server did not keep.** After each write the
  alert is read back; an optional setting the spec sets that the server
  dropped (an older server ignores fields it does not know, such as
  `warningDestinations` before v1.3.0-rc1) sets the condition
  `FieldsDropped=True` naming the fields and records a `Warning` event. The
  sync does not fail.
- Helm values and ConfigMap keys `STREAM_CONTROLLER_CONCURRENCY` and
  `SAVEDVIEW_CONTROLLER_CONCURRENCY`.
- **`Folder`** (`folders.openobserve.ai`): a folder of dashboards, alerts,
  reports, synthetics or downtimes with its description and icon. An existing
  folder of the same name is adopted only with `spec.adopt: true`
  (`Ready=False`, reason `FolderExists`, otherwise), and a folder that still
  holds anything is not deleted (`FolderNotEmpty`). Other resources keep
  `folderName`.
- **Alert notification settings**, at parity with the Terraform provider:
  `template`, `pendingPeriodSec`, `notifyOnRecovery`, `recoveryDestinations`,
  `keepFiringFor`, `suppressRepeats`, `warningDestinations`, `runbookUrl`,
  `priority`, `tags`, `triggerCondition.warningThreshold` and
  `notifyOnWarning`, `queryCondition.promqlWarningValue`, `promqlRuleMode`,
  `promqlMultiAlert`, `aggregation.warningValue` and `multiAlert`, SLO alerts
  (`queryCondition.type: slo` with `sloCondition`), and the Enterprise
  `createsIncident`, `workflows` and `oncallTeam`. Each is sent only when set,
  so a value set in the UI survives the operator and its upgrade; the webhook
  refuses the combinations the server refuses.
- `AlertTemplate` `kind` (`custom` or `content`; unset keeps the server's) and
  `type: sns`.
- `pkg/openobserve`: `Client.MaxRetries` sets how often a request refused with
  429 `rate_limit_exceeded` is retried (0 keeps the default of 5, a negative
  value turns retries off), for callers such as the `o2` CLI.
- **Drift correction**: every synced alert, template, destination, function,
  pipeline, dashboard, folder, saved view, composite alert, SLO and synthetic
  check is written again every
  `RESYNC_INTERVAL_SECONDS` (default 600; `0` turns it off); a stream is
  compared and written only where a setting differs.
- `scheduled` alerts and pipelines accept `frequencyType: cron` with a cron
  expression.
- SNS alert destinations (`sns_topic_arn`, `aws_region`).
- Requests refused by OpenObserve's rate limiter (HTTP 429 `rate_limit_exceeded`)
  are retried with backoff, honouring `Retry-After` and never past the
  caller's deadline.
- `make e2e`: kind, OpenObserve, the operator (Helm chart or `deploy.sh`) and
  every example, checked against the OpenObserve API.

### Fixed

- SLO alerts are sent with the trigger operator and threshold the server
  requires (`=` and `0`); `>=` and `1` were refused ("SLO alerts have no count
  gate"), and the webhook no longer rejects `queryCondition.type: slo`.

- **Organization lookups are cached** per endpoint and credential for
  `O2_ORG_CACHE_TTL` (default 5m). Every webhook call and reconcile used to list
  `/api/organizations`, which OpenObserve Cloud rate-limits, so applying a few
  resources at once was refused with `429 Request limit reached for
  organizations`.
- **A `Function` with `spec.test` is admitted on servers that block the test
  API** (OpenObserve Cloud answers 403 `Access to this endpoint is blocked`),
  with a warning that the test was not run, instead of being rejected.
- A deep copy of a `Pipeline` shared its scheduled source's query and trigger
  with the original.
- **A `Dashboard` without `spec.org` now goes to its `Config`'s organization.**
  The CRD defaulted `spec.org` to `default`, so the Config fallback never
  applied: on OpenObserve Cloud, or any server whose organization is not
  `default`, dashboards failed with `401 Unauthorized Access`. Dashboards
  created earlier keep the `org: default` the API server stored for them.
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

### Removed

- The edition check. The operator used to refuse the open-source edition; it
  works with it now, and a feature the server does not support is reported as
  needing Enterprise.
- `spec.deduplication` on `Alert` is deprecated: OpenObserve ignores it, and
  the webhook warns.
