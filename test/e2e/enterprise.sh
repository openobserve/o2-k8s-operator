#!/usr/bin/env bash
# The Enterprise kinds against a local OpenObserve Enterprise (every feature on, incidents enabled), checked against its
# API: the examples reach the server disabled and in the shape the spec gives, references resolve to server IDs, updates
# keep IDs, an existing object is not taken over without adopt, the incident token goes to an owned Secret and rotates,
# deletion follows the server's rules, and on the open source server every kind reports EnterpriseRequired.
# Usage: enterprise.sh PORT USER PASSWORD NAMESPACE   (PORT forwards to the Enterprise server)
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
port="$1" user="$2" pass="$3" ns="$4"
rc=0
api() { curl -sS -u "${user}:${pass}" -H 'Content-Type: application/json' "$@"; }
url() { echo "http://127.0.0.1:${port}$1"; }
code() { api -o /dev/null -w '%{http_code}' "$(url "$1")"; }
ok() { echo "ok      $*"; }
bad() { echo "FAIL    $*"; rc=1; }

# expect LABEL JSON JQ WANT: the jq expression over JSON must print WANT.
expect() {
  local got
  got=$(jq -c "$3" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$4" ]]; then ok "$1 = $got"; else bad "$1 = $got, want $4"; fi
}

field() { kubectl -n "$ns" get "$1" -o jsonpath="$2" 2>/dev/null || true; }

# wait_synced RESOURCE: the latest generation is observed and Ready, polling every 2s.
wait_synced() {
  local res="$1" gen obs
  for _ in $(seq 1 60); do
    gen=$(field "$res" '{.metadata.generation}')
    obs=$(field "$res" '{.status.observedGeneration}')
    if [[ "$gen" == "$obs" ]] && kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=1s >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "  ${res} did not sync generation ${gen} (observed ${obs}): $(field "$res" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

# wait_reason RESOURCE REASON [TRIES]: polls every 2s until the Ready reason is REASON.
wait_reason() {
  local got=""
  for _ in $(seq 1 "${3:-30}"); do
    got=$(field "$1" '{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$got" == "$2" ]] && return 0
    sleep 2
  done
  echo "  $1 Ready reason ${got:-none}, want $2: $(field "$1" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

# gone RESOURCE TRIES: polls every 3s until the resource no longer exists.
gone() {
  for _ in $(seq 1 "$2"); do
    kubectl -n "$ns" get "$1" >/dev/null 2>&1 || return 0
    sleep 3
  done
  return 1
}

kinds="anomalyalerts.openobserve.ai downtimes.openobserve.ai regexpatterns.openobserve.ai streampatternassociations.openobserve.ai oncallteams.openobserve.ai oncallownershiprules.openobserve.ai incidentintegrations.openobserve.ai"

echo "-- every Enterprise kind on the open source server reports EnterpriseRequired"
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: openobserve.ai/v1alpha1
kind: AnomalyAlert
metadata: {name: oss-anomaly}
spec: {configRef: {name: openobserve-account}, name: oss_anomaly, streamName: default, detectionFunction: count, histogramInterval: 5m, scheduleInterval: 5m, detectionWindowSeconds: 900, enabled: false}
---
apiVersion: openobserve.ai/v1alpha1
kind: Downtime
metadata: {name: oss-downtime}
spec:
  configRef: {name: openobserve-account}
  name: oss_downtime
  targets: [{module: synthetics, ids: [none]}]
  schedule: {startsAt: "2030-01-01T00:00:00Z", endsAt: "2030-01-01T01:00:00Z"}
---
apiVersion: openobserve.ai/v1alpha1
kind: RegexPattern
metadata: {name: oss-pattern}
spec: {configRef: {name: openobserve-account}, name: oss_pattern, pattern: x}
---
apiVersion: openobserve.ai/v1alpha1
kind: StreamPatternAssociation
metadata: {name: oss-association}
spec: {configRef: {name: openobserve-account}, streamName: default, field: message, patternId: "1", policy: Redact}
---
apiVersion: openobserve.ai/v1alpha1
kind: OncallTeam
metadata: {name: oss-team}
spec: {configRef: {name: openobserve-account}, name: oss_team}
---
apiVersion: openobserve.ai/v1alpha1
kind: OncallOwnershipRule
metadata: {name: oss-rule}
spec: {configRef: {name: openobserve-account}, teamId: "1", dimensions: {service: oss-none}}
---
apiVersion: openobserve.ai/v1alpha1
kind: IncidentIntegration
metadata: {name: oss-integration}
spec: {configRef: {name: openobserve-account}, name: oss_integration, enabled: false}
---
apiVersion: openobserve.ai/v1alpha1
kind: StatusPageDomain
metadata: {name: oss-domain}
spec: {configRef: {name: openobserve-account}, statusPageId: oss-none, domain: oss.o2e2e.invalid}
YAML
for res in anomalyalert.openobserve.ai/oss-anomaly downtime.openobserve.ai/oss-downtime regexpattern.openobserve.ai/oss-pattern \
  streampatternassociation.openobserve.ai/oss-association oncallteam.openobserve.ai/oss-team \
  oncallownershiprule.openobserve.ai/oss-rule incidentintegration.openobserve.ai/oss-integration statuspagedomain.openobserve.ai/oss-domain; do
  if wait_reason "$res" EnterpriseRequired; then
    ok "open source: ${res%%.*} reports EnterpriseRequired ($(field "$res" '{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-90))"
  else
    bad "open source: ${res%%.*} did not report EnterpriseRequired"
  fi
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null || bad "open source: ${res} did not delete"
done

echo "-- examples against the Enterprise server"
for f in anomalyalerts/request-volume.yaml anomalyalerts/error-latency-custom-sql.yaml downtimes/weekly-maintenance.yaml \
  downtimes/one-time-release.yaml regexpatterns/redact-card-numbers.yaml oncallteams/platform-team.yaml incidentintegrations/grafana.yaml; do
  out=$(kubectl -n "$ns" apply -f "${root}/examples/${f}" 2>&1) || bad "apply ${f}: ${out}"
done
for kind in $kinds; do
  for res in $(kubectl -n "$ns" get "$kind" -o name); do
    if kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=120s >/dev/null 2>&1; then
      ok "ready: ${res}"
    else
      bad "ready: ${res}: $(field "$res" '{.status.conditions[?(@.type=="Ready")].message}')"
    fi
  done
done

echo "-- anomaly alerts"
res=anomalyalert.openobserve.ai/request-volume
aid=$(field "$res" '{.status.anomalyId}')
a=$(api "$(url "/api/default/anomaly_detection/${aid}")")
expect "anomaly: stream, function, disabled" "$a" '[.stream_name, .detection_function, .enabled, .alert_enabled]' '["default","count(*)",false,false]'
expect "anomaly: band and window" "$a" '[.band_width + 0, .alert_direction, .alert_window_buckets, .alert_window_fire_pct + 0, .training_window_days]' '[3,"above",2,50,1]'
expect "anomaly: folder anomaly-alerts" "$a" .folder_id "\"$(api "$(url /api/v2/default/folders/alerts/name/anomaly-alerts)" | jq -r .folderId)\""
expect "anomaly: status shows the training state" "\"$(field "$res" '{.status.trainingStatus}')\"" . "\"$(jq -r .status <<<"$a")\""
expect "anomaly: custom sql mode" "$(api "$(url "/api/default/anomaly_detection/$(field anomalyalert.openobserve.ai/error-rate-custom-sql '{.status.anomalyId}')")")" \
  '[.query_mode, .detection_function, .alert_budget_per_day + 0]' '["custom_sql","avg(value)",2]'
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"edited","alertWindowFirePct":75}}' >/dev/null
wait_synced "$res" || rc=1
a=$(api "$(url "/api/default/anomaly_detection/${aid}")")
expect "anomaly: update kept the id" "\"$(field "$res" '{.status.anomalyId}')\"" . "\"${aid}\""
expect "anomaly: description and fire percent updated" "$a" '[.description, .alert_window_fire_pct + 0]' '["edited",75]'
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"streamName":"other"}}' 2>&1); then
  bad "anomaly: a stream change was accepted"
