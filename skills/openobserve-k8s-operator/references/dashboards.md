# Dashboards

Source of truth: `internal/webhook/dashboard_webhook.go`,
`internal/controller/dashboard_controller.go`; verified files:
`examples/dashboards/` (all five).

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: Dashboard
metadata:
  name: service-overview
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  title: Service overview        # unique per folder; same title in the folder is adopted on create
  folderName: default            # created if missing; changing it moves the dashboard
  dashboard:
    version: 8
    tabs:
      - tabId: default
        name: Main
        panels: []
    variables: {}
    defaultDatetimeDuration: {}
```

The fastest correct route: build the dashboard in the OpenObserve UI, export
the JSON, and paste it under `spec.dashboard` (YAML or JSON both work).

## What the webhook rejects

- The `Config` is not Ready
  (`OpenObserveConfig '...' is not ready - ensure the config is validated and ready before creating dashboards`).
- Missing `title` or `dashboard`, no tab, `tabs` not an array, a tab without
  `tabId` or `name`.
- A panel missing any of `id`, `type`, `title`, `description`, `config`,
  `queryType`, `queries`, `layout`, `htmlContent`, `markdownContent`,
  `customChartContent`. Empty strings and `{}` are fine; absent keys are not.
- A variable without `type` and `name`; a `query_values` variable without
  `query_data.stream`, `field` and `stream_type`.

Queries are not executed at admission.

## Types

Panels: `area`, `area-stacked`, `line`, `bar`, `h-bar`, `stacked`, `h-stacked`,
`pie`, `donut`, `metric`, `gauge`, `table`, `heatmap`, `geomap`, `maps`,
`sankey`, `scatter`, `html`, `markdown`, `custom_chart` (`dashboard4.yaml` has
one of each). Variables: `query_values`, `constant`, `textbox`, `custom`.

## Gotchas

- Quote keys `"x"`, `"y"`, `"z"` in layouts: unquoted `y` can be parsed as a boolean.
- Updates keep the dashboard ID. Deleting the resource deletes only the
  dashboard it created (`status.dashboardId`).
- A dashboard deleted by hand is recreated on the next spec change.
