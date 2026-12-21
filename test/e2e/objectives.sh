#!/usr/bin/env bash
# Composite alerts, SLOs, SLO alerts and synthetic checks, checked against the OpenObserve API: each example reaches
# the server disabled and in the shape the spec gives, references to other resources resolve to their server IDs,
# updates keep IDs, an existing object is not taken over without adopt, and deletion follows the server's rules
# (an alert a composite uses waits for it; an SLO takes its SLO alerts with it).
# Usage: objectives.sh PORT USER PASSWORD NAMESPACE SYNTHETICS
#   SYNTHETICS  "on" when the server has synthetics and a location, else the reason they are skipped
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4" synthetics="$5"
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

# field RESOURCE JSONPATH: one field of a resource, empty when it is missing.
field() { kubectl -n "$ns" get "$1" -o jsonpath="$2" 2>/dev/null || true; }

# wait_reason RESOURCE REASON [TRIES]: polls every 2s until the Ready reason is REASON.
wait_reason() {
  local got=""
  for _ in $(seq 1 "${3:-30}"); do
    got=$(field "$1" '{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$got" == "$2" ]] && return 0
    sleep 2
  done
  echo "  $1 Ready reason ${got:-none}, want $2"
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

echo "-- composite alerts"
res=compositealert.openobserve.ai/checkout-degraded
cid=$(field "$res" '{.status.alertId}')
k1=$(field alert/checkout-errors '{.status.openobserveId}')
k2=$(field alert/checkout-slow-requests '{.status.openobserveId}')
c=$(api "$(url "/api/v2/default/alerts/${cid}")")
expect "composite: alert_type" "$c" .alert_type '"composite"'
expect "composite: disabled" "$c" .enabled false
expect "composite: expression over the children's IDs" "$c" .composite_condition.expression "\"({${k1}} && {${k2}})\""
expect "composite: stale_child_policy" "$c" .composite_condition.stale_child_policy '"treat_as_false"'
expect "composite: silence (minutes)" "$c" .trigger_condition.silence 30
expect "composite: pending_period_sec" "$c" .pending_period_sec 120
expect "composite: status.expression" "\"$(field "$res" '{.status.expression}')\"" . "\"({${k1}} && {${k2}})\""
expect "composite: status.children" "\"$(field "$res" '{.status.children[*].alertId}')\"" . "\"${k1} ${k2}\""
expect "composite: Validated" "\"$(field "$res" '{.status.conditions[?(@.type=="Validated")].status}')\"" . '"True"'
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"expression":"{errors} || !{slow}","name":"checkout_degraded_v2"}}' >/dev/null
wait_synced "$res" || rc=1
c=$(api "$(url "/api/v2/default/alerts/${cid}")")
expect "composite: edit and rename kept the id" "\"$(field "$res" '{.status.alertId}')\"" . "\"${cid}\""
expect "composite: new expression on the server" "$c" .composite_condition.expression "\"({${k1}} || (!{${k2}}))\""
expect "composite: renamed on the server" "$c" .name '"checkout_degraded_v2"'
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"expression":"{errors} && {nope}"}}' 2>&1); then
  bad "composite: an expression naming no child was accepted"
elif grep -q 'is not a child' <<<"$out"; then
  ok "composite: an expression naming no child is refused by the webhook"
else
  bad "composite: refused for another reason: ${out}"
fi
kubectl -n "$ns" apply -f - >/dev/null <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: CompositeAlert
metadata:
  name: duplicate-composite
spec:
  configRef:
    name: openobserve-account
  name: checkout_degraded_v2
  enabled: false
  expression: "{checkout-errors} && {checkout-slow-requests}"
  children: [{alertRef: checkout-errors}, {alertRef: checkout-slow-requests}]
YAML
if wait_reason compositealert.openobserve.ai/duplicate-composite CompositeAlertExists; then ok "composite: same-name composite refused with CompositeAlertExists"; else bad "composite: same-name composite not refused"; fi
kubectl -n "$ns" delete compositealert.openobserve.ai/duplicate-composite --wait=true --timeout=60s >/dev/null
expect "composite: refused resource left the original" "$(api "$(url "/api/v2/default/alerts/${cid}")")" .id "\"${cid}\""

