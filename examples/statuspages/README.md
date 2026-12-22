# Status page examples

A `StatusPage` is a public page showing the state of synthetic checks, one row
(component) per group of checks. Status pages need OpenObserve v1.1.0 or later
with synthetics switched on (`ZO_SYNTHETICS_ENABLED`, on by default).

| File | What it shows |
|------|---------------|
| `draft-page.yaml` | A draft page with branding and one component showing the `example-homepage` Synthetic |
| `password-page.yaml` | A page published behind a password read from a Secret you create |

`password-page.yaml` names a Secret the examples do not ship, so no password is
known in advance. Create it, with the label that allows its use as a page
password, before applying:

```bash
kubectl -n o2operator create secret generic partner-status-password --from-literal=password="$(openssl rand -base64 24)"
kubectl -n o2operator label secret partner-status-password openobserve.ai/status-page-password=true
kubectl apply -f examples/synthetics/ -f examples/statuspages/
kubectl -n o2operator get statuspages.openobserve.ai
```

## Behaviour

- `syntheticRefs` name `Synthetic` resources in the page's namespace;
  `syntheticIds` name checks the operator does not manage. A component waits
  (`ChildNotReady`) until each referenced Synthetic is synced.
- Components are matched to the server's by name: renaming a component
  creates a new one, and its history starts again.
- `visibility: password` needs `passwordSecretRef`, naming a Secret labelled
  `openobserve.ai/status-page-password=true`; any other Secret is refused
  with `SecretError`. The password is sent only when the Secret changes, so a
  password changed in the UI is not detected.
- A published page is never edited in place: it is set to `draft`, edited,
  read back, and only then published again, so it is offline for a few
  seconds while it changes.
- `status.publicURL` is the page's address once it is published.
- Names are not unique in OpenObserve, but the operator does not take over a
  page with the same name: the resource reports `StatusPageExists` until
  `spec.adopt: true` is set.
