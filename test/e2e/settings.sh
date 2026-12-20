#!/usr/bin/env bash
# Optional alert settings, template kinds, folders, streams, saved views and drift correction, checked against the
# OpenObserve API: every field a spec sets reaches the server or is reported as FieldsDropped, a field the spec
# leaves unset keeps the value set in the UI (through the API) across an operator update, a non-empty Folder is
# not deleted, an existing stream or view is not taken over without adopt, and a change made in OpenObserve is
# undone by the next resync (the suite runs the operator with RESYNC_INTERVAL_SECONDS=60).
# Usage: settings.sh PORT USER PASSWORD NAMESPACE
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4"
rc=0
api() { curl -sS -u "${user}:${pass}" -H 'Content-Type: application/json' "$@"; }
url() { echo "http://127.0.0.1:${port}$1"; }
ok() { echo "ok      $*"; }
bad() { echo "FAIL    $*"; rc=1; }

# expect LABEL JSON JQ WANT: the jq expression over JSON must print WANT.
expect() {
  local got
  got=$(jq -c "$3" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$4" ]]; then ok "$1 = $got"; else bad "$1 = $got, want $4"; fi
}

# wait_synced RESOURCE: the latest generation is observed and Ready.
wait_synced() {
  local res="$1" gen obs
  for _ in $(seq 1 60); do
    gen=$(kubectl -n "$ns" get "$res" -o jsonpath='{.metadata.generation}')
    obs=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.observedGeneration}')
    if [[ "$gen" == "$obs" ]] && kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=1s >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "  ${res} did not sync generation ${gen} (observed ${obs})"
  return 1
}

alert_json() { api "$(url "/api/v2/default/alerts/$(kubectl -n "$ns" get "alert/$1" -o jsonpath='{.status.openobserveId}')")"; }

# cond RESOURCE TYPE FIELD: a field (status, reason or message) of one of the resource's conditions.
cond() { kubectl -n "$ns" get "$1" -o jsonpath="{.status.conditions[?(@.type==\"$2\")].$3}" 2>/dev/null || true; }

# wait_reason RESOURCE REASON: polls every 2s for up to a minute until the Ready reason is REASON.
wait_reason() {
  local got=""
  for _ in $(seq 1 30); do
    got=$(cond "$1" Ready reason)
    [[ "$got" == "$2" ]] && return 0
    sleep 2
  done
  echo "  $1 Ready reason ${got:-none}, want $2"
  return 1
}

stream_json() { api "$(url "/api/default/streams/$1/schema?type=${2:-logs}")"; }

echo "-- set fields reach the server"
a=$(alert_json scheduled-sql-settings-alert)
expect "template" "$a" .template '"http-critical-alert"'
expect "pending_period_sec" "$a" .pending_period_sec 300
expect "notify_on_recovery" "$a" .notify_on_recovery true
expect "recovery_destinations" "$a" .recovery_destinations '["webhook-alert-dest"]'
expect "keep_firing_for" "$a" .keep_firing_for 600
expect "suppress_repeats" "$a" .suppress_repeats true
if [[ "$(jq -c .warning_destinations <<<"$a")" == null ]]; then
  # Servers older than v1.3.0-rc1 accept the field and drop it, as the Terraform provider documents.
  echo "DIFF    warning_destinations dropped by this server (needs OpenObserve v1.3.0-rc1 or later)"
else
  expect "warning_destinations" "$a" .warning_destinations '["webhook-alert-dest"]'
fi
expect "runbook_url" "$a" .runbook_url '"https://runbooks.example.com/error-rate"'
expect "priority" "$a" .priority 2
expect "tags" "$a" '.tags | sort' '["env:prod","team:platform"]'
expect "trigger_condition.warning_threshold" "$a" .trigger_condition.warning_threshold 50
expect "trigger_condition.notify_on_warning" "$a" .trigger_condition.notify_on_warning true
a=$(alert_json scheduled-promql-rule-mode-alert)
expect "rule mode: promql_rule_mode" "$a" .query_condition.promql_rule_mode true
expect "rule mode: promql_multi_alert" "$a" .query_condition.promql_multi_alert true
expect "rule mode: no promql_condition" "$a" .query_condition.promql_condition null
expect "rule mode: pending_period_sec" "$a" .pending_period_sec 120
a=$(alert_json scheduled-custom-multi-alert)
expect "aggregation.warning_value is 50" "$a" '.query_condition.aggregation.warning_value == 50' true
expect "aggregation.multi_alert" "$a" .query_condition.aggregation.multi_alert true
t=$(api "$(url /api/default/alerts/templates/http-content-template)")
expect "template kind content" "$t" .kind '"content"'
t=$(api "$(url /api/default/alerts/templates/sns-alert-notification)")
expect "template type sns" "$t" .type '"sns"'

