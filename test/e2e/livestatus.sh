#!/usr/bin/env bash
# Status read-back and query validation against the live OpenObserve: a Stream reports its record count once ingested
# data is persisted, an Alert over that data reports its state and last trigger time with Healthy, and an Alert whose
# SQL names a column the stream lacks is refused at admission with the server's message under the field path. The
# suite runs the operator with STATUS_READBACK_INTERVAL_SECONDS=20 and OpenObserve with short file retention and stats intervals.
# Usage: livestatus.sh PORT USER PASSWORD NAMESPACE
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4"
rc=0
stream=e2e_live_logs
api() { curl -sS -u "${user}:${pass}" -H 'Content-Type: application/json' "$@"; }
url() { echo "http://127.0.0.1:${port}$1"; }
ok() { echo "ok      $*"; }
bad() { echo "FAIL    $*"; rc=1; }

# cond RESOURCE TYPE FIELD: a field (status, reason or message) of one of the resource's conditions.
cond() { kubectl -n "$ns" get "$1" -o jsonpath="{.status.conditions[?(@.type==\"$2\")].$3}" 2>/dev/null || true; }

# wait_for SECONDS DESCRIPTION COMMAND...: polls every 5s until COMMAND succeeds.
wait_for() {
  local secs="$1" what="$2"
  shift 2
  for _ in $(seq 1 $((secs / 5))); do
    "$@" && return 0
    sleep 5
  done
  bad "${what} within ${secs}s"
  return 1
}

ingest() {
  local now
  now=$(date +%s)000000
  api -o /dev/null -w '%{http_code}' -X POST "$(url "/api/default/${stream}/_json")" \
    -d "[{\"_timestamp\":${now},\"level\":\"error\",\"message\":\"live status e2e\"},{\"_timestamp\":${now},\"level\":\"error\",\"message\":\"again\"}]"
}

echo "-- a Stream reads its record count back"
kubectl -n "$ns" apply -f - >/dev/null <<YAML || bad "apply stream"
apiVersion: openobserve.ai/v1alpha1
kind: Stream
metadata:
  name: e2e-live-logs
spec:
  configRef:
    name: openobserve-account
  name: ${stream}
  streamType: logs
  deletionPolicy: Delete
YAML
kubectl -n "$ns" wait --for=condition=Ready stream.openobserve.ai/e2e-live-logs --timeout=90s >/dev/null || bad "stream not Ready"
code=$(ingest)
[[ "$code" == 200 ]] && ok "ingested into ${stream}" || bad "ingest answered ${code}"

docs_seen() { [[ "$(kubectl -n "$ns" get stream.openobserve.ai/e2e-live-logs -o jsonpath='{.status.docCount}')" -ge 2 ]] 2>/dev/null; }
# File write (10s) + file-list stats (10s) + cached stats (60s) + read-back interval (20s) + list pass (31s) is about 135s.
if wait_for 300 "stream status.docCount reaches 2" docs_seen; then
  ok "stream docCount $(kubectl -n "$ns" get stream.openobserve.ai/e2e-live-logs -o jsonpath='{.status.docCount}'), Healthy $(cond stream.openobserve.ai/e2e-live-logs Healthy status)/$(cond stream.openobserve.ai/e2e-live-logs Healthy reason)"
  [[ -n "$(kubectl -n "$ns" get stream.openobserve.ai/e2e-live-logs -o jsonpath='{.status.storageSizeBytes}')" ]] || bad "stream storageSizeBytes not set"
  [[ "$(cond stream.openobserve.ai/e2e-live-logs Healthy status)" == True ]] || bad "a stream with data from now is not Healthy=True"
fi
[[ "$(cond stream.openobserve.ai/e2e-live-logs Ready status)" == True ]] || bad "read-back changed the stream's Ready"

echo "-- an Alert over the data reads its state and last trigger back"
kubectl -n "$ns" apply -f - >/dev/null <<YAML || bad "apply alert"
apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: e2e-live-alert
spec:
  configRef:
    name: openobserve-account
  name: e2e-live-alert
  enabled: true
  streamName: ${stream}
  streamType: logs
  queryCondition:
    type: sql
    sql: SELECT count(*) AS cnt FROM "${stream}" WHERE level = 'error'
  triggerCondition:
    frequency: 1
    frequencyType: minutes
    period: 10
    threshold: 1
    operator: ">="
    silence: 0
  destinations:
    - webhook-alert-dest
