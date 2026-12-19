#!/usr/bin/env bash
# Optional alert settings, template kinds, folders and drift correction, checked against the OpenObserve API:
# every field a spec sets reaches the server, a field the spec leaves unset keeps the value set in the UI (through
# the API) across an operator update, a non-empty Folder is not deleted, and a change made in OpenObserve is undone
# by the next resync (the suite runs the operator with RESYNC_INTERVAL_SECONDS=60).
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

exit "$rc"