echo "-- an alert a composite uses is deleted only after the composite"
kubectl -n "$ns" delete alert/checkout-errors --wait=false >/dev/null
if wait_reason alert/checkout-errors AlertInUse; then ok "composite: the child reports AlertInUse"; else bad "composite: the child did not report AlertInUse"; fi
expect "composite: the child is still on the server" "$(api "$(url "/api/v2/default/alerts/${k1}")")" .id "\"${k1}\""
kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null
if [[ "$(api -o /dev/null -w '%{http_code}' "$(url "/api/v2/default/alerts/${cid}")")" == 404 ]]; then ok "composite: deleted with its resource"; else bad "composite: still on the server"; fi
if gone alert/checkout-errors 50; then ok "composite: the child was deleted once the composite was gone"; else bad "composite: the child is still waiting"; fi

echo "-- SLOs and SLO alerts"
for res in $(kubectl -n "$ns" get slos.openobserve.ai -o name); do
  id=$(field "$res" '{.status.sloId}')
  s=$(api "$(url "/api/default/slos/${id}")")
  expect "${res#*/}: on the server, disabled" "$s" '[.id, .enabled]' "[\"${id}\",false]"
done
res=slo.openobserve.ai/checkout-availability
sid=$(field "$res" '{.status.sloId}')
s=$(api "$(url "/api/default/slos/${sid}")")
expect "slo: single query source" "$s" '.config.source.mode' '"single_query"'
expect "slo: good_expr" "$s" '.config.source.query.good_expr' "\"level != 'error'\""
expect "slo: target" "$s" .target 99.5
gen=$(jq .definition_generation <<<"$s")
expect "slo: dual query source" "$(api "$(url "/api/default/slos/$(field slo.openobserve.ai/ingest-success-dual-query '{.status.sloId}')")")" .config.source.mode '"dual_query"'
expect "slo: promql source" "$(api "$(url "/api/default/slos/$(field slo.openobserve.ai/api-requests-promql '{.status.sloId}')")")" .config.source.mode '"prom_ql"'
expect "slo: time slice" "$(api "$(url "/api/default/slos/$(field slo.openobserve.ai/checkout-latency-time-slice '{.status.sloId}')")")" '[.sli_type, .config.comparator]' '["time_slice","<"]'
hb=$(field alert/checkout-heartbeat '{.status.openobserveId}')
expect "slo: alert indicator resolved alertRef" "$(api "$(url "/api/default/slos/$(field slo.openobserve.ai/checkout-heartbeat-uptime '{.status.sloId}')")")" '[.sli_type, .config.alert_id]' "[\"alert\",\"${hb}\"]"
a=$(api "$(url "/api/v2/default/alerts/$(field alert/checkout-error-budget '{.status.openobserveId}')")")
expect "slo alert: sloRef resolved to the SLO's ID" "$a" .query_condition.slo_condition.slo_id "\"${sid}\""
expect "slo alert: disabled" "$a" .enabled false
expect "slo alert: status.sloId" "\"$(field alert/checkout-error-budget '{.status.sloId}')\"" . "\"${sid}\""
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"target":99.9,"description":"edited"}}' >/dev/null
wait_synced "$res" || rc=1
s=$(api "$(url "/api/default/slos/${sid}")")
expect "slo: update kept the id" "\"$(field "$res" '{.status.sloId}')\"" . "\"${sid}\""
expect "slo: target updated" "$s" .target 99.9
expect "slo: a target change does not restart measurement" "$s" .definition_generation "$gen"
kubectl -n "$ns" apply -f - >/dev/null <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: SLO
metadata:
  name: duplicate-slo
spec:
  configRef:
    name: openobserve-account
  name: checkout-availability
  enabled: false
  target: 99
  windowSecs: 604800
  sli: {count: {promql: {good: "sum(up)", total: "count(up)"}}}