elif grep -q 'cannot be changed' <<<"$out"; then ok "anomaly: spec.streamName is immutable"; else bad "anomaly: stream change refused for another reason: ${out}"; fi
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"histogramInterval":"7m"}}' 2>&1); then
  bad "anomaly: an interval off the bucket grid was accepted"
elif grep -q 'does not divide' <<<"$out"; then ok "anomaly: the webhook refuses an interval off the bucket grid"; else bad "anomaly: refused for another reason: ${out}"; fi
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: openobserve.ai/v1alpha1
kind: AnomalyAlert
metadata: {name: duplicate-anomaly}
spec: {configRef: {name: openobserve-enterprise}, name: request-volume, streamName: default, detectionFunction: count, histogramInterval: 5m, scheduleInterval: 5m, detectionWindowSeconds: 900, enabled: false}
YAML
if wait_reason anomalyalert.openobserve.ai/duplicate-anomaly AnomalyAlertExists; then ok "anomaly: same-name alert refused with AnomalyAlertExists"; else bad "anomaly: same-name alert not refused"; fi
kubectl -n "$ns" delete anomalyalert.openobserve.ai/duplicate-anomaly --wait=true --timeout=60s >/dev/null
expect "anomaly: one alert of that name on the server" "$(api "$(url /api/default/anomaly_detection)")" '[.[] | select(.name == "request-volume")] | length' 1