echo "-- settings the server did not keep are reported, not failed"
res=alert/scheduled-sql-settings-alert
if [[ "$(jq -c .warning_destinations <<<"$(alert_json scheduled-sql-settings-alert)")" == null ]]; then
  if [[ "$(cond "$res" FieldsDropped status)" == True && "$(cond "$res" FieldsDropped message)" == *spec.warningDestinations* ]]; then
    ok "FieldsDropped=True names spec.warningDestinations, which this server dropped"
  else
    bad "FieldsDropped is $(cond "$res" FieldsDropped status) '$(cond "$res" FieldsDropped message)', want True naming spec.warningDestinations"
  fi
  if kubectl -n "$ns" get events --field-selector reason=FieldsDropped,involvedObject.name=scheduled-sql-settings-alert -o name | grep -q .; then
    ok "Warning event FieldsDropped recorded"
  else
    bad "no FieldsDropped event for scheduled-sql-settings-alert"
  fi
else
  expect "FieldsDropped on a server that keeps every field" "\"$(cond "$res" FieldsDropped status)\"" . '"False"'
fi
expect "dropped fields do not fail the sync" "\"$(cond "$res" Ready status)\"" . '"True"'
expect "FieldsDropped=False when everything is stored" "\"$(cond alert/scheduled-promql-rule-mode-alert FieldsDropped reason)\"" . '"AllFieldsStored"'

echo "-- streams: created, adopted, refused, updated"
st=$(stream_json k8s_app_logs)
expect "created stream retention" "$st" .settings.data_retention 14
expect "created stream max_query_range" "$st" .settings.max_query_range 168
expect "created stream full_text_search_keys" "$st" '.settings.full_text_search_keys | sort' '["body","message"]'
expect "created stream index_fields (beside bloom filter fields)" "$st" '.settings.index_fields - .settings.bloom_filter_fields' '["level"]'
expect "created stream bloom_filter_fields" "$st" .settings.bloom_filter_fields '["trace_id"]'
expect "created stream partition keys" "$st" '[.settings.partition_keys | if type == "object" then .[] else .[] end | select(.disabled != true) | .field] | sort' '["k8s_namespace_name","k8s_pod_name"]'
expect "created stream not adopted" "\"$(kubectl -n "$ns" get stream.openobserve.ai/k8s-app-logs -o jsonpath='{.status.adopted}')\"" . '""'
st=$(stream_json app_logs)
expect "adopted stream retention" "$st" .settings.data_retention 30
expect "adopted stream full_text_search_keys" "$st" .settings.full_text_search_keys '["message"]'
expect "adopted stream status" "\"$(kubectl -n "$ns" get stream.openobserve.ai/app-logs -o jsonpath='{.status.adopted}')\"" . '"true"'
before=$(stream_json testlogs | jq -c .settings)
kubectl -n "$ns" apply -f - >/dev/null <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: Stream
metadata:
  name: testlogs-not-adopted
spec:
  configRef:
    name: openobserve-account
  name: testlogs
  streamType: logs
  dataRetentionDays: 2
YAML
if wait_reason stream.openobserve.ai/testlogs-not-adopted StreamExists; then ok "existing stream testlogs refused with StreamExists"; else bad "existing stream testlogs not refused"; fi
expect "refused stream settings unchanged" "$(stream_json testlogs | jq -c .settings)" . "$before"
kubectl -n "$ns" delete stream.openobserve.ai/testlogs-not-adopted --wait=true --timeout=60s >/dev/null
if [[ "$(stream_json testlogs | jq -r .name)" == testlogs ]]; then ok "deleting the refused resource left testlogs"; else bad "testlogs is gone"; fi
if kubectl -n "$ns" apply -f - >/dev/null 2>&1 <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: Stream
metadata:
  name: bad-name
