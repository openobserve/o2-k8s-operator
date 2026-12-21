# Saved view examples

A `SavedView` manages one saved view of the logs, traces or metrics explorer:
its name, type and content. The content (`spec.data`) is the search state the
UI saves; its layout is the UI's own, so copy it from a view saved in the UI
(`GET /api/{org}/savedviews/{view_id}`, field `data`).

| File | Type | Name in OpenObserve |
|------|------|---------------------|
| `error-logs-view.yaml` | `logs` | `Error logs` |

```bash
kubectl apply -f examples/savedviews/
kubectl -n o2operator get savedviews.openobserve.ai
```

## Behaviour

- `spec.viewType` and `spec.org` cannot be changed. Changing `spec.name`
  renames the view and keeps its ID.
- A view of the same type and name (ignoring case) that already exists is not
  touched: the resource reports `Ready=False` with reason `SavedViewExists`
  until you set `spec.adopt: true`.
- Deleting the resource deletes the view. A view deleted in the UI is created
  again on the next sync.