echo "-- downtimes"
res=downtime.openobserve.ai/weekly-maintenance
did=$(field "$res" '{.status.downtimeId}')
d=$(api "$(url "/api/v2/default/downtimes/${did}")")
mfid=$(api "$(url /api/v2/default/folders/alerts/name/maintenance-alerts)" | jq -r .folderId)
expect "downtime: weekly schedule" "$d" '[.schedule.repeat, .schedule.weekdays, .schedule.start_time_local, .schedule.duration_secs, .schedule.timezone]' '["weekly",[6],"02:00",7200,"Europe/Berlin"]'
expect "downtime: targets the maintenance-alerts folder only" "$d" '[.targets[] | [.module, .folders.kind, .folders.folder_ids, .incident_mode]]' "[[\"alerts\",\"some\",[\"${mfid}\"],\"none\"]]"
expect "downtime: scheduled, no banner" "$d" '[.status, .show_banner]' '["scheduled",false]'
expect "downtime: status.state" "\"$(field "$res" '{.status.state}')\"" . '"scheduled"'
expect "downtime: one-time window over two modules" "$(api "$(url "/api/v2/default/downtimes/$(field downtime.openobserve.ai/release-window '{.status.downtimeId}')")")" \
  '[.schedule.repeat, (.targets | map(.module))]' '["none",["alerts","anomaly_detections"]]'
version=$(jq .version <<<"$d")
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"reason":"Kernel patching","folderName":"maintenance-2"}}' >/dev/null
wait_synced "$res" || rc=1
d=$(api "$(url "/api/v2/default/downtimes/${did}")")
expect "downtime: update kept the id" "\"$(field "$res" '{.status.downtimeId}')\"" . "\"${did}\""
expect "downtime: reason updated with the next version" "$d" '[.reason, .version > '"${version}"']' '["Kernel patching",true]'
expect "downtime: moved to maintenance-2" "$d" .folder_id "\"$(api "$(url /api/v2/default/folders/downtimes/name/maintenance-2)" | jq -r .folderId)\""
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"schedule":{"weekdays":[]}}}' 2>&1); then
  bad "downtime: a weekly schedule without days was accepted"
