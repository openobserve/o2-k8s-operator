# OpenObserve Kubernetes operator skill

A Claude skill for writing, reviewing, installing and debugging the
[OpenObserve Kubernetes operator](https://github.com/openobserve/o2-k8s-operator)'s
custom resources and its Helm chart.

Every rule comes from the operator's code and tests, or from the examples the
repository's end-to-end suite applies against a live OpenObserve.

## Installing

Every release attaches `openobserve-k8s-operator-skill.zip`, which holds this
directory with `SKILL.md` at the zip's root:

```bash
# For your user, available in every project
mkdir -p ~/.claude/skills/openobserve-k8s-operator
curl -fsSL -o /tmp/o2-skill.zip https://github.com/openobserve/o2-k8s-operator/releases/latest/download/openobserve-k8s-operator-skill.zip
unzip -o /tmp/o2-skill.zip -d ~/.claude/skills/openobserve-k8s-operator

# Or for one repository, shared with everyone who clones it
mkdir -p .claude/skills/openobserve-k8s-operator
unzip -o /tmp/o2-skill.zip -d .claude/skills/openobserve-k8s-operator
```

From a checkout of this repository:

```bash
# For your user, available in every project
mkdir -p ~/.claude/skills
cp -r skills/openobserve-k8s-operator ~/.claude/skills/

# Or for one repository, shared with everyone who clones it
mkdir -p .claude/skills
cp -r skills/openobserve-k8s-operator .claude/skills/
```

Claude loads `SKILL.md` when a task involves the operator, and pulls in the
reference files it needs. You can also invoke it by name.

## What is in it

```
openobserve-k8s-operator/
├── SKILL.md                          entry point: install, inventory, apply order, security
├── references/
│   ├── config-and-security.md        Config, endpoint allowlist, namespaces, TLS, RBAC, Helm facts
│   ├── alerts.md                     every query type and the fields each allows
│   ├── destinations-and-templates.md alert and pipeline destinations, templates, placeholders
│   ├── pipelines.md                  sources, nodes, edges, functions and their tests
│   ├── dashboards.md                 dashboard JSON, panels, variables
│   ├── folders.md                    Folder: types, adopt, icons, non-empty deletion
│   ├── streams-and-saved-views.md    Stream settings, adopt, deletionPolicy; SavedView data and adopt
│   ├── composites-slos-synthetics.md CompositeAlert expressions, SLO indicators and sloRef, Synthetic credentials, StatusPage
│   ├── enterprise.md                 AnomalyAlert, Downtime, RegexPattern + association, on-call team + ownership rule, IncidentIntegration, StatusPageDomain
│   ├── prometheus-rules.md           PrometheusRuleBinding
│   ├── errors.md                     webhook rejections and Ready=False reasons, with fixes
│   └── condition-reasons.md          every condition and event reason: meaning, retryable, fix (generated)
└── examples/
    ├── complete-stack/               Config -> folder -> template -> destinations -> function -> alerts -> pipelines -> dashboard -> stream -> saved view -> composite -> SLO -> synthetic -> status page -> Enterprise kinds
    ├── rejected/                     a Function the webhook must reject
    └── prometheus-rules/             a PrometheusRule and its binding
```

`examples/` is generated: `make docs` copies the files from the repository's
`examples/` (`scripts/sync-skill-examples.sh`), and CI fails if they drift. The
e2e suite applies those sources, except `configs/` (it writes its own Config)
and `prometheusrules/`. Apply `complete-stack/` in file order, after editing the
`Config`'s endpoint and Secret:

```bash
for f in examples/complete-stack/*.yaml; do kubectl apply -f "$f"; done
```

The alerts and pipelines query streams that must exist (`default`,
`cpu_usage_seconds_total`, `testlogs2`); send data first or change the names.

## Keeping it current

When the operator adds a kind, a field or a check:

1. Update the inventory in `SKILL.md` and the relevant `references/` file,
   including the exact rejection message in `references/errors.md`.
2. Add an example under the repository's `examples/`, make the e2e suite apply
   it, and list it in `scripts/sync-skill-examples.sh` if the skill should ship it.
3. Run `make docs`.