YAML
kubectl -n "$ns" wait --for=condition=Ready alert.openobserve.ai/e2e-live-alert --timeout=90s >/dev/null || bad "alert not Ready"
# Keeps data in the alert's period while it waits for its first evaluation.
ingest >/dev/null || true

# The example destination's URL does not answer, so a fired run may end as notify_failed, which is state error; either
# way the alert fired, so both trigger fields must be set.
alert_fired() {
  local out
  out=$(kubectl -n "$ns" get alert.openobserve.ai/e2e-live-alert -o jsonpath='{.status.state}/{.status.lastTriggeredAt}/{.status.lastTriggeredTime}') || return 1
  [[ "$out" =~ ^(firing|error)/[0-9]+/.+$ ]]
}
if wait_for 300 "alert status.state firing or error with lastTriggeredAt and lastTriggeredTime" alert_fired; then
  st=$(kubectl -n "$ns" get alert.openobserve.ai/e2e-live-alert -o jsonpath='{.status.state}')
  at=$(kubectl -n "$ns" get alert.openobserve.ai/e2e-live-alert -o jsonpath='{.status.lastTriggeredAt}')
  t=$(kubectl -n "$ns" get alert.openobserve.ai/e2e-live-alert -o jsonpath='{.status.lastTriggeredTime}')
  ok "alert state ${st}, lastTriggeredAt ${at:-unset}, lastTriggeredTime ${t:-unset}, Healthy $(cond alert.openobserve.ai/e2e-live-alert Healthy status)/$(cond alert.openobserve.ai/e2e-live-alert Healthy reason)"
  [[ "$(cond alert.openobserve.ai/e2e-live-alert Healthy status)" == False ]] || bad "a fired alert is not Healthy=False"
  ((at > 1000000000000000)) || bad "lastTriggeredAt ${at} is not in microseconds"
  [[ "$(date -u -d "@$((at / 1000000))" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$((at / 1000000))" +%Y-%m-%dT%H:%M:%SZ)" == "$t" ]] ||
    bad "lastTriggeredTime ${t} is not lastTriggeredAt ${at}"
fi
[[ "$(cond alert.openobserve.ai/e2e-live-alert Ready status)" == True ]] || bad "read-back changed the alert's Ready"

echo "-- the annotation turns read-back off and removes the live fields"
kubectl -n "$ns" annotate alert.openobserve.ai/e2e-live-alert openobserve.ai/status-readback=false --overwrite >/dev/null
# An annotation does not change the generation, so the next periodic reconcile (every minute) applies it.
cleared() {
  local out
  out=$(kubectl -n "$ns" get alert.openobserve.ai/e2e-live-alert -o jsonpath='{.status.state}{.status.lastTriggeredAt}{.status.lastSatisfiedAt}{.status.lastTriggeredTime}{.status.lastSatisfiedTime}{.status.conditions[?(@.type=="Healthy")].status}') || return 1
  [[ -z "$out" ]]
}
wait_for 120 "the opted-out alert loses state and Healthy" cleared && ok "opted-out alert has no live fields"

echo "-- an Alert with SQL the server cannot plan is refused at admission"
if out=$(kubectl -n "$ns" apply -f - 2>&1 <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: e2e-bad-sql-alert
spec:
  configRef:
    name: openobserve-account
  name: e2e-bad-sql-alert
  enabled: false
  streamName: ${stream}
  streamType: logs
  queryCondition:
    type: sql
    sql: SELECT no_such_column_xyz FROM "${stream}"
  triggerCondition:
    frequency: 5
    frequencyType: minutes
    period: 5
    threshold: 1
    operator: ">="
  destinations:
    - webhook-alert-dest
YAML
); then
  bad "an alert over a missing column was accepted"
  kubectl -n "$ns" delete alert.openobserve.ai/e2e-bad-sql-alert --wait=false >/dev/null 2>&1 || true
fi
if [[ "$out" == *"spec.queryCondition.sql:"* ]]; then ok "refused: ${out##*spec.queryCondition.sql: }"; else bad "refusal does not quote the server under spec.queryCondition.sql: ${out}"; fi

kubectl -n "$ns" delete alert.openobserve.ai/e2e-live-alert --wait=true --timeout=60s >/dev/null || bad "delete alert"
kubectl -n "$ns" delete stream.openobserve.ai/e2e-live-logs --wait=true --timeout=60s >/dev/null || bad "delete stream"
exit "$rc"