elif grep -q 'needs its days' <<<"$out"; then ok "downtime: the webhook refuses a weekly schedule without days"; else bad "downtime: refused for another reason: ${out}"; fi
echo "-- a downtime by alertRefs covers only that alert"
# apply_ready DOC RESOURCE: applies one object and waits for it, since the webhook checks what it names exists on the server.
apply_ready() {
  if out=$(printf '%s\n' "$1" | kubectl -n "$ns" apply -f - 2>&1) && kubectl -n "$ns" wait --for=condition=Ready "$2" --timeout=90s >/dev/null 2>&1; then
    return 0
  fi
  bad "apply ${2}: ${out} $(field "$2" '{.status.conditions[?(@.type=="Ready")].message}')"
}
apply_ready 'apiVersion: openobserve.ai/v1alpha1
kind: AlertTemplate
metadata: {name: ent-tpl}
spec: {configRef: {name: openobserve-enterprise}, name: ent_tpl, type: http, title: "{alert_name}", body: "{\"text\": \"{alert_name}\"}"}' alerttemplate/ent-tpl
apply_ready 'apiVersion: openobserve.ai/v1alpha1
kind: Destination
metadata: {name: ent-dest}
spec: {configRef: {name: openobserve-enterprise}, name: ent_dest, type: http, url: "https://example.com/hook", method: post, template: ent_tpl}' destination/ent-dest
apply_ready 'apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata: {name: ent-alert}
spec:
  configRef: {name: openobserve-enterprise}
  name: ent_alert
  enabled: false
  streamName: default
  streamType: logs
  isRealTime: false
  folderName: maintenance-alerts
  queryCondition: {type: sql, sql: "SELECT count(*) AS total FROM \"default\""}
  triggerCondition: {frequency: 60, frequencyType: minutes, period: 60, operator: ">=", threshold: 1000000, silence: 60}
  destinations: [ent_dest]' alert/ent-alert
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply the alert-mute downtime"
apiVersion: openobserve.ai/v1alpha1
kind: Downtime
metadata: {name: alert-mute}
spec:
  configRef: {name: openobserve-enterprise}
  name: alert-mute
  targets: [{module: alerts, alertRefs: [ent-alert]}]
  schedule: {startsAt: "2030-02-01T00:00:00Z", endsAt: "2030-02-01T00:30:00Z"}
YAML
if wait_synced downtime.openobserve.ai/alert-mute; then
  expect "downtime: alertRefs resolved to the alert's ID" "$(api "$(url "/api/v2/default/downtimes/$(field downtime.openobserve.ai/alert-mute '{.status.downtimeId}')")")" \
    '.targets[0].ids' "[\"$(field alert/ent-alert '{.status.openobserveId}')\"]"
else
  bad "downtime: alert-mute did not sync"
fi
mute=$(field downtime.openobserve.ai/alert-mute '{.status.downtimeId}')
kubectl -n "$ns" delete downtime.openobserve.ai/alert-mute --wait=true --timeout=60s >/dev/null
if [[ "$(code "/api/v2/default/downtimes/${mute}")" == 404 ]]; then ok "downtime: a scheduled downtime is cancelled and deleted with its resource"; else bad "downtime: alert-mute still on the server"; fi
kubectl -n "$ns" delete alert/ent-alert --wait=true --timeout=60s >/dev/null || bad "delete ent-alert"
kubectl -n "$ns" delete destination/ent-dest --wait=true --timeout=60s >/dev/null || bad "delete ent-dest"
kubectl -n "$ns" delete alerttemplate/ent-tpl --wait=true --timeout=60s >/dev/null || bad "delete ent-tpl"

echo "-- regex patterns and stream associations"
pres=regexpattern.openobserve.ai/card-number
ares=streampatternassociation.openobserve.ai/default-message-card-number
pid=$(field "$pres" '{.status.patternId}')
expect "pattern: on the server" "$(api "$(url /api/default/re_patterns)")" "[.patterns[] | select(.id == \"${pid}\") | .name]" '["card-number"]'
assoc() { api "$(url '/api/default/streams/default/schema?type=logs')" | jq -c "[.pattern_associations[]? | select(.pattern_id == \"${pid}\") | {field, policy, apply_at}]"; }
expect "association: applied to default.message" "$(assoc)" . '[{"field":"message","policy":"Redact","apply_at":"AtIngestion"}]'
expect "association: status.patternName" "\"$(field "$ares" '{.status.patternName}')\"" . '"card-number"'
kubectl -n "$ns" patch "$ares" --type=merge -p '{"spec":{"policy":"Hash","applyAt":"Both"}}' >/dev/null
wait_synced "$ares" || rc=1
expect "association: edited in place" "$(assoc)" . '[{"field":"message","policy":"Hash","apply_at":"Both"}]'
kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"pattern":"\\b\\d{16}\\b"}}' >/dev/null
wait_synced "$pres" || rc=1
expect "pattern: expression updated, id kept" "$(api "$(url /api/default/re_patterns)")" "[.patterns[] | select(.id == \"${pid}\") | .pattern]" '["\\b\\d{16}\\b"]'
if out=$(kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"description":"changed"}}' 2>&1); then
  bad "pattern: a description change was accepted"
