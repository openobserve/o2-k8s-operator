# Folders

Source of truth: `api/v1/folder_types.go`, `internal/controller/folder_controller.go`,
`internal/webhook/folder_webhook.go`; verified file: `examples/folders/` (applied by
the e2e suite, including the non-empty deletion check).

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Folder
metadata:
  name: team-alerts
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  type: alerts           # dashboards | alerts | reports | synthetics | downtimes; immutable
  name: Team alerts      # renaming keeps the ID; "default" is refused
  description: Alerts owned by team A
  icon: "🚨"             # optional; "" removes; unset keeps the UI's icon
  adopt: false           # true takes over an existing folder of this type and name
```

- Alerts and dashboards still point at folders by `folderName`; a Folder simply
  makes the folder's description, icon and lifecycle declarative. Apply the
  Folder first.
- `Ready=False` reasons: `FolderExists` (same type and name already on the
  server; set `adopt: true` to manage it), `FolderNotEmpty` (deletion waits
  until the folder holds nothing; retried every minute).
- `spec.type` and `spec.org` are immutable (CRD rule).
- `synthetics` needs synthetics enabled; `reports` and `downtimes` need
  Enterprise.