spec:
  configRef:
    name: openobserve-account
  name: app-logs-x
  streamType: logs
YAML
then bad "a stream name OpenObserve would rewrite was accepted"; kubectl -n "$ns" delete stream.openobserve.ai/bad-name >/dev/null; else ok "a stream name OpenObserve would rewrite is refused"; fi
res=stream.openobserve.ai/k8s-app-logs
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"dataRetentionDays":21,"indexFields":[]}}' >/dev/null
wait_synced "$res" || rc=1
st=$(stream_json k8s_app_logs)
expect "stream update: retention" "$st" .settings.data_retention 21
# Newer servers keep every bloom filter field in index_fields as well.
expect "stream update: index_fields cleared but for bloom filter fields" "$st" '(.settings.index_fields // []) - (.settings.bloom_filter_fields // [])' '[]'
expect "stream update: full_text_search_keys kept" "$st" '.settings.full_text_search_keys | sort' '["body","message"]'
if kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"name":"renamed"}}' >/dev/null 2>&1; then
  bad "stream spec.name change was accepted"
else
  ok "stream spec.name change refused"
fi

echo "-- saved views: created, renamed in place, refused, deleted"
res=savedview.openobserve.ai/error-logs-view
vid=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.viewId}')
v=$(api "$(url "/api/default/savedviews/${vid}")")
expect "saved view name" "$v" .view_name '"Error logs"'
expect "saved view data" "$v" .data.data.query "\"level = 'error'\""
if [[ "$(jq -r '.view_type // "none"' <<<"$v")" == none ]]; then
  echo "DIFF    this server has no saved view types (stored without view_type)"
else
  expect "saved view type" "$v" .view_type '"logs"'
fi
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"name":"Error logs (edited)"}}' >/dev/null
wait_synced "$res" || rc=1
expect "saved view rename kept the id" "\"$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.viewId}')\"" . "\"${vid}\""
expect "saved view renamed on the server" "$(api "$(url "/api/default/savedviews/${vid}")")" .view_name '"Error logs (edited)"'
kubectl -n "$ns" apply -f - >/dev/null <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: SavedView
metadata:
  name: duplicate-view
spec:
  configRef:
    name: openobserve-account
  name: ERROR LOGS (EDITED)
  data: {query: "x"}
YAML
if wait_reason savedview.openobserve.ai/duplicate-view SavedViewExists; then ok "same-name view refused with SavedViewExists"; else bad "same-name view not refused"; fi
kubectl -n "$ns" delete savedview.openobserve.ai/duplicate-view --wait=true --timeout=60s >/dev/null
expect "refused view left the original" "$(api "$(url "/api/default/savedviews/${vid}")")" .view_id "\"${vid}\""

echo "-- a value set in the UI survives an operator update when the spec leaves it unset"
res=alert/scheduled-sql-logs-alert
id=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.openobserveId}')
folder=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.folderId}')
ui=$(api "$(url "/api/v2/default/alerts/${id}")" | jq -c 'del(.id, .owner, .last_triggered_at, .last_satisfied_at, .updated_at, .last_edited_by)
  | .priority = 4 | .tags = ["ui-set"] | .runbook_url = "https://ui.example.com/runbook" | .pending_period_sec = 60')
api -X PUT "$(url "/api/v2/default/alerts/${id}?folder=${folder}")" -d "$ui" >/dev/null
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"edited after a UI change"}}' >/dev/null
wait_synced "$res" || rc=1
a=$(api "$(url "/api/v2/default/alerts/${id}")")
expect "operator update applied (description)" "$a" .description '"edited after a UI change"'
expect "UI priority kept" "$a" .priority 4
expect "UI tags kept" "$a" .tags '["ui-set"]'
expect "UI runbook_url kept" "$a" .runbook_url '"https://ui.example.com/runbook"'
expect "UI pending_period_sec kept" "$a" .pending_period_sec 60

res=alerttemplate/http-content-template
kubectl -n "$ns" patch "$res" --type=json -p '[{"op":"remove","path":"/spec/kind"},{"op":"replace","path":"/spec/body","value":"{\"title\": \"{alert_name} (edited)\"}"}]' >/dev/null
wait_synced "$res" || rc=1
t=$(api "$(url /api/default/alerts/templates/http-content-template)")
expect "template edited" "$t" '.body | fromjson | .title' '"{alert_name} (edited)"'
expect "template kind kept when spec.kind is removed" "$t" .kind '"content"'

