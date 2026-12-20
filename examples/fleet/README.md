# Fleet examples (opt-in, Enterprise v1.2.0 with fleet management on)

| File | What it shows |
|------|---------------|
| `fleet-config.yaml` | A consenting Config and a collector configuration, validated and published as version 1 |
| `fleet.yaml` | A fleet running the latest version of that configuration |
| `fleet-token.yaml` | An enrollment token for the fleet, written to a Secret the operator owns |

Apply in that order; delete the token, then the fleet, then the configuration.
See [Organization and fleet kinds](../../docs/guides/org-kinds.md).
