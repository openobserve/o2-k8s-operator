# Enterprise kinds

Seven kinds need OpenObserve Enterprise (or Cloud). Against an open source
server each reports `Ready=False` with reason `EnterpriseRequired` and writes
nothing; with the feature switched off on an Enterprise server the reason is
`FeatureDisabled`. Each is adopted only with `spec.adopt: true`.

## AnomalyAlert

- A detector trained on `trainingWindowDays` of a stream's history. Create it
  with `enabled: false`: a disabled detector is neither trained nor run, so it
  costs no compute until you enable it.
- Query by `filters` (ANDed; none means every row) or `customSql` (bucket with
  `histogram(_timestamp, '<histogramInterval>')`, one numeric column named by
  `detectionFunctionField`). `count` reads no field; every other function needs
  one.
- `histogramInterval` must divide 2001-01-01T00:00:00Z: `5m`, `10m`, `15m`,
  `30m`, `1h`, `2h`, `3h`, `4h`, `6h`, `12h`, `1d` do; `7m` and `5h` do not.
- `bandWidth` (1-10) or `alertBudgetPerDay`, not both. `streamName` and
  `streamType` cannot change.

## Downtime

- `schedule.repeat: none` runs from `startsAt` to `endsAt` (1 minute to 7
  days); `daily`/`weekly` need `startTimeLocal` (HH:MM in `timezone`) and
  `durationSecs` (and `weekdays` 1-7 for weekly).
- A target without `folderIds`, `folderNames`, `ids`, `alertRefs` or `tags`
  covers every item of its module. Keep targets narrow: name the folders
  (`folderNames`, which must exist) or the Alert resources (`alertRefs`).
- Deleting cancels an active or scheduled window, then deletes it. A started
  downtime changes only its end (`DowntimeStarted`); an ended one is history.

## RegexPattern and StreamPatternAssociation

- The pattern is Hyperscan syntax (no backreferences or lookaround). Only the
  expression changes in place; `name` and `description` are fixed.
- An association applies one pattern (`patternRef` to a RegexPattern resource,
  or `patternId`) to one field of an existing stream: `Redact`, `Hash`,
  `DropField` or `Detect`, `AtIngestion`, `AtSearch` or `Both`.
- Delete associations before their pattern; a pattern in use waits
  (`PatternInUse`).

## OncallTeam and OncallOwnershipRule

- `members` is the whole roster (unlisted members are removed). A person is an
  `email` or `emailFrom: {name, key}` of a Secret in the same namespace; every
  member must be a user of the organization.
- `schedule`, `escalationPolicy` and `channel` replace the server's when set
  and are left alone when unset. Shift lengths are Go durations (`168h`).
  Steps name rotations by the `id`s you give them.
- An ownership rule claims dimension values (lowercase; `db-*` claims a
  prefix; a bare `*` is refused) for a team by `teamRef` or `teamId`. Only one
  rule may claim a path. Deleting a team deletes its rules.
- The org-wide routing configuration (default team) is not managed.

## IncidentIntegration

- Needs `O2_INCIDENTS_ENABLED=true`. With `tokenSecretRef` the operator writes
  `token` and `url` (the events path, relative to the endpoint) to a Secret it
  creates and owns; it refuses a Secret it did not create (`SecretNotOwned`).
- Writing Secrets is off by default: enable it with Helm `rbac.secretsWrite=true`
  or `manifests/06-secrets-write.yaml` (`deploy.sh --enable-secret-write`).
  Without it the resource reports `SecretWriteForbidden` and creates nothing.
- Raise `rotateToken` to issue a new token; the old one stops at once.
- `sourceType` and `config` are fixed; `default` is the built-in integration.

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: IncidentIntegration
metadata:
  name: grafana-incidents
spec:
  configRef: {name: openobserve-enterprise}
  name: grafana-incidents
  sourceType: grafana
  tokenSecretRef: {name: grafana-incidents-token}
```

## StatusPageDomain

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: StatusPageDomain
metadata:
  name: status-acme-com
spec:
  configRef:
    name: openobserve-enterprise
  statusPageRef: public-status  # or statusPageId; exactly one; immutable
  domain: status.acme.com       # lowercase, a dot, no trailing dot; immutable
```

- Publish `status.dnsRecord` (TXT `_o2-verify.<domain>` in proxy TLS mode,
  CNAME with built-in TLS). Until OpenObserve finds it, `Ready=False`
  `AwaitingDNS`; `Synced` is true once the claim exists.
- The operator verifies a pending or failed claim every 15 minutes, which also
  keeps it from expiring; a verified claim is only read.
- A claim that is gone, whose page was replaced (once that page has synced),
  or whose Config moved to another server or organization is claimed again
  (`DomainReclaimed` event): publish the record in `status.dnsRecord`. A claim
  missing from the list is read by its ID first, so a lagging list keeps it.
- `DomainExists` with another page's claim cannot be fixed with `adopt`:
  release that claim or point the resource at that page.
- Custom domains off: `FeatureDisabled` (`ZO_STATUS_PAGE_DOMAIN_TLS` unset, a
  Cloud region without them, or no paid Cloud plan). At most 20 claims per
  organization.
