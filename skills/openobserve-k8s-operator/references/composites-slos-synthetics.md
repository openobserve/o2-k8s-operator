# Composite alerts, SLOs, synthetic checks and status pages

Source of truth: `api/v1/compositealert_types.go`, `api/v1/slo_types.go`, `api/v1/synthetic_types.go`, their
controllers in `internal/controller/` and webhooks in `internal/webhook/`; verified files:
`examples/compositealerts/`, `examples/slos/` and `examples/synthetics/` (applied by the e2e suite, with update,
refusal and deletion checks).

## CompositeAlert

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: CompositeAlert
metadata:
  name: checkout-degraded
spec:
  configRef:
    name: openobserve-account
  name: checkout_degraded            # [a-zA-Z0-9_-]; rename keeps the ID
  folderName: checkout               # alerts folder, created when missing; a change moves it
  enabled: false
  expression: "{errors} && !{deploy}"  # &&, ||, !, parentheses; ! > && > ||
  children:                          # 2 to 10, each used exactly once
    - {name: errors, alertRef: checkout-errors}   # an Alert resource in this namespace
    - {name: deploy, alertId: 3NfXy...}           # or an OpenObserve alert ID
  staleChildPolicy: use_last_state   # treat_as_false | treat_as_true
  warningCountsAsFiring: true
  pendingPeriodSec: 120
  silence: 30                        # minutes; a composite has no schedule of its own
  destinations: [webhook-alert-dest]
```

- Keys: `name`, else `alertRef`, else `alertId`. The operator rewrites the
  expression over alert IDs; `status.expression` is what the server stores.
- The webhook parses the expression and, when every child has an ID, asks
  `POST /api/v2/{org}/alerts/composites/validate`; the controller asks before
  every write. Advisory warnings (`child_disabled`, `child_never_evaluated`)
  land in condition `Validated`; a refusal is `Ready=False ValidationFailed`.
- Children must be scheduled alerts. The server refuses to delete a child a
  composite still uses: the Alert waits with `AlertInUse` and retries every
  minute, so deleting both together completes.

## SLO

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: SLO
metadata:
  name: checkout-availability
spec:
  configRef:
    name: openobserve-account
  name: checkout-availability
  enabled: false
  target: 99.5               # (0, 100), three decimals
  windowSecs: 2592000        # 604800 | 2592000 | 7776000
  sliceIntervalSecs: 300     # 60 | 300 (300 when groupBy is set)
  sli:                       # exactly one of:
    count:
      singleQuery: {stream: app, streamType: logs, goodExpr: "status < 500"}   # scope optional
      # dualQuery: {good: {stream, streamType, sql}, total: {stream, streamType, sql}}
      # promql: {good: "...", total: "..."}
    # timeSlice: {stream, streamType, queryLanguage: sql|prom_ql, query: "avg(x)", comparator: "<", threshold: 500, absentIsBad}
    # alert: {alertRef: my-alert}   # or alertId; scheduled, not cron, ungrouped, at least once per slice, no silence
```

SLO alert, by resource name:

```yaml
queryCondition:
  type: slo
  sloCondition: {sloRef: checkout-availability, kind: error_budget, operator: ">=", critical: 50}
triggerCondition: {frequency: 5, frequencyType: minutes, period: 5, silence: 0}   # no operator/threshold
```

- `sloRef` and `sloId` are exclusive. The alert waits with `SloNotReady` until
  the SLO is synced; `status.sloId` is what it resolved to.
- Deleting an SLO deletes its SLO alerts on the server; their resources then
  report `SloNotReady` and delete cleanly.
- `target` applies at read time; changing the indicator, grouping, window or
  slice restarts measurement (`status.definitionGeneration`).
- The webhook parses `dualQuery` SQL and `promql` expressions with OpenObserve
  and refuses only the server's `400`, under the field path.
- Live status: `status.attainment`, `errorBudgetRemaining` (percent, negative
  once overspent) and `burnRate` are strings rounded to three decimals, with
  `measuredAt`. `Healthy=False` reason `BudgetExhausted` at a budget of 0 or
  less; `Unknown` reason `NotMeasured` until the server has measured it.

## Synthetic

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Synthetic
metadata:
  name: homepage