elif grep -q 'cannot change' <<<"$out"; then ok "pattern: the description is fixed after the create"; else bad "pattern: refused for another reason: ${out}"; fi
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: openobserve.ai/v1alpha1
kind: RegexPattern
metadata: {name: duplicate-pattern}
spec: {configRef: {name: openobserve-enterprise}, name: card-number, pattern: x}
YAML
if wait_reason regexpattern.openobserve.ai/duplicate-pattern RegexPatternExists; then ok "pattern: same-name pattern refused with RegexPatternExists"; else bad "pattern: same-name pattern not refused"; fi
kubectl -n "$ns" delete regexpattern.openobserve.ai/duplicate-pattern --wait=true --timeout=60s >/dev/null
kubectl -n "$ns" delete "$pres" --wait=false >/dev/null
if wait_reason "$pres" PatternInUse; then ok "pattern: deletion waits while a stream field uses it (PatternInUse)"; else bad "pattern: did not report PatternInUse"; fi
kubectl -n "$ns" delete "$ares" --wait=true --timeout=60s >/dev/null
expect "association: removed with its resource" "$(assoc)" . '[]'
if gone "$pres" 30; then ok "pattern: deleted once its association was gone"; else bad "pattern: still waiting"; fi
expect "pattern: gone from the server" "$(api "$(url /api/default/re_patterns)")" "[.patterns[] | select(.id == \"${pid}\")] | length" 0

echo "-- on-call team and ownership rule"
tres=oncallteam.openobserve.ai/platform
tid=$(field "$tres" '{.status.teamId}')
expect "team: on the server" "$(api "$(url "/api/default/oncall/teams/${tid}")")" '[.name, .timezone, .description]' '["platform","Europe/Berlin","Platform on-call"]'
expect "team: members" "$(api "$(url "/api/default/oncall/teams/${tid}/members")")" '[.[].user_email] | sort' '["admin@example.com","user@example.com"]'
expect "team: schedule" "$(api "$(url "/api/default/oncall/teams/${tid}/schedule")")" '[.rotations[] | {id, n: (.shift_rules[0].members | length), shift: .shift_rules[0].shift_micros}]' '[{"id":"primary","n":2,"shift":604800000000}]'
expect "team: policy" "$(api "$(url "/api/default/oncall/teams/${tid}/policy")")" '[.rungs[] | {priority, steps: [.steps[] | [.after_micros, .targets[0].kind]]}]' \
  '[{"priority":1,"steps":[[0,"rotation"],[900000000,"whole_team"]]}]'
expect "team: channel of its own" "$(api "$(url "/api/default/oncall/teams/${tid}/channel")")" '[.destinations, .source]' '[[],"team"]'
expect "team: status" "\"$(field "$tres" '{.status.members}')/$(field "$tres" '{.status.rotations}')\"" . '"2/1"'
expect "rule: claims service=checkout for the team" "$(api "$(url /api/default/oncall/ownership)")" "[.[] | select(.team_id == \"${tid}\") | .dimensions]" '[{"service":"checkout"}]'
kubectl -n "$ns" patch "$tres" --type=json -p '[
  {"op":"replace","path":"/spec/members","value":[{"email":"admin@example.com"},{"emailFrom":{"name":"openobserve-credentials","key":"username"}}]},
  {"op":"replace","path":"/spec/schedule/rotations/0/shiftRules/0/members","value":[{"email":"admin@example.com"},{"emailFrom":{"name":"openobserve-credentials","key":"username"}}]},
  {"op":"replace","path":"/spec/description","value":"edited"}]' >/dev/null
