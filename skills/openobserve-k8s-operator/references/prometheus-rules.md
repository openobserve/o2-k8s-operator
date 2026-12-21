# PrometheusRuleBinding

Source of truth: `pkg/promrule/`, `internal/controller/prometheusrulebinding_*.go`
and their tests; full field table in the repository's
`examples/prometheusrules/README.md`.

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: PrometheusRuleBinding
metadata:
  name: platform-alerts
  namespace: monitoring
spec:
  configRef:
    name: openobserve-account
  ruleSelector:
    matchLabels:
      openobserve.io/sync: "true"
  folder: Platform Alerts       # created if missing; default "default"
  destinations: [default-webhook]   # must exist
  defaults:
    period: 1m
    silence: 0m
  overrides:
    - alert: ExampleAlert
      silence: 30m
```

- Needs the `monitoring.coreos.com` `PrometheusRule` CRD. Rules are only read.
- Each alerting rule becomes one PromQL alert; `expr` is sent unchanged and
  every returned series fires. Recording rules are skipped. `for` -> pending
  period, group `interval` -> frequency (whole minutes), `severity` label ->
  priority, `summary` -> row template, `description` -> description,
  `runbook_url` -> runbook link, other labels and annotations -> context
  attributes. `$labels.x` and `$value` in templates become `{x}` and `{value}`;
  anything else (`humanize`, `if`) raises a `TranslationWarning` event and the
  alert is still created.
- Per-rule settings: annotations `openobserve_silence`, `openobserve_period`,
  `openobserve_frequency`, `openobserve_per_series_multi_alert`,
  `openobserve_dedup_fields`, `openobserve_notify_on_recovery`,
  `openobserve_priority`. Values are strings (quote `"true"`, `"2"`). Use the
  underscore names: Prometheus's legacy name validation rejects `.`, `/`, `-`
  and makes the whole PrometheusRule invalid. Precedence: binding `defaults`
  < rule annotation < binding `overrides[]`; `ruleAnnotations: Ignore` skips
  them.
- **Namespaces.** Without `namespaceSelector` a binding reads its own
  namespace. Selecting other namespaces requires the binding's namespace in the
  operator's `O2_PROMRULE_CROSS_NAMESPACE_BINDINGS` (Helm
  `config.promruleCrossNamespaceBindings`); otherwise `Ready=False`,
  `CrossNamespaceNotAllowed`, no changes, earlier alerts kept.
- **Ownership.** Managed alerts carry `managed-by:o2-operator`,
  `o2-binding:<cluster>/<ns>/<name>`, `o2-rule:`, `o2-hash:`, `o2-name:` tags
  and the Config's user as owner. Human-made alerts and UI clones are never
  touched. Two alerts with one rule's tags and name: neither is touched
  (`DuplicateIgnored`). A selector matching nothing deletes nothing
  (`NoRulesSelected`), and an organization change waits (`OrgChangeWaiting`)
  while the selector matches nothing or a rule fails to translate. Deleting the
  binding deletes its alerts.
- Several clusters into one organization: set `CLUSTER_NAME`
  (`config.clusterName`).
- No admission webhook: errors show only in `status` (`managedAlerts`,
  `failedRules`, `failures`) and events.
- Preview without a cluster: `o2 promrule render` from github.com/openobserve/o2-cli.