res=folder.openobserve.ai/team-dashboards-folder
fid=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.folderId}')
api -X PUT "$(url "/api/v2/default/folders/dashboards/${fid}")" \
  -d '{"name":"Team dashboards","description":"Dashboards owned by the platform team","icon":"o2:redis"}' >/dev/null
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"edited after a UI icon change"}}' >/dev/null
wait_synced "$res" || rc=1
f=$(api "$(url "/api/v2/default/folders/dashboards/${fid}")")
expect "folder description updated" "$f" .description '"edited after a UI icon change"'
expect "UI folder icon kept" "$f" .icon '"o2:redis"'
f=$(api "$(url "/api/v2/default/folders/alerts/$(kubectl -n "$ns" get folder.openobserve.ai/test-alerts-folder -o jsonpath='{.status.folderId}')")")
expect "spec folder icon set" "$f" .icon '"🚨"'

echo "-- a Folder that still holds alerts is not deleted"
kubectl -n "$ns" delete folder.openobserve.ai/test-alerts-folder --wait=false >/dev/null
reason=""
for _ in $(seq 1 30); do
  reason=$(kubectl -n "$ns" get folder.openobserve.ai/test-alerts-folder -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)
  [[ "$reason" == FolderNotEmpty ]] && break
  sleep 2
done
if [[ "$reason" == FolderNotEmpty ]]; then ok "Folder test_alerts: Ready=False FolderNotEmpty while it holds alerts"; else bad "Folder test_alerts reason ${reason:-none}, want FolderNotEmpty"; fi
if api "$(url /api/v2/default/folders/alerts)" | jq -e '[.list[] | select(.name == "test_alerts")] | length == 1' >/dev/null; then
  ok "folder test_alerts still on the server"
else
  bad "folder test_alerts was deleted although it holds alerts"
fi

echo "-- drift correction undoes a change made in OpenObserve"
api -X PUT "$(url "/api/default/streams/k8s_app_logs/settings?type=logs")" -d '{"data_retention":99}' >/dev/null
tpl=$(api "$(url /api/default/alerts/templates/http-critical-alert)")
want=$(jq -r .body <<<"$tpl")
api -X PUT "$(url /api/default/alerts/templates/http-critical-alert)" -d "$(jq -c '.body = "{\"drifted\":true}"' <<<"$tpl")" >/dev/null
restored=""
for i in $(seq 1 40); do
  sleep 5
  got=$(api "$(url /api/default/alerts/templates/http-critical-alert)" | jq -r .body)
  if [[ "$got" == "$want" ]]; then restored="${i}"; break; fi
done
if [[ -n "$restored" ]]; then ok "template body restored by the resync after $((restored * 5))s"; else bad "template body still drifted after 200s"; fi
restored=""
for i in $(seq 1 24); do
  if [[ "$(stream_json k8s_app_logs | jq -r .settings.data_retention)" == 21 ]]; then restored="${i}"; break; fi
  sleep 5
done
if [[ -n "$restored" ]]; then ok "stream retention changed in OpenObserve restored by the resync"; else bad "stream retention still drifted"; fi

echo "-- stream deletion follows deletionPolicy"
kubectl -n "$ns" delete stream.openobserve.ai/app-logs --wait=true --timeout=60s >/dev/null
if [[ "$(stream_json app_logs | jq -r .name)" == app_logs ]]; then ok "Retain: app_logs kept after its resource was deleted"; else bad "Retain: app_logs was deleted"; fi
kubectl -n "$ns" delete stream.openobserve.ai/k8s-app-logs --wait=true --timeout=60s >/dev/null
gone=""
for i in $(seq 1 30); do
  if ! api "$(url /api/default/streams?type=logs)" | jq -e '[.list[]? | select(.name == "k8s_app_logs")] | length > 0' >/dev/null; then gone=$i; break; fi
  sleep 2
done
if [[ -n "$gone" ]]; then ok "Delete: k8s_app_logs deleted with its resource"; else bad "Delete: k8s_app_logs still listed after 60s"; fi

exit "$rc"