wait_synced "$tres" || rc=1
expect "team: a member read from a Secret replaced one not listed any more" "$(api "$(url "/api/default/oncall/teams/${tid}/members")")" '[.[].user_email] | sort' "[\"admin@example.com\",\"${user}\"]"
expect "team: update kept the id" "\"$(field "$tres" '{.status.teamId}')\"" . "\"${tid}\""
expect "team: description updated" "$(api "$(url "/api/default/oncall/teams/${tid}")")" .description '"edited"'
if out=$(kubectl -n "$ns" patch "$tres" --type=merge -p '{"spec":{"escalationPolicy":{"rungs":[{"priority":1,"channels":["sms"],"steps":[{"wholeTeam":true}]}]}}}' 2>&1); then
  bad "team: sms without email was accepted"
elif grep -q 'requires email' <<<"$out"; then ok "team: the webhook refuses sms without email"; else bad "team: refused for another reason: ${out}"; fi
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: openobserve.ai/v1alpha1
kind: OncallTeam
metadata: {name: duplicate-team}
spec: {configRef: {name: openobserve-enterprise}, name: platform}
---
apiVersion: openobserve.ai/v1alpha1
kind: OncallOwnershipRule
metadata: {name: duplicate-rule}
spec: {configRef: {name: openobserve-enterprise}, teamRef: platform, dimensions: {service: checkout}}
YAML
if wait_reason oncallteam.openobserve.ai/duplicate-team OncallTeamExists; then ok "team: same-name team refused with OncallTeamExists"; else bad "team: same-name team not refused"; fi
if wait_reason oncallownershiprule.openobserve.ai/duplicate-rule OwnershipRuleExists; then ok "rule: a claimed path is refused with OwnershipRuleExists"; else bad "rule: a claimed path was not refused"; fi
kubectl -n "$ns" delete oncallteam.openobserve.ai/duplicate-team oncallownershiprule.openobserve.ai/duplicate-rule --wait=true --timeout=60s >/dev/null

echo "-- incident integration"
ires=incidentintegration.openobserve.ai/grafana-incidents
iid=$(field "$ires" '{.status.integrationId}')
tok=$(kubectl -n "$ns" get secret grafana-incidents-token -o jsonpath='{.data.token}' | base64 -d)
path=$(kubectl -n "$ns" get secret grafana-incidents-token -o jsonpath='{.data.url}' | base64 -d)
expect "integration: token Secret owned by the resource" "\"$(kubectl -n "$ns" get secret grafana-incidents-token -o jsonpath='{.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].controller}')\"" . '"IncidentIntegration/true"'
if [[ -n "$tok" && "$path" == "/api/v2/default/incidents/events/${tok}" ]]; then ok "integration: Secret holds the token and its events path"; else bad "integration: Secret token/url do not match"; fi
if kubectl -n "$ns" get "$ires" -o json | grep -qF "$tok"; then bad "integration: the token appears in the resource"; else ok "integration: the token is not in the resource or its status"; fi
expect "integration: on the server, disabled" "$(api "$(url /api/v2/default/incidents/integrations)")" "[.integrations[] | select(.id == \"${iid}\") | [.name, .source_type, .enabled]]" '[["grafana-incidents","grafana",false]]'
kubectl -n "$ns" patch "$ires" --type=merge -p '{"spec":{"rotateToken":1,"name":"grafana-incidents-2"}}' >/dev/null
wait_synced "$ires" || rc=1
tok2=$(kubectl -n "$ns" get secret grafana-incidents-token -o jsonpath='{.data.token}' | base64 -d)
if [[ -n "$tok2" && "$tok2" != "$tok" ]]; then ok "integration: rotateToken issued a new token into the Secret"; else bad "integration: the token did not change"; fi
expect "integration: renamed in place, token rotation recorded" "$(api "$(url /api/v2/default/incidents/integrations)")" "[.integrations[] | select(.id == \"${iid}\") | .name]" '["grafana-incidents-2"]'
expect "integration: status.tokenRotation" "\"$(field "$ires" '{.status.tokenRotation}')\"" . '"1"'
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: v1
kind: Secret
metadata: {name: not-ours}
stringData: {token: keep}
---
apiVersion: openobserve.ai/v1alpha1
kind: IncidentIntegration
metadata: {name: foreign-secret}
spec: {configRef: {name: openobserve-enterprise}, name: foreign-secret, enabled: false, tokenSecretRef: {name: not-ours}}
YAML
if wait_reason incidentintegration.openobserve.ai/foreign-secret SecretNotOwned; then ok "integration: a Secret it did not create is refused (SecretNotOwned)"; else bad "integration: wrote to a Secret it does not own"; fi
expect "integration: the foreign Secret is untouched" "\"$(kubectl -n "$ns" get secret not-ours -o jsonpath='{.data.token}' | base64 -d)\"" . '"keep"'
kubectl -n "$ns" delete incidentintegration.openobserve.ai/foreign-secret secret/not-ours --wait=true --timeout=60s >/dev/null

