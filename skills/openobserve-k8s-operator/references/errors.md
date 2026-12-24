# Errors, decoded

Message fragments are quoted as the operator produces them
(`internal/webhook/`, `internal/configref/`, controllers). Webhook rejections
appear on `kubectl apply`; controller errors in the resource's `Ready`
condition (`kubectl describe`).

## Config: Ready=False

| Reason / message | Cause | Fix |
|---|---|---|
| `EndpointRefused` ... `the operator has no endpoint allowlist` | `O2_ALLOWED_ENDPOINTS` empty | Helm: `--set 'config.allowedEndpoints={https://...}'`; manifests: set it in `openobserve-operator-config` and restart |
| `EndpointRefused` ... `is not in O2_ALLOWED_ENDPOINTS` | Endpoint outside the allowlist | Add the prefix (scheme, host, port exact) |
| `EndpointRefused` ... `uses plain http` | `http://` endpoint | Use https, or `config.allowInsecureEndpoints=true` (not in production) |
| `EndpointRefused` ... `tlsVerify: false is refused` | TLS verification off | Use `caBundleSecretRef` for a private CA |
| `credentialsSecretRef.key must be one of: token, username, password` | Bad `key` | Use `token` (service account) or `password` |
| `authentication failed` / `invalid credentials` | 401/403 from `GET /api/organizations` | Fix the Secret; on Cloud, give the service account a role |
| `forbidden` reading the Secret | Secret access narrowed (`rbac.secretsClusterWide=false`) | Add the namespace to `rbac.secretNamespaces` |
| `Organization '...' not found` | Wrong organization | Use the identifier (Cloud) or exact name |

## Any resource

