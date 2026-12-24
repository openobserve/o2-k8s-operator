# Destination examples

A `Destination` is either an alert destination, where alert notifications are
sent, or a pipeline destination, where a pipeline sends data. The operator
records which one in `status.destinationCategory`.

## Before you apply

- A `Config` named `openobserve-account` in namespace `o2operator` that is
  Ready, for organization `default`. See [configs](../configs/).
- The alert destinations use OpenObserve's built-in templates `prebuilt_slack`
  and `prebuilt_email`. To use your own, apply a template from
  [alerttemplates](../alerttemplates/) and set `template` to its `spec.name`.
- `email-alert-destination.yaml` needs SMTP configured in OpenObserve, and its
  recipients must be users of the organization.
- Edit URLs, headers and keys before applying a pipeline destination.

## Files

| File | Category | `type` | `destinationTypeName` |
|------|----------|--------|-----------------------|
| `http-alert-destination.yaml` | alert | `http` | |
| `http-alert-destination-headers-from.yaml` | alert | `http` | |
| `email-alert-destination.yaml` | alert | `email` | |
| `pipeline-custom-destination.yaml` | pipeline | `http` | `custom` |
| `pipeline-openobserve-destination.yaml` | pipeline | `http` | `openobserve` |
| `pipeline-splunk-destination.yaml` | pipeline | `http` | `splunk` |
| `pipeline-elasticsearch-destination.yaml` | pipeline | `http` | `elasticsearch` |
| `pipeline-datadog-destination.yaml` | pipeline | `http` | `datadog` |
| `pipeline-dynatrace-destination.yaml` | pipeline | `http` | `dynatrace` |
| `pipeline-newrelic-destination.yaml` | pipeline | `http` | `newrelic` |

```bash
kubectl apply -f examples/destinations/http-alert-destination.yaml
kubectl -n o2operator get destinations.openobserve.ai
```

The alert examples all notify `webhook-alert-dest` from
`http-alert-destination.yaml`.

## Alert destinations

- `type` is `http`, `email` or `sns`, with no `destinationTypeName`.
- `template` is required and must exist in the organization.
- `http` needs `url`; `method` is `post`, `put` or `get`.
- `email` needs `emails`.
- `sns` needs `awsRegion`, `snsTopicArn` and `actionId`.

## Pipeline destinations

- `type` is `http`, `destinationTypeName` is set, and there is no `template`.
- The webhook checks the output format, headers and metadata each service needs:

| `destinationTypeName` | `outputFormat` | Required |
|-----------------------|----------------|----------|
| `openobserve` | `json` | `Authorization` header starting with `Basic ` |
| `splunk` | `nestedevent` | `Authorization` header starting with `Splunk ` |
| `elasticsearch` | `{esbulk: {index: ...}}` | |
| `datadog` | `json` | `DD-API-KEY` header; `ddsource` and `ddtags` in `metadata` |
| `dynatrace` | `json` | `Authorization` header starting with `Api-Token ` |
| `newrelic` | `json` | `Api-Key` header |
| `custom` | `json` or `nestedevent` | |

## Header values from Secrets

`http-alert-destination-headers-from.yaml` takes `Authorization` and
`X-Api-Key` from a Secret it ships with. `headersFrom` is for `http`
destinations only, and the Secret must be in the destination's namespace with
the label `openobserve.ai/destination-headers=true`. A name must not repeat or
also be in `headers`, in any letter case. The operator rereads the Secret at
least every 5 minutes after a successful sync, and no later than the next
resync, and writes the new value after a rotation; while syncs fail they are
retried with the usual error backoff, so the rotation waits. Each value must be
8 bytes to 8 KiB. The
label is the only eligibility check, so label only Secrets made for
destination headers.

## Notes

- `spec.name` is the destination's name in OpenObserve and cannot be changed.
  To rename, create a new resource and delete the old one.
- A destination cannot be deleted while an `Alert`, or a `Pipeline` whose
  `remote_stream` node names it, uses it on the same server and organization.
  Delete those first.
- Pipeline destinations need OpenObserve Enterprise or Cloud; an open source
  server refuses them.
- Common rejections: `Alert template '...' does not exist in organization '...'`
  (create the template first) and `Email destinations require SMTP to be
  configured in OpenObserve`.

See also [pipelines](../pipelines/) and [alerts](../alerts/).