echo "-- status pages: public, password and logo; a custom domain claimed in proxy TLS mode"
# auth_status SLUG PASSWORD: the status of the public page's password check; throttling, a 5xx or a transport error is
# retried, since only a 2xx or the documented 401 for a wrong password says anything about the password.
auth_status() {
  local code=000
  for _ in $(seq 1 10); do
    code=$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -X POST \
      "$(url "/api/status_pages_public/$1/auth")" -d "{\"password\":\"$2\"}") || code=000
    case "$code" in 2??|401) break ;; esac
    sleep 3
  done
  echo "$code"
}
# unlocks SLUG PASSWORD: whether the public page accepts the password.
unlocks() { [[ "$(auth_status "$1" "$2")" == 2* ]]; }
# refuses SLUG PASSWORD: whether the public page answers the password with 401, not an outage that proves nothing.
refuses() { [[ "$(auth_status "$1" "$2")" == 401 ]]; }
out=$(kubectl -n "$ns" apply -f "${root}/examples/statuspagedomains/custom-domain.yaml" 2>&1) || bad "apply statuspagedomains/custom-domain.yaml: ${out}"
pres=statuspage.openobserve.ai/enterprise-status
dres=statuspagedomain.openobserve.ai/status-example-com
wait_synced "$pres" || rc=1
pid=$(field "$pres" '{.status.statusPageId}')
kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"visibility":"public","branding":{"logoImage":"aGVsbG8=","faviconImage":"aGk="}}}' >/dev/null
wait_synced "$pres" || rc=1
expect "page: public, logo and favicon stored" "$(api "$(url "/api/default/status_pages/${pid}")")" '[.visibility, .logo_img, .favicon_img]' '[1,"aGVsbG8=","aGk="]'
kubectl -n "$ns" create secret generic enterprise-status-pw --save-config --from-literal=password=e2e-first >/dev/null
kubectl -n "$ns" label secret enterprise-status-pw openobserve.ai/status-page-password=true >/dev/null
kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"visibility":"password","passwordSecretRef":{"name":"enterprise-status-pw"}}}' >/dev/null
wait_synced "$pres" || rc=1
p=$(api "$(url "/api/default/status_pages/${pid}")")
expect "page: password visibility with the Secret's password" "$p" '[.visibility, .password_set]' '[2,true]'
slug=$(jq -r .slug <<<"$p")
if unlocks "$slug" e2e-first; then ok "page: the Secret's password unlocks it"; else bad "page: the Secret's password does not unlock it"; fi
kubectl -n "$ns" create secret generic enterprise-status-pw --from-literal=password=e2e-second --dry-run=client -o yaml |
  kubectl label --local -f - openobserve.ai/status-page-password=true -o yaml | kubectl -n "$ns" apply -f - >/dev/null
rv=$(field secret/enterprise-status-pw '{.metadata.resourceVersion}')
for _ in $(seq 1 60); do
  [[ "$(field "$pres" '{.status.passwordSecret.resourceVersion}')" == "$rv" ]] && break
  sleep 3
