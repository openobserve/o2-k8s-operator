#!/usr/bin/env bash
# Runs remote.sh's inventory and ledger cleanup against canned server answers; no server or cluster is needed. Every
# hostile answer (a prefix collision, an empty, truncated or malformed list, a renamed object) must lead to no DELETE of
# anything outside the run's ledger.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
org=default
P=o2e2e_20261222000000_ab12
K="${P//_/-}"
endpoint=https://o2.example.com
export E2E_RETRY_SECONDS=0
failures=0
results=()
bad=0

# answer METHOD PATH CODE BODY sets what call returns for a request; every request is appended to calls.
answer() { printf '%s %s\t%s %s\n' "$1" "$2" "$3" "$4" >> "${work}/answers"; }
calls=""
CODE=""
BODY=""
call() {
  local a
  a="$(awk -F'\t' -v k="$1 $2" '$1 == k { v = $2 } END { print v }' "${work}/answers" 2>/dev/null)"
  calls+="$1 $2"$'\n'
  CODE="${a%% *}"
  BODY="${a#* }"
  [[ -n "$CODE" ]] || { CODE=404; BODY=""; }
}
get() { call GET "$1"; [[ "$CODE" == 2* ]]; }
is_ours() { [[ -n "$1" && "$1" == "${P}"* ]]; }
failc() { results+=("FAIL  $*"); failures=$((failures + 1)); }
diffc() { results+=("DIFF  $*"); }
pass() { results+=("PASS  $*"); }
guarded_put() { call PUT "$2"; }
ns=o2operator
# kubectl -n NS get KIND -o json prints the canned resources of KIND, an empty list, or fails as a refused read.
kubectl() {
  local kind="$4"
  [[ ! -e "${work}/refuse-${kind}" ]] || { echo "Error from server (Forbidden): ${kind} is forbidden" >&2; return 1; }
  [[ ! -e "${work}/warn-${kind}" ]] || echo "Warning: client-side throttling, not priority and fairness" >&2
  cat "${work}/kget-${kind}" 2>/dev/null || echo '{"items":[]}'
}
check() {
  if [[ "$2" == "$3" ]]; then echo "ok    $1"; else echo "FAIL  $1: got '$2', want '$3'" >&2; bad=$((bad + 1)); fi
}
reset() { calls=""; failures=0; results=(); rm -rf "${work:?}"/*; }
deletes() { grep '^DELETE' <<<"$calls" | tr '\n' ' ' || true; }

# shellcheck source=remote-statuspages.sh
source "${here}/remote-statuspages.sh"
# shellcheck source=remote-inventory.sh
source "${here}/remote-inventory.sh"
# shellcheck source=remote-ledger.sh
source "${here}/remote-ledger.sh"

# --- preflight inventory

real_snapshot="$(declare -f snapshot)"
# preflight_with ROWS RESULT runs preflight_snapshot over a snapshot holding ROWS that succeeds (ok) or fails.
preflight_with() {
  local rc=0
  snapshot() { cat "${work}/rows" > "$1"; [[ "$snap_result" == ok ]]; }
  printf '%s' "$1" > "${work}/rows"
  snap_result="$2"
  preflight_snapshot "${work}/pre.snap" 2>/dev/null || rc=$?
  eval "$real_snapshot"
  printf '%s|%s' "$rc" "$([[ -e "${work}/pre.snap" ]] && echo inventory || echo none)"
}
reset
check "preflight: a partial inventory is never published" "$(preflight_with $'status_pages\ttheirs\n' failed)" "1|none"
check "preflight: a collision is never published" "$(preflight_with $'status_pages\t'"${P}"$'_status\n' ok)" "2|none"
check "preflight: a complete inventory without collisions is published" "$(preflight_with $'status_pages\ttheirs\n' ok)" "0|inventory"
many="$(for i in $(seq 1 10000); do printf 'status_pages\t%s_%d\n' "$P" "$i"; done)"
check "preflight: 10000 colliding rows are a collision, whatever reads them" "$(preflight_with "$many"$'\n' ok)" "2|none"

# listings answers every listing snapshot reads, with BODY for the pipelines.
listings() {
  answer GET "/api/v2/default/alerts" 200 '{"list":[]}'
  for t in alerts dashboards synthetics; do answer GET "/api/v2/default/folders/${t}" 200 '{"list":[]}'; done
  answer GET /api/default/functions 200 '{"list":[]}'
  answer GET /api/default/alerts/templates 200 '[]'
  answer GET /api/default/alerts/destinations 200 '[]'
  answer GET "/api/default/alerts/destinations?module=pipeline" 200 '[]'
  answer GET /api/default/pipelines 200 "$1"
  for t in logs metrics traces metadata file_list; do answer GET "/api/default/streams?type=${t}" 200 '{"list":[]}'; done
  answer GET /api/default/savedviews 200 '{"views":[]}'
  answer GET /api/default/slos 200 '{"list":[]}'
  answer GET "/api/default/synthetics?page=0&page_size=500" 200 '{"checks":[]}'
}
for tc in '{"list":[{"name":"theirs"}]}|0|a complete inventory' '{"list":[{"name":"theirs"}|1|a truncated pipeline list' \
  '{}|1|a pipeline reply without its list' '|1|an empty pipeline reply'; do
  reset
  listings "${tc%%|*}"
  rest="${tc#*|}"
  rc=0
  preflight_snapshot "${work}/pre.snap" 2>/dev/null || rc=$?
  check "preflight, real snapshot: ${rest#*|}" "$rc|$([[ -e "${work}/pre.snap" ]] && echo inventory || echo none)" \
    "${rest%%|*}|$([[ "${rest%%|*}" == 0 ]] && echo inventory || echo none)"
done

# --- ledger

reset
check "ledger: nothing is recorded without a ledger" "$(ledger_add pipeline PL1 "${P}_pipe" 2>/dev/null; echo $?)" 1
ledger_sweep
check "ledger: no ledger deletes nothing" "$(deletes)" ""
check "ledger: no ledger is a failure" "$failures" 1

reset
ledger_init
ledger_add pipeline "" "${P}_pipe" 2>/dev/null || true
ledger_add pipeline PL9 theirs 2>/dev/null || true
ledger_add folder default default alerts 2>/dev/null || true
ledger_add nosuchkind X1 "${P}_x" 2>/dev/null || true
check "ledger: an unconfirmed ID, a name not of this run, or an unknown kind is not recorded" "$(wc -l < "${work}/ledger" | tr -d ' ')" 0

# sweep_with LISTING [NAME]: the ledger holds pipeline PL1 (NAME, default this run's), and the server lists LISTING.
sweep_with() {
  reset
  ledger_init
  ledger_add pipeline PL1 "${2:-${P}_pipe}"
  answer GET /api/default/pipelines 200 "$1"
  answer DELETE /api/default/pipelines/PL1 200 '{}'
  ledger_sweep
}
sweep_with "{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe\"},{\"pipeline_id\":\"PL2\",\"name\":\"${P}_other\"},{\"pipeline_id\":\"PL3\",\"name\":\"theirs\"}]}"
check "ledger: a prefix collision deletes only the recorded ID" "$(deletes)" "DELETE /api/default/pipelines/PL1 "
check "ledger: a clean sweep is no failure" "$failures" 0
sweep_with '{"list":[]}'
check "ledger: an empty list deletes nothing" "$(deletes)" ""
check "ledger: an object already gone is no failure" "$failures" 0
sweep_with "{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe\"}"
check "ledger: a truncated list deletes nothing" "$(deletes)" ""
check "ledger: a truncated list is a failure" "$failures" 1
for body in '{"list":null}' '{"pipelines":[]}' '[]' "{\"list\":[]}{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe\"}]}" ''; do
  sweep_with "$body"
  check "ledger: a malformed list (${body:0:24}) deletes nothing and fails" "$(deletes)|${failures}" "|1"
done
sweep_with '{"list":[{"pipeline_id":"PL1","name":"theirs"}]}'
check "ledger: an ID now under another name is not deleted" "$(deletes)|${failures}" "|1"

reset
ledger_init
ledger_add pipeline PL1 "${P}_pipe"
printf 'pipeline\tPL2\n' >> "${work}/ledger"
answer GET /api/default/pipelines 200 "{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe\"},{\"pipeline_id\":\"PL2\",\"name\":\"${P}_x\"}]}"
ledger_sweep
check "ledger: a malformed ledger deletes nothing and fails" "$(deletes)|${failures}" "|1"

reset
ledger_init
ledger_add status_page SP1 "${P}_status"
answer GET /api/default/status_pages/SP1 200 "{\"id\":\"SP1\",\"name\":\"${P}_status\"}"
answer GET /api/default/status_pages/SP1/domains 200 '[]'
answer DELETE /api/default/status_pages/SP1 200 '{}'
ledger_add synthetic SY1 "${P}_syn"
answer GET /api/default/synthetics/SY1 404 '404 page not found'
ledger_add incident IN1 "${P}_incident"
answer GET /api/v2/default/incidents/integrations/IN1/senders 404 '{"code":404,"message":"not found"}'
ledger_sweep
check "ledger: a page by ID; a bare 404 is not proof a check is gone; a gone integration is skipped" "$(deletes)|${failures}" \
  "DELETE /api/default/status_pages/SP1 |1"

# A renamed pipeline is recorded under both names, and deleted once.
reset
ledger_init
ledger_add pipeline PL1 "${P}_pipe"
ledger_add pipeline PL1 "${P}_pipe2"
answer GET /api/default/pipelines 200 "{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe2\"}]}"
answer DELETE /api/default/pipelines/PL1 200 '{}'
ledger_sweep
check "ledger: one delete per recorded ID" "$(deletes)" "DELETE /api/default/pipelines/PL1 "

# DP-18: no read names an integration without creating the default one, so one still there is reported, never deleted.
reset
ledger_init
ledger_add incident foreign "${P}_incident"
answer GET /api/v2/default/incidents/integrations/foreign/senders 200 '[]'
answer DELETE /api/v2/default/incidents/integrations/foreign 200 '{}'
ledger_sweep
check "ledger: a senders reply is no proof an integration is the run's" "$(deletes)|${failures}" "|1"

# DP-17: IDs are compared as strings, so 01 never matches 1.
reset
ledger_init
ledger_add pipeline 01 "${P}_pipe"
answer GET /api/default/pipelines 200 "{\"list\":[{\"pipeline_id\":\"1\",\"name\":\"${P}_pipe\"},{\"pipeline_id\":\"01\",\"name\":\"theirs\"}]}"
answer DELETE /api/default/pipelines/01 200 '{}'
ledger_sweep
check "ledger: a numerically equal ID is another object" "$(deletes)|${failures}" "|1"
reset
ledger_init
ledger_add pipeline PL1 "${P}_pipe"
answer GET /api/default/pipelines 200 "{\"list\":[{\"pipeline_id\":\"PL1\",\"name\":\"${P}_pipe\"},{\"pipeline_id\":\"PL1\",\"name\":\"theirs\"}]}"
answer DELETE /api/default/pipelines/PL1 200 '{}'
ledger_sweep
check "ledger: an ID listed twice deletes nothing" "$(deletes)|${failures}" "|1"

# DP-28: an empty name never shifts another field into its place.
reset
ledger_init
ledger_add status_page SP1 "${P}_status"
answer GET /api/default/status_pages/SP1 200 "{\"id\":\"SP1\",\"name\":\"\",\"folder_id\":\"${P}_status\"}"
answer GET /api/default/status_pages/SP1/domains 200 '[]'
answer DELETE /api/default/status_pages/SP1 200 '{}'
ledger_sweep
check "ledger: a page read without its name is not deleted" "$(deletes)|${failures}" "|1"

# DP-29: an ID that is not a plain identifier is never recorded, so it never reaches a URL.
reset
ledger_init
for id in 'id?part' '..' 'a/b' 'a b'; do ledger_add incident "$id" "${P}_incident" 2>/dev/null || true; done
check "ledger: IDs that would change the request target are refused" "$(wc -l < "${work}/ledger" | tr -d ' ')" 0

# DP-26: a page holding a claim the run did not make is kept, since deleting it would release that claim.
reset
ledger_init
ledger_add status_page SP1 "${P}_status"
answer GET /api/default/status_pages/SP1 200 "{\"id\":\"SP1\",\"name\":\"${P}_status\"}"
answer GET /api/default/status_pages/SP1/domains 200 '[{"id":"D9","domain":"status.example.com","released_at":null}]'
answer DELETE /api/default/status_pages/SP1 200 '{}'
ledger_sweep
check "ledger: a page with another user's claim is kept" "$(deletes)|${failures}" "|1"
reset
ledger_init
ledger_add status_page_domain D1 "${K}.o2e2e.invalid" SP1
ledger_add status_page SP1 "${P}_status"
answer GET /api/default/status_pages/SP1 200 "{\"id\":\"SP1\",\"name\":\"${P}_status\"}"
answer GET /api/default/status_pages/SP1/domains 200 "[{\"id\":\"D1\",\"domain\":\"${K}.o2e2e.invalid\",\"released_at\":null}]"
answer DELETE /api/default/status_pages/domains/D1 200 '{}'
answer DELETE /api/default/status_pages/SP1 200 '{}'
ledger_sweep
check "ledger: the run's own claim is released, then its page deleted" "$(deletes)|${failures}" \
  "DELETE /api/default/status_pages/domains/D1 DELETE /api/default/status_pages/SP1 |0"
# Bash scoping is dynamic, so a claim loop writing to an undeclared id would blank ledger_delete's page ID.
reset
ledger_init
ledger_add status_page_domain D1 "${K}.o2e2e.invalid" SP1
answer GET /api/default/status_pages/SP1/domains 200 "[{\"id\":\"D1\",\"domain\":\"${K}.o2e2e.invalid\",\"released_at\":null}]"
id=SP1
ledger_claims_ours SP1
check "ledger: reading a page's claims keeps the caller's page ID" "$id|${failures}" "SP1|0"
unset id

# S5: a page ID from the server goes into a request path only when it is a plain identifier.
reset
build_type=enterprise
answer GET /api/default/status_pages 200 '{"pages":[{"id":"../alerts","name":"theirs"}],"total":1}'
rc=0
status_page_snapshot "${work}/snap" 2>/dev/null || rc=$?
check "snapshot: a page ID that would change the request path is never requested" "${rc}|$(grep -c 'alerts' <<<"$calls" || true)" "1|0"
unset build_type

# DP-27: only associations of the run's own patterns are removed from its stream.
reset
ledger_init
feat_patterns=on
ledger_add pattern OWN "${P}_pattern"
ledger_add stream "${P}_redact" "${P}_redact" logs
answer GET "/api/default/streams/${P}_redact/schema?type=logs" 200 '{"pattern_associations":[{"pattern_id":"OWN","field":"message"},{"pattern_id":"OTHER","field":"message"}]}'
ledger_sweep
check "ledger: another user's association is kept" "$(jq -c '[.[].pattern_id]' "${work}/assoc")" '["OWN"]'
feat_patterns=""

# DP-25: the organization's slo_slices stream is never recorded, so it is never deleted.
reset
ledger_init
check "ledger: slo_slices is not a kind the ledger records" "$(ledger_add slo_slices slo_slices slo_slices logs 2>/dev/null; echo $?)" 1

# DP-39: a server that repeats a page of synthetics fails the inventory instead of being read forever.
reset
answer GET "/api/default/synthetics?page=0&page_size=500" 200 "{\"checks\":[$(for i in $(seq 1 500); do printf '{"id":"S%d","name":"n","folder_id":"f"},' "$i"; done | sed 's/,$//')]}"
answer GET "/api/default/synthetics?page=1&page_size=500" 200 "{\"checks\":[$(for i in $(seq 1 500); do printf '{"id":"S%d","name":"n","folder_id":"f"},' "$i"; done | sed 's/,$//')]}"
rc=0
synthetic_list "${work}/syn" 2>/dev/null || rc=$?
check "inventory: a repeated synthetics page fails" "$rc|$(grep -c 'page=' <<<"$calls")" "1|2"

# DP-30: a stream list shorter than its total fails the inventory.
reset
listings '{"list":[]}'
answer GET "/api/default/streams?type=logs" 200 '{"list":[],"total":1}'
rc=0
preflight_snapshot "${work}/pre.snap" 2>/dev/null || rc=$?
check "preflight: a stream list shorter than its total is incomplete" "$rc|$([[ -e "${work}/pre.snap" ]] && echo inventory || echo none)" "1|none"

# --- recording

reset
ledger_init
cfg="\"configRef\":{\"name\":\"${K}-config\"}"
cat > "${work}/kget-alerts" <<JSON
{"items":[{"spec":{${cfg},"name":"${P}_a","folderName":"${P}_alerts"},"status":{"openobserveId":"A1","folderId":"F1"}},
  {"spec":{${cfg},"name":"${P}_b"},"status":{}},
  {"spec":{${cfg},"name":"${P}_c","folderName":"default"},"status":{"openobserveId":"A3","folderId":"default"}},
  {"spec":{"configRef":{"name":"other"},"name":"${P}_d"},"status":{"openobserveId":"A4"}}]}
JSON
cat > "${work}/kget-destinations" <<JSON
{"items":[{"spec":{${cfg},"name":"${P}_dest","type":"http","destinationTypeName":"splunk"},"status":{"observedGeneration":1}},
  {"spec":{${cfg},"name":"${P}_unsynced","type":"http"},"status":{}}]}
JSON
cat > "${work}/kget-statuspages.openobserve.ai" <<JSON
{"items":[{"spec":{${cfg},"name":"${P}_page"},"status":{"statusPageId":"SP1","organization":"default","endpoint":"https://o2.example.com"}},
  {"spec":{${cfg},"name":"${P}_elsewhere"},"status":{"statusPageId":"SP2","organization":"other","endpoint":"https://o2.example.com"}},
  {"spec":{${cfg},"name":"${P}_moved"},"status":{"statusPageId":"SP3","organization":"default","endpoint":"https://other.example.com"}}]}
JSON
touch "${work}/refuse-pipelines" "${work}/warn-alerts"
ledger_harvest 2>/dev/null
check "harvest: a kind that cannot be read is a failure, and the others are still recorded" "$failures" 1
check "harvest: status IDs of the run's Config, organization and server only, and never a folder that is not the run's" \
  "$(cut -f1,2,4,5 "${work}/ledger" | sort | tr '\t\n' ': ')" \
  "alert:A1:${P}_a: alert:A3:${P}_c: destination:${P}_dest:${P}_dest:pipeline folder:F1:${P}_alerts:alerts status_page:SP1:${P}_page: "
ledger_ingested traces "${P}_traces"
check "ingest: the stream and the server's bookkeeping for it" "$(grep -c $'^stream\t' "${work}/ledger")" 4

if ((bad)); then
  echo "${bad} check(s) failed" >&2
  exit 1
fi
echo "all checks passed"