| Message | Cause | Fix |
|---|---|---|
| `ConfigNotPermitted` / `does not list namespace '...' in spec.allowedNamespaces` | `configRef` to another namespace's Config | Add the namespace to that Config's `allowedNamespaces` |
| `OpenObserveConfig '...' is not ready` | The Config is not Ready | Fix the Config first |
| `LookupFailed` | Looking up a same-name object before the first create failed (Dashboard, Alert, Function, Folder); nothing is created until a lookup succeeds | Fix the server or network error in the message; the operator retries |
| `Failed to connect to OpenObserve` | Server unreachable at admission (alerts, templates, destinations) | Fix connectivity, re-apply |
| `spec.name is the object's name in OpenObserve and cannot be changed` | Rename attempted | New resource, delete the old |
| `UnresolvedCredentials` / `still holds REDACTED_BY_O2_EXPORT from o2 export` | A `FleetConfig`, `Destination` or `Synthetic` from `o2 export` still has a withheld credential; the operator never sends a placeholder | Put the real value (a Secret name for a Synthetic, an `${env:...}` reference in collector yaml) there, or apply the file with `o2 apply`, which keeps the server's values unless an endpoint moved or TLS got weaker (`insecure` or `skipTlsVerify` on, a `tls` block removed, another CA or server name); then put the real credentials in the file |
| `o2 apply`: `... hold REDACTED_BY_O2_EXPORT, but config.steps.N.url differs from the server's endpoint` (or `... adds or changes a step that runs another check ...`, `... weakens transport security ...`, `... is a probe location the server's check does not run from ...`) | An edited `Synthetic` export would send the server's credentials to another origin or probe: a moved target, a browser step URL that resolves elsewhere (`//host`, a backslash, `javascript:`, a changed `{{variable}}` host), a new `subtest` or unknown step, a loosened TLS or redirect setting, or an added location | Undo that edit, or put the real credentials in the file instead of the placeholder |
| `UnresolvedCredentials` / `... (Secret <name>, key <key>) still holds REDACTED_BY_O2_EXPORT` or `credentialsSecretRef: Secret <name>, key <key> still holds ...` | A Secret the resource reads (Synthetic auth, cookies or variables, an OncallTeam `emailFrom`, or the Config's credentials) holds the placeholder; nothing is sent, and the Config's dependents send nothing either | Put the real value in that Secret key; a Synthetic or OncallTeam rechecks every 30 seconds, a Config within 5 minutes |
| `failed calling webhook` ... `connection refused` | Operator not yet behind its Service (seconds after install) or not running | Wait / check pods |
| `failed calling webhook` ... `x509` | `caBundle` does not match the serving cert | Helm: delete `<fullname>-webhook-cert`, `helm upgrade`; cert-manager: check the Certificate |

## Alerts

| Message | Fix |
|---|---|
| `Stream '...' of type '...' does not exist in OpenObserve` | Ingest into the stream first, or fix `streamName`/`streamType` |
| `Destination '...' does not exist` / `At least one destination is required` | Create the Destination first; list 1-10 names |
| `For SQL query type, '...' field must be null or empty` (and PromQL, custom, Real-time variants) | Remove the field; see the table in alerts.md |
| `alert queries must start with SELECT` / `dangerous SQL operation` | Write a `SELECT`; no DROP/DELETE/TRUNCATE |
| `alert name must be at least 3 characters long` / `must start with alphanumeric` | 3-100 chars, `^[a-zA-Z0-9][a-zA-Z0-9_-]*$` |
| `Frequency must be between 1 and 1440` / `Period cannot exceed 1440` / `Silence period cannot exceed 10080` | Stay within the limits |
| `cron is required when ... frequencyType is cron` / `cron expression must have 5 or 6 fields` | Add a valid `cron` |
| `spec.recoveryDestinations: a new alert starts with recovery notifications off` | Set `notifyOnRecovery: true` |
| `spec.<field>: a real-time alert ...` (pendingPeriodSec, notifyOnRecovery, keepFiringFor, suppressRepeats, warningDestinations, recoveryDestinations) | Remove it or make the alert scheduled |
| `spec.queryCondition.promqlRuleMode: ...` | See the rule-mode rules in alerts.md |
| `spec.queryCondition.sloCondition: ...` / `an slo alert has no count gate` | See the SLO rules in alerts.md |
| `spec.runbookUrl: ...` | An `http(s)://` URL with a host |
| `429 Request limit reached for organizations` (Cloud) | Fixed by the operator's org cache (`O2_ORG_CACHE_TTL`); with an older operator apply objects one at a time |
| `Real-time alerts cannot have deduplication enabled` | Drop `deduplication` |
| Warning: `frequencyType "hours" is deprecated; it is sent as ... minutes` | Use `minutes` or `cron` |

## Folders

| Reason / message | Fix |
|---|---|
| `FolderExists` ... `set spec.adopt: true to manage it` | Adopt it, or pick another name |
| `FolderNotEmpty` ... `still holds N alerts` | Move or delete the folder's contents; deletion is retried every minute |
| `default is the built-in folder` | Do not manage the default folder |
| `spec.type cannot be changed` | Create a new Folder |

## Alerts: settings the server did not keep

| Condition | Fix |
|---|---|
| `FieldsDropped=True` ... `did not store spec.warningDestinations` | The server is older than the setting (`warningDestinations` needs v1.3.0-rc1); upgrade OpenObserve or remove the field. The alert is still synced |

## Streams and saved views

| Reason / message | Fix |
|---|---|
| `StreamExists` ... `set spec.adopt: true to manage its settings` | Adopt it (only the settings the spec sets change), or pick another name; also raised when the Config's organization changed onto an existing stream |
| `spec.name: "app-logs" would be stored as "app_logs"` | Use only letters, digits, `_` and `:` |
| `SettingsFailed` | The server refused a setting; the message is its answer |
| `DeleteFailed` (deletionPolicy Delete) | The server refused the delete; retried every minute |
| `SavedViewExists` ... `set spec.adopt: true to manage it` | Adopt it, or pick another name (unique per view type, ignoring case) |
| `spec.data: the view's content must be a JSON object` | Copy `data` from a view saved in the UI |

## Composite alerts, SLOs and synthetics

| Reason / message | Fix |
|---|---|
| `ChildNotReady` ... `Alert x is not synced to OpenObserve yet` | Wait, or fix the child Alert's own `Ready=False` |
| `ValidationFailed` ... `child_not_eligible` | Real-time alerts cannot be children; use a scheduled alert |
| `ValidationFailed` ... `child_not_accessible` | An `alertId` does not exist in the organization, or the Config's account cannot read it |
| `spec.expression: {x} is not a child` | Every operand must be a child's key (`name`, else `alertRef`, else `alertId`) |
| `CompositeAlertExists` / `SLOExists` / `SyntheticExists` | Adopt it with `spec.adopt: true`, or pick another name |
| `AlertInUse` on an Alert being deleted | A composite uses it or an SLO measures it; delete those first (retried every minute) |
| `SLOAccessDenied` | Enterprise/Cloud: the account may create SLOs but not read, update or delete one (403); grant it alert permissions on the SLO's folder |
| `AlertNotReady` (SLO) / `SloNotReady` (SLO alert) | The referenced Alert or SLO is not synced yet |
| `spec.windowSecs` / `spec.sliceIntervalSecs` / `spec.target` | 7, 30 or 90 days; 60 or 300 seconds (300 when grouped); above 0, below 100, three decimals |
| `an alert-based SLI requires ...` (server) | The source alert must be scheduled, not cron, ungrouped, run at least once per slice and not silence |
| `SecretError` ... `Secret x has no key "y"` | Create the Secret or key in the Synthetic's namespace; values never appear in status |
| `SyntheticsDisabled` | Enable `ZO_SYNTHETICS_ENABLED` on the server and register a location |
| `locations: unknown location` (server) | Use a location ID from `GET /api/{org}/synthetics/locations` |
| `a secure variable takes its value from a Secret` | Use `valueFrom` for secure variables |
| `EnterpriseRequired` | The Config points at an open source server (or a release older than the feature); use OpenObserve Enterprise or Cloud |
| `FeatureDisabled` | Enterprise with the feature off: `O2_ANOMALY_DETECTION_DISABLED`, `O2_DOWNTIMES_ENABLED=false`, `O2_ONCALL_ENABLED=false` or `O2_INCIDENTS_ENABLED` not true |
| `AnomalyAlertExists` / `DowntimeExists` / `RegexPatternExists` / `AssociationExists` / `OncallTeamExists` / `OwnershipRuleExists` / `IncidentIntegrationExists` | Adopt it with `spec.adopt: true`, or pick another name |
| `DowntimeStarted` | A started downtime lets only its end change; delete and recreate the resource to change more |
| `PatternInUse` on a RegexPattern being deleted | A stream field still uses it; delete its StreamPatternAssociations first (retried every 30s) |
| `StreamNotFound` (association) | Create the stream with a `Stream` or ingest into it; retried every 30s |
| `SecretError` (Destination) | A `headersFrom` Secret is missing, could not be read, lacks the key or the label `openobserve.ai/destination-headers=true`, or the value is shorter than 8 bytes, not UTF-8, over 8 KiB, holds a control character, or, for a pipeline destination's required header, lacks the `Authorization` prefix a `splunk`, `dynatrace` or `openobserve` destination needs or holds no credential (only spaces, or nothing after the prefix); nothing is sent; retried every 30s |
| `headersFrom[i].name ... repeats` / `is in both headers ... and headersFrom` | Header names are case-insensitive: set each header once, in `headers` or `headersFrom` |
| `OpenObserve refused the request (status N); the reply is not kept, since the destination's headers come from Secrets` | A Destination with `headersFrom` failed, and its reply text is never kept because it may echo a header value; read the reason (`CreateFailed`, `UpdateFailed`, `CheckFailed`, `DeleteFailed`) and status, and the OpenObserve server's logs |
| `OpenObserve's read of the destination returned another destination, none, or an incomplete one` | The read an update keeps unset fields from was not this destination, or had no type, and nothing was written; check the server and any proxy in front of it (retried with backoff) |
| `headersFrom is only for http destinations` | Email and SNS destinations send no headers; remove `headersFrom` |
| `SecretError` (OncallTeam) | A person's `emailFrom` Secret or key is missing in the team's namespace |
| `Refused` (on-call) | OpenObserve's message says why: a member who is not a user, a rotation a policy still names, a path another rule claims |
| `SecretNotOwned` (IncidentIntegration) | `tokenSecretRef` names a Secret the operator did not create, or it was replaced by one before the write; name a new Secret |
| `SecretWriteForbidden` (IncidentIntegration) | Secret writes are off by default; set Helm `rbac.secretsWrite=true` or apply `manifests/06-secrets-write.yaml` (`deploy.sh --enable-secret-write`); nothing was created meanwhile |
| `TokenUnavailable` | The Config's account may not rotate the integration's token, so the server withholds it |
| `StatusPageExists` | A page with the name exists; adopt it with `spec.adopt: true` (exactly one match), or pick another name. It may be this resource's own page, created but not recorded because the operator stopped in between (the message says it could not record it); `spec.adopt: true` takes it back |
| `SyntheticsDisabled` (StatusPage) | The server has no status page API, or no synthetics route for a referenced check: synthetics are off (`ZO_SYNTHETICS_ENABLED`) or it is older than v1.1.0; rechecked every 5 minutes |
| `EnterpriseRequired` (StatusPage) ... `did not store spec.branding.logoImage` | Open source servers drop logos and favicons; remove them or use Enterprise. The rest of the page is synced |
| `SecretError` (StatusPage) | `passwordSecretRef` names a missing Secret or key, or a Secret without the label `openobserve.ai/status-page-password=true`; a published page goes to `draft` meanwhile; retried every 30s |
| `ServerChanged` (StatusPage, StatusPageDomain) | The `Config` now points at another server or organization than the recorded page or claim; point it back, or delete the resource while it points there |
| `the credentials cannot read the folder of a check` | Enterprise: the Config's account cannot read a component's check folder, or the check does not exist |
| `AwaitingDNS` (StatusPageDomain) | Publish `status.dnsRecord`; the operator verifies every 15 minutes |
| `DomainExists` | This page already claims the hostname: adopt that claim with `spec.adopt: true`; it may be this resource's own claim, made but not recorded (the message says it could not record it). Another page of the organization claims it (`another status page of this organization claims ...`): adoption cannot move a claim to another page, so release it there (delete its StatusPageDomain, or release it in the OpenObserve UI) or point this resource at that page |
| `FeatureDisabled` (StatusPageDomain) | Set `ZO_STATUS_PAGE_DOMAIN_TLS` (and the target for built-in TLS); on Cloud, a paid plan in a region with custom domains |
| `an organization may have at most 20 custom domains` | Delete unused StatusPageDomains or claims |

## Templates and destinations

| Message | Fix |
|---|---|
| `Alert template '...' does not exist in organization '...'` | Create the AlertTemplate, or use `prebuilt_slack`/`prebuilt_email` |
| `Email destination recipients must be registered users in the organization` | Use organization users |
| Email destinations need SMTP | Configure SMTP on the OpenObserve server |
| `Pipeline destinations cannot have a template` | Remove `template` when `destinationTypeName` is set |
| `Splunk destination outputFormat must be 'nestedevent'` (and Datadog, Dynatrace, New Relic, OpenObserve `json`) | Use the format in destinations-and-templates.md |
| `Template is in use by destination ...` / `Destination is in use by alert ...` / `Destination is in use by N pipeline(s) ...` on delete | Delete the dependants first |
| `... as a custom status page domain, not its API (status 404)` (Config) | The Enterprise server is in status page proxy mode and keeps its API only for the host of `ZO_WEB_URL`, `ZO_STATUS_PAGE_DOMAIN_APP_HOSTS`, `ZO_STATUS_PAGE_DOMAIN_OPERATIONAL_HOSTS`, IP literals and `localhost`; point the Config at one of those, or add the host name the message names to `ZO_STATUS_PAGE_DOMAIN_APP_HOSTS` (or `ZO_STATUS_PAGE_DOMAIN_OPERATIONAL_HOSTS`) on the server. Never set `ZO_WEB_URL` to the operator's endpoint: the public host would lose the UI and API |
| `LeftInOpenObserve` (Warning event) | The finalizer went without the delete because the `Config` or its credentials Secret was deleted, or the namespace is being deleted (after 2 minutes for a temporary or in-use failure); delete the named object in OpenObserve if it is not wanted |
| `OldCopyLeftInOpenObserve` (Warning event, Destination) | An organization move wrote the new organization, but the old organization's copy could not be deleted; delete it there by hand |
| `TemplateInUse` / `FunctionInUse` / `DashboardInUse` / `PipelineInUse` / `DestinationInUse` on delete | OpenObserve answered 409, or (`FunctionInUse`) the operator found pipelines using the function; remove what uses it (retried every minute) |
| `EnterpriseRequired` ... `Not supported in the open source version` (pipeline destination) | Pipeline destinations need OpenObserve Enterprise or Cloud; rechecked every 5 minutes |

## Functions and pipelines

| Message | Fix |
|---|---|
| `FUNCTION TEST FAILED` | Fix the VRL; the server's error follows |
| Warning `spec.test was not run: the OpenObserve server does not allow function test runs` | OpenObserve Cloud blocks the test API; the function is stored untested (`TestPassed` Unknown, `TestUnavailable`) |
| `function should return a value (typically ends with '.')` | End the program with `.` |
| `Function '...' does not exist in OpenObserve` | Create the Function first (use its `spec.name`) |
| `Stream '...' of type '...' is already in use by pipeline '...'` / `a realtime pipeline '...' ... already uses source stream` | One real-time pipeline per source stream |
| `For scheduled pipelines, frequency (..) and period (..) must be the same` | Set them equal |
| `pipeline contains cycles` / `edge N: source node '...' does not exist` | Fix `edges`; never add the source as a node |
| `cannot delete function: it is currently used by N dependencies` (webhook) / `it is currently in use by N dependencies` (finalizer) | Delete or edit the pipelines first |
| `AmbiguousName` (Pipeline) | Several pipelines share `spec.name` and none is this resource's; delete or rename all but one in OpenObserve |

## Dashboards

| Message | Fix |
|---|---|
| `dashboard must have at least one tab` / `tab N missing required field 'name'` | Add `tabs[].tabId` and `name` |
| Panel missing a required key | Include all of `id type title description config queryType queries layout htmlContent markdownContent customChartContent` |

## PrometheusRuleBinding (status, no webhook)

| Reason | Fix |
|---|---|
| `CrossNamespaceNotAllowed` | Add the binding's namespace to `config.promruleCrossNamespaceBindings`, or drop `namespaceSelector` |
| `NoRulesSelected` | Label the PrometheusRules to match `ruleSelector` |
| `OrgChangeWaiting` | The organization changed but the selector matches nothing or a rule failed to translate; fix the selector or rule, and the old organization's alerts are moved then |
| `DuplicateIgnored` | Delete all but one of the duplicated alerts in OpenObserve |
| `PartiallySynced` with a `(removed rule)` failure | Deleting the alert of a removed rule failed; it is retried every sync |
| `TranslationWarning` event | A Prometheus template construct with no OpenObserve equivalent; alert still created |

## Rate limits

HTTP 429 `rate_limit_exceeded` is retried up to 5 times with backoff
(`Retry-After` honoured). If syncs still fail, lower `config.rateLimit.rps` or
the controller concurrency.

## Organization and fleet kinds (opt-in)

| Reason or rejection | Fix |
|---|---|
| Webhook: `<Kind> is an org-wide kind and is off in this operator` | A cluster admin lists the kind in `O2_ENABLE_ORG_KINDS` (Helm `config.orgKinds`) |
| `KindDisabled` | The kind was turned off with objects present; turn it on to manage or delete them, or remove the finalizer by hand |
| Webhook: `does not allow org-wide kinds`, or `OrgWideNotAllowed` | The credential owner adds `org` to the Config annotation `openobserve.ai/org-wide-kinds` |
| Webhook: `already manages organization`, or `DuplicateSingleton` | An organization has one object of each singleton kind; delete one |
| `Observed` with `Drifted=True` | Observe mode: the listed fields differ from the server; switch to `Enforce` to write them |
| `FieldsNotKept` | The server accepted the write but reads back other values (an edition without the field, e.g. `claimParserFunction` on open source) |
| `ObserveOnly` | `O2_ORG_KINDS_OBSERVE_ONLY` is true; fleet kinds write nothing under it |
| `ValidationFailed` | The server refuses the collector yaml; fix the listed issues |
| `ConfigInUse` / `FleetInUse` | A fleet runs the configuration, or a fleet has collectors or unrevoked tokens; delete those first (retried) |
| `TokenLost` / `TokenRevoked` | Raise `spec.rotateToken` to issue a new enrollment token |
| `TokenNameTaken` | A revoked token keeps its name until its fleet is deleted; change `spec.name` or raise `rotateToken` |
## Identity kinds (opt-in)

| Message or reason | Fix |
|---|---|
| `<Kind> is an org-wide kind and is off in this operator` | A cluster admin sets `config.identityKinds` / `O2_ENABLE_IDENTITY_KINDS` |
| `Config <ns>/<name> does not allow it` / `OrgWideNotAllowed` | The credential owner adds `openobserve.ai/org-wide-kinds: identity` to the Config |
| `KindDisabled` | The kind was turned off; turn it on to clean up, or remove the finalizer (the server object stays) |
| `IngestionTokenExists` | Names are never freed (no delete API): use a new name, or `spec.adopt: true` |
| `SelfReference` | Do not manage the Config's own account; on delete, point the Config at another account first |
| `TokenNotDisabled` (event) | The Config or its credentials Secret was deleted first; disable the token in OpenObserve |
| `IntegrationNotDeleted` (event) | The Config or its credentials Secret was deleted first; delete the incident integration in OpenObserve |
| Others | [identity.md](identity.md#reasons) |
