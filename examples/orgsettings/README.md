# OrgSettings example (opt-in org-wide kind)

`OrgSettings` is off until a cluster admin enables it (`O2_ENABLE_ORG_KINDS`, Helm
`config.orgKinds`), and its `Config` must carry `openobserve.ai/org-wide-kinds: org`.
See [Organization and fleet kinds](../../docs/guides/org-kinds.md).

| File | What it shows |
|------|---------------|
| `org-settings.yaml` | A consenting Config and OrgSettings in Observe mode: reads only, reports drift |
