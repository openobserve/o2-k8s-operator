#!/usr/bin/env bash
# Update scenarios that must keep the OpenObserve object's identity.
# Usage: updates.sh PORT USER PASSWORD NAMESPACE
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4"
rc=0
api() { curl -sS -u "${user}:${pass}" "http://127.0.0.1:${port}$1"; }

# Waits until the resource has observed its latest generation and is Ready.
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

dash=dashboard/dashboard1
before=$(kubectl -n "$ns" get "$dash" -o jsonpath='{.status.dashboardId}')
count_before=$(api /api/default/dashboards | jq '[.. | objects | select(has("dashboard_id") or has("dashboardId"))] | length')
kubectl -n "$ns" patch "$dash" --type=merge -p '{"spec":{"description":"edited by the e2e suite"}}' >/dev/null
wait_synced "$dash" || rc=1
after=$(kubectl -n "$ns" get "$dash" -o jsonpath='{.status.dashboardId}')
count_after=$(api /api/default/dashboards | jq '[.. | objects | select(has("dashboard_id") or has("dashboardId"))] | length')
if [[ -n "$before" && "$before" == "$after" && "$count_before" == "$count_after" ]]; then
  echo "ok      dashboard edit kept id ${before}"
else
  echo "FAIL    dashboard edit: id ${before} -> ${after}, dashboards ${count_before} -> ${count_after}"; rc=1
fi

kubectl -n "$ns" patch "$dash" --type=merge -p '{"spec":{"folderName":"e2e_moved"}}' >/dev/null
wait_synced "$dash" || rc=1
moved=$(kubectl -n "$ns" get "$dash" -o jsonpath='{.status.dashboardId}')
if [[ "$moved" == "$before" ]]; then
  echo "ok      dashboard folder move kept id ${before}"
else
  echo "FAIL    dashboard folder move: id ${before} -> ${moved}"; rc=1
fi

alert=alert/scheduled-sql-logs-alert
id_before=$(kubectl -n "$ns" get "$alert" -o jsonpath='{.status.openobserveId}')
kubectl -n "$ns" patch "$alert" --type=merge -p '{"spec":{"folderName":"e2e_moved_alerts","description":"moved by the e2e suite"}}' >/dev/null
wait_synced "$alert" || rc=1
id_after=$(kubectl -n "$ns" get "$alert" -o jsonpath='{.status.openobserveId}')
server=$(api "/api/v2/default/alerts/${id_after}")
if [[ -n "$id_before" && "$id_before" == "$id_after" ]] && jq -e '.description == "moved by the e2e suite"' >/dev/null <<<"$server"; then
  echo "ok      alert folder move kept id ${id_before}"
else
  echo "FAIL    alert folder move: id ${id_before} -> ${id_after}; server: $(head -c 300 <<<"$server")"; rc=1
fi
for res in function/basic-transformation pipeline/sql-query-pipeline1; do
  if kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"name":"renamed_by_e2e"}}' >/dev/null 2>&1; then
    echo "FAIL    ${res}: spec.name change was accepted"; rc=1
  else
    echo "ok      ${res}: spec.name change refused"
  fi
done
dest=destination/webhook-alert-dest
dest_before=$(api /api/default/alerts/destinations/webhook-alert-dest | jq -c '.headers')
if out=$(kubectl -n "$ns" patch "$dest" --type=merge -p '{"spec":{"headers":{"Authorization":"REDACTED_BY_O2_EXPORT"}}}' 2>&1); then
  echo "FAIL    ${dest}: a header holding the export placeholder was accepted"; rc=1
elif [[ "$out" == *"spec.headers.Authorization: still holds REDACTED_BY_O2_EXPORT"* ]]; then
  echo "ok      ${dest}: a header holding the export placeholder refused"
else
  echo "FAIL    ${dest}: placeholder refused for another reason: ${out}"; rc=1
fi
dest_after=$(api /api/default/alerts/destinations/webhook-alert-dest | jq -c '.headers')
if [[ "$dest_before" == "$dest_after" ]]; then
  echo "ok      ${dest}: server headers unchanged"
else
  echo "FAIL    ${dest}: server headers ${dest_before} -> ${dest_after}"; rc=1
fi
exit "$rc"
