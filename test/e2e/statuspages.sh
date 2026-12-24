#!/usr/bin/env bash
# Status pages against the OpenObserve API: the examples reach the server in the shape the spec gives, a component's
# syntheticRefs resolve to check IDs, updates keep the page and component IDs, the password follows its Secret, a logo
# an open source server drops is reported as EnterpriseRequired, a same-name page is not taken over, and deleting the
# resource deletes the page. A pipeline destination a Pipeline uses cannot be deleted.
# Usage: statuspages.sh PORT USER PASSWORD NAMESPACE
set -euo pipefail

port="$1" user="$2" pass="$3" ns="$4"
rc=0
api() { curl -sS -u "${user}:${pass}" -H 'Content-Type: application/json' "$@"; }
url() { echo "http://127.0.0.1:${port}$1"; }
code() { curl -sS -o /dev/null -w '%{http_code}' -u "${user}:${pass}" "$(url "$1")"; }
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

build=$(api "$(url /config)" | jq -r .build_type)
check=$(field synthetic.openobserve.ai/example-homepage '{.status.syntheticId}')

echo "-- draft page"
res=statuspage.openobserve.ai/example-status
pid=$(field "$res" '{.status.statusPageId}')
p=$(api "$(url "/api/default/status_pages/${pid}")")
expect "page: draft, branded" "$p" '[.name, .visibility, .brand_name, .accent_color, .noindex, .show_response_time]' \
  '["Example status",0,"Example","#1a2b3c",true,false]'
expect "page: the component shows the Synthetic's check" "$p" '[.components[] | [.name, .check_ids]]' "[[\"Homepage\",[\"${check}\"]]]"
expect "page: no status.publicURL while draft" "\"$(field "$res" '{.status.publicURL}')\"" . '""'
cid=$(jq -r '.components[0].id' <<<"$p")
kubectl -n "$ns" patch "$res" --type=merge -p "{\"spec\":{\"description\":\"edited\",\"components\":[
  {\"name\":\"Docs\",\"syntheticIds\":[\"${check}\"]},{\"name\":\"Homepage\",\"description\":\"home\",\"syntheticRefs\":[\"example-homepage\"]}]}}" >/dev/null
wait_synced "$res" || rc=1
p=$(api "$(url "/api/default/status_pages/${pid}")")
expect "page: update kept the id" "\"$(field "$res" '{.status.statusPageId}')\"" . "\"${pid}\""
expect "page: description updated, still draft" "$p" '[.description, .visibility]' '["edited",0]'
expect "page: components in the spec's order, Homepage kept its id" "$p" '[.components[] | [.name, .description]]' '[["Docs",null],["Homepage","home"]]'
expect "page: Homepage's id" "$p" '.components[1].id' "\"${cid}\""
expect "page: status.componentCount" "\"$(field "$res" '{.status.componentCount}')\"" . '"2"'

echo "-- logo"
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"branding":{"brandName":"Example","accentColor":"#1a2b3c","logoImage":"aGVsbG8="}}}' >/dev/null
if [[ "$build" == opensource ]]; then
  if wait_reason "$res" EnterpriseRequired; then ok "page: a logo on open source reports EnterpriseRequired ($(field "$res" '{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-100))"; else bad "page: logo not reported"; fi
else
  wait_synced "$res" || rc=1
  expect "page: logo stored" "$(api "$(url "/api/default/status_pages/${pid}")")" .logo_img '"aGVsbG8="'
fi
kubectl -n "$ns" patch "$res" --type=json -p '[{"op":"remove","path":"/spec/branding/logoImage"}]' >/dev/null
wait_synced "$res" || rc=1

echo "-- password page"
res=statuspage.openobserve.ai/partner-status
pw_id=$(field "$res" '{.status.statusPageId}')
p=$(api "$(url "/api/default/status_pages/${pw_id}")")
expect "password page: visibility 2, password set" "$p" '[.visibility, .password_set]' '[2,true]'
slug=$(jq -r .slug <<<"$p")
expect "password page: status.publicURL" "\"$(field "$res" '{.status.publicURL}')\"" . "\"http://openobserve.openobserve.svc:5080/status/${slug}\""
# run.sh made the Secret with a random password before applying the example, which ships none.
first=$(kubectl -n "$ns" get secret partner-status-password -o jsonpath='{.data.password}' | base64 -d)
if unlocks "$slug" "$first"; then ok "password page: the Secret's password unlocks it"; else bad "password page: the Secret's password does not unlock it"; fi
if kubectl -n "$ns" get "$res" -o json | grep -qF -- "$first"; then bad "password page: the password appears in the resource"; else ok "password page: the password is not in the resource or its status"; fi
kubectl -n "$ns" create secret generic partner-status-password --from-literal=password=rotated-e2e --dry-run=client -o yaml |
  kubectl label --local -f - openobserve.ai/status-page-password=true -o yaml | kubectl -n "$ns" apply -f - >/dev/null
