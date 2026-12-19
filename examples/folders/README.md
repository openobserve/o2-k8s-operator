# Folder examples

A `Folder` manages one OpenObserve folder of dashboards, alerts, reports,
synthetics or downtimes: its name, description and icon. Other resources keep
naming folders with `folderName`; a folder created by a `Folder` is found by
that name like any other.

| File | Type | Name in OpenObserve |
|------|------|---------------------|
| `alerts-folder.yaml` | `alerts` | `test_alerts`, used by the alert examples |
| `dashboards-folder.yaml` | `dashboards` | `Team dashboards` |

```bash
kubectl apply -f examples/folders/
kubectl -n o2operator get folders.openobserve.ai
```

## Behaviour

- `spec.type` and `spec.org` cannot be changed. Changing `spec.name` renames the
  folder and keeps its ID.
- A folder with the same type and name that already exists is not touched:
  the resource reports `Ready=False` with reason `FolderExists` until you set
  `spec.adopt: true`.
- `spec.icon` unset keeps the folder's icon, so one picked in the UI survives;
  `""` removes it.
- Deleting the resource deletes the folder only once it is empty. While it
  still holds dashboards or alerts (or the server refuses for another type),
  the resource stays with `Ready=False`, reason `FolderNotEmpty`, and is retried
  every minute.
- `default` is the built-in folder and cannot be managed.
