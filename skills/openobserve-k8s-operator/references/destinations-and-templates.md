# Destinations and templates

Source of truth: `internal/webhook/destination_webhook.go`,
`alerttemplate_webhook.go`; verified files: `examples/destinations/`,
`examples/alerttemplates/`.

## AlertTemplate

```yaml
apiVersion: openobserve.ai/v1alpha1
kind: AlertTemplate
metadata:
  name: slack-template
  namespace: team-a
spec:
  configRef:
    name: openobserve-account
  name: slack-template         # immutable; at most 255 chars
  type: http                   # http | email | sns
  kind: custom                 # optional: custom | content; unset keeps the server's kind
  title: "Alert: {alert_name}" # required for email (subject); at most 500 chars
  body: |
    {"text": "{alert_name} fired on {stream_name}: {alert_count} rows"}
```

- Placeholders are `{name}`, filled by OpenObserve at send time: `{org_name}`,
  `{stream_type}`, `{stream_name}`, `{alert_name}`, `{alert_type}`,
  `{alert_period}`, `{alert_operator}`, `{alert_threshold}`, `{alert_count}`,
  `{alert_agg_value}`, `{alert_start_time}`, `{alert_end_time}`,
  `{alert_trigger_time}`, `{alert_trigger_time_str}`, `{alert_url}`, `{rows}`.
  Any `contextAttributes` key of the alert also works; others such as
  `{severity}` are empty unless the alert defines them.
- An `http` body is the request payload: write valid JSON and quote
  placeholders used as strings.
- `kind: content` treats `body` as a content spec (a JSON object with a
  `title`) rendered per destination; `custom` sends it as written. Needs server
  v1.0.0+.
- Built-in templates `prebuilt_slack` and `prebuilt_email` exist on the server
  and need no resource.
- Cannot be deleted while a `Destination` uses it
  (`Template is in use by destination '...' in namespace '...'`).

## Destination

Two categories; the operator records which in `status.destinationCategory`.

**Alert destination** (no `destinationTypeName`, `template` required):

| `type` | Needs |
|---|---|
| `http` | `url`; `method` `post`, `put` or `get`; optional `headers` |
| `email` | `emails`, all users of the organization, and SMTP configured on the server |
| `sns` | `awsRegion`, `snsTopicArn`, `actionId` |

The template must exist: `Alert template '...' does not exist in organization '...'`.

**Pipeline destination** (`type: http`, `destinationTypeName` set, no `template`
— `Pipeline destinations cannot have a template`):

| `destinationTypeName` | `outputFormat` | Required |
|---|---|---|
| `openobserve` | `json` | `Authorization` header starting `Basic ` |
| `splunk` | `nestedevent` | `Authorization` header starting `Splunk ` |
| `elasticsearch` | `{esbulk: {index: ...}}` | |
| `datadog` | `json` | `DD-API-KEY` header; `ddsource` and `ddtags` in `metadata` |
| `dynatrace` | `json` | `Authorization` header starting `Api-Token ` |
| `newrelic` | `json` | `Api-Key` header |
| `custom` | `json` or `nestedevent` | |

Pipeline destinations need OpenObserve Enterprise or Cloud; an open source
server refuses them. A `Pipeline` sends to one from a `remote_stream` node's
`destination_name`.

**Header values from Secrets** (`headersFrom`, `http` destinations only; see
`examples/destinations/http-alert-destination-headers-from.yaml`):

```yaml
  headers:
    Content-Type: application/json
  headersFrom:
    - name: Authorization          # an HTTP token; at most 64 entries
      valueFrom:
        name: webhook-alert-headers  # Secret in the destination's namespace
        key: authorization
```

- The Secret must carry the label `openobserve.ai/destination-headers=true`;
  the operator reads it uncached, by name, in the destination's namespace only.
  The label is the only eligibility check, so label only Secrets made for
  destination headers.
- A missing, unreadable or unlabelled Secret, a missing key, or a value that is
  shorter than 8 bytes, not UTF-8, over 8 KiB or holds a control character
  (CR, LF, tab) gives `Ready=False` reason `SecretError` naming the Secret and
  key; nothing is sent.
- The webhook refuses a name listed twice, a name also in `headers` (both
  compared in any letter case), a name that is not an HTTP token, and
  `headersFrom` on `email` or `sns` destinations.
- A pipeline destination's required header (`Authorization`, `DD-API-KEY`,
  `Api-Key`) may come from `headersFrom`; the operator then checks that an
  `Authorization` value starts with the prefix (`Basic `, `Splunk `,
  `Api-Token `) and that the value holds a credential that is not only spaces
  (`SecretError` otherwise).
- After a successful sync the operator rereads the Secrets within 5 minutes,
  and no later than the next resync, and writes the destination when the
  server's headers differ, so a rotated key is picked up; a failed sync uses
  the usual error backoff, which delays the rotation until syncing works.
  Values never appear in status, events or logs. For such a destination no
  reply text from OpenObserve is kept anywhere: errors read like
  `OpenObserve refused the request (status 400); the reply is not kept, ...`,
  so check the server's own logs for its message.

Email and SNS destinations must be alert destinations. `spec.name` is
immutable. A destination cannot be deleted while an `Alert` on the same
server and organization uses it (`Destination is in use by alert '...' in
namespace '...'`), or while `Pipeline`s last written there send to it
(`Destination is in use by N pipeline(s) ...`, the count only). Updates keep
the server's `output_format`, `destination_type_name` and `metadata` when the
resource does not set them.

