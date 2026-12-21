# Identity kinds (opt-in)

`IngestionToken`, `OpenObserveServiceAccount`, `OpenObserveRole` and
`OpenObserveGroup` mint OpenObserve credentials and permissions for the whole
organization. Never suggest them as a default; they need two opt-ins.

1. The cluster admin enables them: Helm `config.identityKinds: [all]` (or kind
   names), manifests `O2_ENABLE_IDENTITY_KINDS` in the operator ConfigMap plus a
   restart. Any other value stops the operator at startup.
2. The `Config`'s credential owner adds the annotation
   `openobserve.ai/org-wide-kinds: identity` (a comma list).

Tokens go only to Secrets the operator creates and owns, which needs the Secret
write grant (Helm `rbac.secretsWrite=true` or `manifests/06-secrets-write.yaml`).
Whoever may create these kinds in a namespace can mint credentials with the
`Config`'s rights and read them from the Secrets.

## IngestionToken

- OSS, Enterprise, Cloud. Send data with basic auth: any username, the token as
  password.
- **No delete API.** Deleting the resource disables the token ("disabled, not
  deleted: OpenObserve has no delete API") and the name stays taken forever: a
  new resource with it reports `IngestionTokenExists` until `spec.adopt: true`
  (adopting with `enabled: true` re-enables it). Cycle with a new name.
- Deletion waits while the `Config` is not `Ready`; only a deleted `Config` or
  credentials Secret lets it go undisabled (`Warning` event `TokenNotDisabled`).
- `name` and `description` are immutable; `enabled` changes in place. The
  built-in `default` token needs `adopt` (`DefaultToken`).

## OpenObserveServiceAccount

- The Secret holds `username` (lowercased email) and `token`: with the default
  keys it is a ready `Config` credentials Secret (`credentialsSecretRef.key: token`).
- `rotateToken` is a counter: raise it to rotate; the old token stops at once.
- The `Config`'s own account is refused (`SelfReference`), on delete too: the
  finalizer stays until the `Config` uses another account. `email` is immutable.
- `customRoles` needs Enterprise with OpenFGA (`EnterpriseRequired` on OSS,
  checked before anything is created; `FeatureDisabled` without OpenFGA).
- Delete removes the account and revokes the token; it waits while the
  `Config` is not `Ready`.

## OpenObserveRole and OpenObserveGroup

- Enterprise with OpenFGA (`O2_OPENFGA_ENABLED=true`) only.
- Names: `^[a-zA-Z0-9_]+$`, immutable; built-in role names (`admin`, ...) refused.
- Role `permissions[]`: `object` is a type (`stream` = every stream) or
  `type:name`; `permission` is `AllowAll|AllowGet|AllowList|AllowPost|AllowPut|AllowDelete`.
- `users` (role and group) is owned when set, untouched when unset. Writes are
  deltas; emails compared ignoring case.
- Group `roles` + `roleRefs` (OpenObserveRole names in the namespace) are the
  whole role list (`status.resolvedRoles`).

## Reasons

| Reason | Meaning |
|---|---|
| `KindDisabled` | The kind is off in this operator; nothing is sent. Re-enable it to clean up, or remove the finalizer by hand (the server object stays) |
| `OrgWideNotAllowed` | The `Config` lacks `openobserve.ai/org-wide-kinds: identity` |
| `SecretWriteForbidden` | No Secret write grant; nothing was created |
| `SecretNotOwned` | `tokenSecretRef` names a Secret the operator did not create |
| `IngestionTokenExists` / `ServiceAccountExists` / `RoleExists` / `GroupExists` | The name exists; set `spec.adopt: true` |
| `DefaultToken` | The organization's default ingestion token; needs `adopt` |
| `SelfReference` | The service account is the `Config`'s own account |
| `TokenUnavailable` | OpenObserve did not return the service account's token, so `tokenSecretRef` was not written; raise `spec.rotateToken` to issue one |
| `SystemAccount` | OpenObserve's system service accounts cannot be managed |
| `RoleRefNotReady` | A group's `roleRefs` names a role that is missing or not synced |
| `EnterpriseRequired` / `FeatureDisabled` | Roles, groups and `customRoles` need Enterprise with OpenFGA |