rv=$(field secret/partner-status-password '{.metadata.resourceVersion}')
rotated=""
for _ in $(seq 1 60); do
  [[ "$(field "$res" '{.status.passwordSecret.resourceVersion}')" == "$rv" ]] && { rotated=1; break; }
  sleep 3
done
if [[ -n "$rotated" ]] && unlocks "$slug" rotated-e2e && refuses "$slug" "$first"; then
  ok "password page: a changed Secret reached the server at the next sync"
else
  bad "password page: the rotated password was not sent (status rv $(field "$res" '{.status.passwordSecret.resourceVersion}'), Secret rv ${rv})"
fi
kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"visibility":"public","passwordSecretRef":null}}' >/dev/null
wait_synced "$res" || rc=1
expect "password page: made public, password cleared" "$(api "$(url "/api/default/status_pages/${pw_id}")")" '[.visibility, .password_set]' '[1,false]'
if out=$(kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"visibility":"password"}}' 2>&1); then
  bad "password page: visibility password without a Secret was accepted"
elif grep -qE 'passwordSecretRef(:| is) required when visibility is password' <<<"$out"; then
  ok "password page: visibility password needs passwordSecretRef"
else
  bad "password page: the patch failed for another reason than the missing passwordSecretRef: ${out}"
fi

echo "-- the CRD refuses components that cannot resolve"
# Schema validation runs before the webhook, so these are the CRD's own refusals.
for case in duplicate invalid-ref; do
  if [[ "$case" == duplicate ]]; then
    comps='[{"name":"API","syntheticRefs":["api-a"]},{"name":"API","syntheticRefs":["api-b"]}]' want='component names must be unique'
  else
    comps='[{"name":"API","syntheticRefs":["","Invalid_Ref"]}]' want='syntheticRefs[1]'
  fi
  if out=$(kubectl -n "$ns" apply --dry-run=server -f - 2>&1 <<<"{\"apiVersion\":\"openobserve.ai/v1alpha1\",\"kind\":\"StatusPage\",
    \"metadata\":{\"name\":\"crd-${case}\"},\"spec\":{\"configRef\":{\"name\":\"openobserve-account\"},\"name\":\"x\",\"components\":${comps}}}"); then
    bad "page: ${case} components were admitted"
  elif grep -qF "$want" <<<"$out"; then
    ok "page: ${case} components refused by the CRD"
  else
    bad "page: ${case} components refused for another reason: ${out}"
  fi
done

echo "-- a same-name page is not taken over"
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || bad "apply an inline manifest"
apiVersion: openobserve.ai/v1alpha1
kind: StatusPage
metadata: {name: duplicate-status}
spec: {configRef: {name: openobserve-account}, name: Example status}
YAML
if wait_reason statuspage.openobserve.ai/duplicate-status StatusPageExists; then ok "page: same-name page refused with StatusPageExists"; else bad "page: same-name page not refused"; fi
kubectl -n "$ns" delete statuspage.openobserve.ai/duplicate-status --wait=true --timeout=60s >/dev/null
expect "page: one page of that name on the server" "$(api "$(url /api/default/status_pages)")" '[.pages[] | select(.name == "Example status")] | length' 1

echo "-- delete"
kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null || bad "delete partner-status"
if [[ "$(code "/api/default/status_pages/${pw_id}")" == 404 ]]; then ok "page: deleted with its resource"; else bad "page: partner-status is still on the server"; fi

echo "-- a pipeline destination a Pipeline uses cannot be deleted"
if kubectl -n "$ns" get pipeline promql-query-pipeline3 >/dev/null 2>&1 && kubectl -n "$ns" get destination openobserve-pipeline-dest >/dev/null 2>&1; then
  if out=$(kubectl -n "$ns" delete destination openobserve-pipeline-dest --dry-run=server 2>&1); then
    bad "destination: deleting openobserve-pipeline-dest was admitted while a Pipeline uses it"
  elif grep -q 'in use by pipeline' <<<"$out"; then
    ok "destination: delete refused while a Pipeline uses it"
  else
    bad "destination: delete refused for another reason: ${out}"
  fi
else
  echo "SKIP    destination in use: the pipeline example or its destination is not applied"
fi
exit "$rc"