spec:
  configRef:
    name: openobserve-account
  name: homepage
  type: http                    # http | tcp | tls | ssh | browser; immutable
  target: https://example.com/  # host:port for tcp, tls, ssh
  enabled: false
  locations: [aws-us-east-1]    # IDs from GET /api/{org}/synthetics/locations
  frequency: {type: minutes, interval: 10}
  config: {method: GET}         # type settings as the API takes them
  auth:
    type: basic                 # bearer: secretRef.tokenKey; secret: secretName (held by OpenObserve)
    secretRef: {name: probe-creds}            # keys username/password by default
  variables:
    - {name: ENV, value: staging}
    - {name: API_KEY, secure: true, valueFrom: {name: probe-creds, key: api-key}}
  cookies:                      # browser checks
    - {name: session, domain: example.com, valueFrom: {name: probe-creds, key: session}}
```

- Credentials come only from Secrets in the check's namespace, read at each
  sync; a changed Secret reaches the server at the next spec change or resync.
- Needs `ZO_SYNTHETICS_ENABLED` (default on) and a registered location, else
  `SyntheticsDisabled`. Retries 0-3 (browser 0-2); browser at most once a
  minute; `sessionReplay`/`collectRumData` browser only; variable names
  `[A-Za-z_][A-Za-z0-9_]*`, not `_AUTH_*`.
- Names are not unique on the server; the operator still refuses to create a
  second check with an existing name (`SyntheticExists`), and adopt needs
  exactly one match.

## StatusPage

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: StatusPage
metadata:
  name: public-status
spec:
  configRef:
    name: openobserve-account
  name: Acme status
  visibility: draft             # draft | public | password
  # passwordSecretRef: {name: status-pw, key: password}   # exactly when visibility is password; Secret labelled openobserve.ai/status-page-password=true
  branding: {brandName: Acme, accentColor: "#1a2b3c"}     # logoImage/faviconImage: base64, <= 256 KiB, Enterprise
  display: {noindex: true, showUptimePercent: true, showTimelineBars: true, showResponseTime: false}
  confirmFailures: 2            # 1-10
  confirmRecovery: 2
  components:                   # display order
    - name: API                 # unique; renaming starts the component's history again
      syntheticRefs: [homepage] # Synthetic resources in this namespace
    - name: Docs
      syntheticIds: [2zK1abc]   # checks the operator does not manage
```

- Needs OpenObserve v1.1.0+ with synthetics on; otherwise `SyntheticsDisabled`.
- A component waits (`ChildNotReady`) until each `syntheticRefs` Synthetic has
  synced its current generation; a Synthetic blocked by `SyntheticsDisabled` or
  `EnterpriseRequired` passes its reason on. Before a write each check is read
  from the page's server by ID and must carry the Synthetic's name (and pinned
  folder), so one whose `Config` was re-pointed but not re-synced waits too.
- The password is sent only when the Secret's uid, resourceVersion or the key
  changes (or the server lost it), checked every 2 minutes even with resync
  off while the page is synced or blocked on its Secret (a failed sync retries with backoff); status records only that version and key.
  A password changed in the UI is not detected.
- A `syntheticRefs` Synthetic whose `Config` names another server, or whose
  organization differs, is refused (`InvalidReference`).
- A published page is never edited in place: any difference sets it to
  `draft` (visibility-only write, confirmed by a read), writes the settings and
  password, then the components, reads everything back, rereads the resource
  and Secret, and only then publishes it. Any failure leaves it `draft` and not
  `Ready`; a published page is offline for a few seconds while it changes. A
  rotated password is confirmed cleared, then set.
- When a spec or Secret change is known but cannot be applied (unresolved
  components, unusable or unlabelled Secret), the page goes to `draft` (event
  `Restricted`). A `Config` moved to another server or organization reports
  `ServerChanged` and writes nothing.
- The spec is the whole page: unset settings go back to their defaults and
  unlisted components are deleted at each resync, except `confirmAfterSecs`,
  which OpenObserve cannot unset once set.
- Errors keep only the HTTP status, a classification and fixed text, never
  OpenObserve's reply; the reply to a write carrying the password is never
  read. A read that is another page, or lacks its visibility, password state or
  components, is an error and nothing is written.
- On an open source server the logo and favicon are dropped: the page reports
  `EnterpriseRequired` naming the field, the rest stays synced. A dropped
  image is never drift; after an upgrade it is written with the next spec
  change.
- `status.publicURL` is `<endpoint>/status/<slug>` while the page is public or
  password, and empty while it is draft. Same-name pages need
  `spec.adopt: true` (`StatusPageExists`). Deleting the page releases its
  custom domains.