done
if unlocks "$slug" e2e-second && refuses "$slug" e2e-first; then ok "page: a rotated Secret reached the server"; else bad "page: the rotated password was not sent"; fi
kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"visibility":"draft","passwordSecretRef":null}}' >/dev/null
wait_synced "$pres" || rc=1
expect "page: back to draft, password cleared" "$(api "$(url "/api/default/status_pages/${pid}")")" '[.visibility, .password_set]' '[0,false]'

synced=""
for _ in $(seq 1 45); do
  synced=$(field "$dres" '{.status.conditions[?(@.type=="Synced")].status}')
  [[ "$synced" == True ]] && break
  sleep 2
done
if [[ "$synced" == True ]] && wait_reason "$dres" AwaitingDNS; then ok "domain: claimed, waiting for DNS"; else bad "domain: not claimed"; fi
expect "domain: the TXT record to publish" "$(kubectl -n "$ns" get "$dres" -o json)" \
  '.status.dnsRecord | [.type, .name, (.value | startswith("o2v_"))]' '["TXT","_o2-verify.status.example.com",true]'
did=$(field "$dres" '{.status.domainId}')
claim=$(api "$(url "/api/default/status_pages/${pid}/domains")" | jq -c --arg id "$did" '[.[] | select(.id == $id)]')
expect "domain: on the server, not verified" "$claim" '[.[] | [.domain, .verification_state != 1, .txt_name]]' '[["status.example.com",true,"_o2-verify.status.example.com"]]'
if [[ -n "$(field "$dres" '{.status.lastVerifyTime}')" ]]; then ok "domain: the operator asked for a verification"; else bad "domain: no verification was asked for"; fi
if out=$(kubectl -n "$ns" patch "$dres" --type=merge -p '{"spec":{"domain":"www.example.com"}}' 2>&1); then
  bad "domain: a hostname change was accepted"
elif grep -q 'cannot be changed' <<<"$out"; then ok "domain: spec.domain is immutable"; else bad "domain: refused for another reason: ${out}"; fi
kubectl -n "$ns" delete "$dres" --wait=true --timeout=60s >/dev/null || bad "delete ${dres}"
expect "domain: released with its resource" "$(api "$(url "/api/default/status_pages/${pid}/domains")")" "[.[] | select(.id == \"${did}\")] | length" 0
kubectl -n "$ns" delete "$pres" secret/enterprise-status-pw --wait=true --timeout=60s >/dev/null || bad "delete ${pres}"
if [[ "$(code "/api/default/status_pages/${pid}")" == 404 ]]; then ok "page: deleted with its resource"; else bad "page: enterprise-status is still on the server"; fi

echo "-- delete every Enterprise kind"
for kind in streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai \
  downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai; do
  kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=120s >/dev/null && ok "delete: ${kind}" || bad "delete: ${kind}"
done
kubectl -n "$ns" delete folder.openobserve.ai/maintenance-alerts --wait=true --timeout=60s >/dev/null || bad "delete folder maintenance-alerts"
expect "server: no anomaly alert left" "$(api "$(url /api/default/anomaly_detection)")" length 0
expect "server: no scheduled downtime left" "$(api "$(url /api/v2/default/downtimes)")" '[.items[] | select(.status == "scheduled" or .status == "active")] | length' 0
expect "server: no regex pattern left" "$(api "$(url /api/default/re_patterns)")" '.patterns | length' 0
expect "server: no on-call team left" "$(api "$(url /api/default/oncall/teams)")" length 0
expect "server: no ownership rule left" "$(api "$(url /api/default/oncall/ownership)")" length 0
if [[ "$(code "/api/v2/default/incidents/integrations/${iid}/senders")" == 404 ]]; then ok "server: the integration is gone"; else bad "server: the integration is still there"; fi
for _ in $(seq 1 20); do kubectl -n "$ns" get secret grafana-incidents-token >/dev/null 2>&1 || break; sleep 2; done
if kubectl -n "$ns" get secret grafana-incidents-token >/dev/null 2>&1; then bad "integration: the token Secret outlived its resource"; else ok "integration: the token Secret went with its resource"; fi
exit "$rc"
