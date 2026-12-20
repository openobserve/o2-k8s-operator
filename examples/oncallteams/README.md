# On-call examples (OpenObserve Enterprise v1.2.0 or later)

An `OncallTeam` holds a team's members, schedule, escalation policy and
channel; an `OncallOwnershipRule` routes the pages of alerts that match its
dimensions to the team.

| File | What it shows |
|------|---------------|
| `platform-team.yaml` | Two members on a weekly rotation, a P1 ladder, no team channel, and a rule claiming `service: checkout` |

```bash
kubectl apply -f examples/oncallteams/
kubectl -n o2operator get oncallteams.openobserve.ai,oncallownershiprules.openobserve.ai
```

Members must be users of the organization. A person can also be read from a
Secret: `emailFrom: {name: <secret>, key: <key>}`.
