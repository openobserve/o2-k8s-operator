# Organization and fleet kinds (opt-in)

`OrgSettings`, `AlertCalibrationConfig`, `FleetSettings`, `OncallRoutingConfig` (singletons: one per organization)
and `FleetConfig`, `Fleet`, `FleetToken` (Enterprise v1.2.0 fleet management) change state every team shares.

## Before writing one

1. The operator must list the kind: `O2_ENABLE_ORG_KINDS` = `all` or a comma list (Helm `config.orgKinds`).
   Otherwise the webhook refuses it ("is an org-wide kind and is off") and existing objects report `KindDisabled`.
2. The `Config` must carry `openobserve.ai/org-wide-kinds: org` (comma list; `identity` is a separate token).
   Otherwise: webhook refusal naming the Config, or `OrgWideNotAllowed`. Never add it on someone else's Config.
3. Start with `managementPolicy: Observe` on a singleton: it only reads (a client that refuses non-GET methods),
   fills `status.observed` and sets `Drifted` with the differing fields. Switch to `Enforce` once the diff is right.
4. `FleetToken` writes a Secret: needs `rbac.secretsWrite=true` (or `manifests/06-secrets-write.yaml`),
   else `SecretWriteForbidden` before anything is created.

## Per kind

| Kind | Writes | On delete |
|---|---|---|
| `OrgSettings` | Only the fields set; the server merges, so UI-set fields the spec omits survive | Nothing |
| `AlertCalibrationConfig` | Every field (`enabled`, `frequencyMinutes` 60-43200, `windowMinutes` 1-129600) | Defaults only with `resetOnDelete: true` |
| `FleetSettings` | Every field; unset is the built-in default; `restrictedComponents` ignore case and `_` | Defaults only with `resetOnDelete: true` |
| `OncallRoutingConfig` | Exactly one of `defaultTeamRef` (an `OncallTeam` here), `defaultTeamId`, `defaultTeamName` | Clears the default team |
| `FleetConfig` | Validates, then publishes each `yaml` change as the next immutable version; a `yaml` still holding `REDACTED_BY_O2_EXPORT` is refused (`UnresolvedCredentials`) | Deletes; `ConfigInUse` while a fleet runs it |
| `Fleet` | Name, `settings` overrides, and the version of `fleetConfigRef`/`configId` it runs (starts a rollout) | Deletes; `FleetInUse` while it has collectors or live tokens |
| `FleetToken` | Token into an owned Secret; `rotateToken` revokes and issues `<name>-r<N>` | Revokes (no delete API; revoked tokens stay listed) |

Exported collector yaml (`o2 export`, `o2 fleet config get`) withholds credentials by classification: key names,
non-plain header values, URL passwords and credential query values, and the known settings of common components
(listed in `docs/resources/fleet_config.md`). An unknown or custom component's credential under an unrecognised name
is exported as it is: review the yaml before sharing it, and prefer `${env:...}` / `${file:...}` references.

Delete order: `OncallRoutingConfig` before its `OncallTeam`; `FleetToken` before its `Fleet`; `Fleet` before its
`FleetConfig`.

## One per organization

Key: the Config's endpoint (lowercased scheme and host, no trailing slash) plus the organization. A second object
for the same key in any namespace is refused by the webhook; the controller lets the older object win and the other
reports `DuplicateSingleton` without contacting the server.

## Editions

Open source supports `OrgSettings` only; the others report `EnterpriseRequired`. Enterprise with
`O2_ALERT_CALIBRATION_ENABLED=false` or `O2_FLEET_ENABLED=false` reports `FeatureDisabled`.