YAML
if wait_reason slo.openobserve.ai/duplicate-slo SLOExists; then ok "slo: same-name SLO refused with SLOExists"; else bad "slo: same-name SLO not refused"; fi
kubectl -n "$ns" delete slo.openobserve.ai/duplicate-slo --wait=true --timeout=60s >/dev/null
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"windowSecs":86400}}' 2>&1); then
  bad "slo: an unsupported window was accepted"
else
  ok "slo: an unsupported window is refused"
fi
echo "-- deleting an SLO deletes its SLO alerts"
aid=$(field alert/checkout-error-budget '{.status.openobserveId}')
kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null
if [[ "$(api -o /dev/null -w '%{http_code}' "$(url "/api/default/slos/${sid}")")" == 404 ]]; then ok "slo: deleted with its resource"; else bad "slo: still on the server"; fi
if [[ "$(api -o /dev/null -w '%{http_code}' "$(url "/api/v2/default/alerts/${aid}")")" == 404 ]]; then ok "slo: OpenObserve deleted the SLO alert with it"; else bad "slo: the SLO alert survived its SLO"; fi
if wait_reason alert/checkout-error-budget SloNotReady; then ok "slo alert: reports SloNotReady once its SLO is gone"; else bad "slo alert: did not report SloNotReady"; fi
kubectl -n "$ns" delete alert/checkout-error-budget --wait=true --timeout=60s >/dev/null && ok "slo alert: its resource deletes cleanly" || bad "slo alert: resource stuck"

if [[ "$synthetics" != on ]]; then
  echo "SKIP    synthetics: ${synthetics}"
  exit "$rc"
fi
echo "-- synthetic checks"
res=synthetic.openobserve.ai/example-homepage
yid=$(field "$res" '{.status.syntheticId}')
y=$(api "$(url "/api/default/synthetics/${yid}")")
expect "synthetic: type, target, disabled" "$y" '[.type, .target, .enabled]' '["http","https://example.com/",false]'
expect "synthetic: locations" "$y" .locations '["aws-us-east-1"]'
expect "synthetic: config" "$y" .config.method '"GET"'
expect "synthetic: auth type from the spec, credentials from the Secret" "$y" '[.auth.type, .auth.username]' '["basic","probe"]'
expect "synthetic: variables" "$y" '[.variables[] | [.name, .secure]]' '[["ENVIRONMENT",false],["API_KEY",true]]'
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"frequency":{"interval":15},"name":"example-homepage-v2"}}' >/dev/null
wait_synced "$res" || rc=1
y=$(api "$(url "/api/default/synthetics/${yid}")")
expect "synthetic: update kept the id" "\"$(field "$res" '{.status.syntheticId}')\"" . "\"${yid}\""
expect "synthetic: interval and name updated" "$y" '[.frequency.interval, .name]' '[15,"example-homepage-v2"]'
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"type":"tcp"}}' 2>&1); then
  bad "synthetic: a type change was accepted"
elif grep -q 'cannot be changed' <<<"$out"; then
  ok "synthetic: spec.type is immutable"
else
  bad "synthetic: type change refused for another reason: ${out}"
fi
kubectl -n "$ns" apply -f - >/dev/null <<'YAML'
apiVersion: openobserve.ai/v1alpha1
kind: Synthetic
metadata:
  name: duplicate-synthetic
spec:
  configRef:
    name: openobserve-account
  name: example-homepage-v2
  type: http
  target: https://example.com/
  enabled: false
  locations: [aws-us-east-1]
YAML
if wait_reason synthetic.openobserve.ai/duplicate-synthetic SyntheticExists; then ok "synthetic: same-name check refused with SyntheticExists"; else bad "synthetic: same-name check not refused"; fi
kubectl -n "$ns" delete synthetic.openobserve.ai/duplicate-synthetic --wait=true --timeout=60s >/dev/null
expect "synthetic: refused resource left the original" "$(api "$(url "/api/default/synthetics/${yid}")")" .id "\"${yid}\""
exit "$rc"
