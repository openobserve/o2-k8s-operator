#!/usr/bin/env bash
# managementPolicy DryRun: an Alert, in a folder that does not exist, and a Dashboard plan action Create and leave the
# server untouched; flipping them to Enforce creates them; deleting them removes them.
# Usage: dryrun.sh PORT USER PASSWORD NAMESPACE
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4"
rc=0
api() { curl -sS -u "${user}:${pass}" "http://127.0.0.1:${port}$1"; }
bad() { echo "FAIL    $*"; rc=1; }

alert_name=e2e_dryrun_alert folder=e2e-dryrun-folder title=E2EDryRunDashboard

apply() {
  local policy="$1"
  kubectl -n "$ns" apply -f - >/dev/null <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata: {name: e2e-dryrun-alert}
spec:
  configRef: {name: openobserve-account}
  managementPolicy: ${policy}
  name: ${alert_name}
  enabled: false
  streamName: default
  streamType: logs
  isRealTime: true
  folderName: ${folder}
  queryCondition:
    type: custom
    conditions: {and: [{column: level, operator: "=", value: e2e-dryrun, ignore_case: true}]}
  triggerCondition: {frequency: 1, period: 1, threshold: 1, operator: ">=", silence: 10}
  destinations: [webhook-alert-dest]
---
apiVersion: openobserve.ai/v1alpha1
kind: Dashboard
metadata: {name: e2e-dryrun-dashboard}
spec:
  configRef: {name: openobserve-account}
  managementPolicy: ${policy}
  title: ${title}
  dashboard: {title: ${title}, dashboardId: "", version: 5, tabs: [{tabId: default, name: Default, panels: []}]}
YAML
}

# Waits for the Ready reason of a resource and prints it.
reason_of() {
  local res="$1" want="$2" got=""
  for _ in $(seq 1 60); do
    got=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)
    [[ "$got" == "$want" ]] && break
    sleep 2
  done
  echo "$got"
}

# server_has PATH NAME reports whether a list the server answers at PATH names NAME, as checks.sh reads lists.
server_has() { api "$1" | jq -r '.. | objects | (.name? // .title?) // empty | strings' | grep -qxF "$2"; }
server_has_alert() { server_has /api/v2/default/alerts "$alert_name"; }
server_has_folder() { server_has /api/v2/default/folders/alerts "$folder"; }
server_has_dashboard() { server_has /api/default/dashboards "$title"; }

apply DryRun
for res in alerts.openobserve.ai/e2e-dryrun-alert dashboards.openobserve.ai/e2e-dryrun-dashboard; do
  got=$(reason_of "$res" DryRun)
  action=$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.plannedChanges.action}')
  if [[ "$got" == DryRun && "$action" == Create ]]; then
    echo "ok      ${res}: Ready=False DryRun, plannedChanges.action Create"
  else
    bad "${res}: reason '${got}', action '${action}', want DryRun and Create"
  fi
done
if kubectl -n "$ns" get alerts.openobserve.ai/e2e-dryrun-alert -o jsonpath='{.status.plannedChanges.changes[*].path}' | grep -q "folders.alerts.${folder}"; then
  echo "ok      the folder Enforce would create is a planned change"
else
  bad "the alert's plan does not list folder ${folder}"
fi
server_has_alert && bad "a DryRun alert was created on the server"
server_has_folder && bad "a DryRun alert created its folder"
server_has_dashboard && bad "a DryRun dashboard was created on the server"
[[ $rc -eq 0 ]] && echo "ok      the server has no DryRun object"

apply Enforce
for res in alerts.openobserve.ai/e2e-dryrun-alert dashboards.openobserve.ai/e2e-dryrun-dashboard; do
  if kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=120s >/dev/null 2>&1; then
    echo "ok      ${res}: Ready after the flip to Enforce"
  else
    bad "${res} not Ready after the flip: $(kubectl -n "$ns" get "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  fi
  [[ -z "$(kubectl -n "$ns" get "$res" -o jsonpath='{.status.plannedChanges}')" ]] || bad "${res} kept its plan in Enforce"
done
server_has_alert || bad "Enforce did not create the alert"
server_has_folder || bad "Enforce did not create the alert's folder"
server_has_dashboard || bad "Enforce did not create the dashboard"

kubectl -n "$ns" delete alerts.openobserve.ai/e2e-dryrun-alert dashboards.openobserve.ai/e2e-dryrun-dashboard --wait=true --timeout=120s >/dev/null || bad "delete"
server_has_alert && bad "the alert is still on the server after delete"
exit "$rc"
