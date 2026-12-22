#!/usr/bin/env bash
# Runs remote.sh's status page helpers against canned server answers; no server or cluster is needed.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
org=default
P=o2e2e_20261222000000_ab12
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
pass() { results+=("PASS  $*"); }
check() {
  if [[ "$2" == "$3" ]]; then echo "ok    $1"; else echo "FAIL  $1: got '$2', want '$3'" >&2; bad=$((bad + 1)); fi
}
reset() { calls=""; failures=0; results=(); rm -f "${work}"/*; }

# shellcheck source=remote-statuspages.sh
source "${here}/remote-statuspages.sh"
# shellcheck source=remote-ledger.sh
source "${here}/remote-ledger.sh"

reset
answer GET /api/default/status_pages 503 '{"code":503,"message":"unavailable"}'
rc=0
status_pages_probe || rc=$?
check "probe: an outage is not a switched-off feature" "${rc}/${feat_status_pages%% *}" "1/error"
answer GET /api/default/status_pages 404 '404 page not found'
rc=0
status_pages_probe || rc=$?
check "probe: a missing route means off" "${rc}/${feat_status_pages%% *}" "0/off"
answer GET /api/default/status_pages 200 '{"pages":[],"total":0}'
status_pages_probe
check "probe: a list means on" "$feat_status_pages" "on"

check "domain: open source FeatureDisabled fails" "$(domain_verdict opensource FeatureDisabled)" fail
check "domain: open source EnterpriseRequired passes" "$(domain_verdict opensource EnterpriseRequired)" pass
check "domain: open source AwaitingDNS fails" "$(domain_verdict opensource AwaitingDNS)" fail
check "domain: Enterprise FeatureDisabled skips" "$(domain_verdict enterprise FeatureDisabled)" skip
check "domain: Cloud AwaitingDNS is claimed" "$(domain_verdict cloud AwaitingDNS)" claimed
check "domain: Enterprise EnterpriseRequired fails" "$(domain_verdict enterprise EnterpriseRequired)" fail

# snapshot_of BODY... runs status_page_snapshot on an Enterprise server and prints its exit code and lines.
build_type=enterprise
snapshot_of() {
  local rc=0
  : > "${work}/snap"
  status_page_snapshot "${work}/snap" 2>/dev/null || rc=$?
  printf '%s|%s' "$rc" "$(tr '\n' ' ' < "${work}/snap")"
}
reset
answer GET /api/default/status_pages 200 '{"pages":[],"total":1}'
check "snapshot: 0 of 1 pages fails" "$(snapshot_of)" "1|"
reset
answer GET /api/default/status_pages 200 '{"total":0}'
check "snapshot: a list without pages fails" "$(snapshot_of)" "1|"
reset
answer GET /api/default/status_pages 200 '{"pages":[],"total":0}'
check "snapshot: no pages is an empty inventory" "$(snapshot_of)" "0|"
reset
answer GET /api/default/status_pages 200 '{"pages":[{"id":"SP1","name":"theirs"}],"total":1}'
answer GET /api/default/status_pages/SP1/domains 400 '{"code":400,"message":"validation: custom domains are not enabled on this installation"}'
check "snapshot: custom domains switched off leave the pages" "$(snapshot_of)" "0|status_pages	theirs "
answer GET /api/default/status_pages/SP1/domains 200 '[{"id":"D1","domain":"status.example.com","released_at":null},{"id":"D0","domain":"old.example.com","released_at":1}]'
check "snapshot: live claims are listed under their page" "$(snapshot_of)" "0|status_pages	theirs status_page_domains	theirs/status.example.com "
answer GET /api/default/status_pages/SP1/domains 403 '{"code":403,"message":"forbidden"}'
check "snapshot: a refused claim list fails" "$(snapshot_of)" "1|status_pages	theirs "
answer GET /api/default/status_pages/SP1/domains 400 '{"code":400,"message":"bad request"}'
check "snapshot: another 400 fails" "$(snapshot_of)" "1|status_pages	theirs "
answer GET /api/default/status_pages/SP1/domains 200 'null'
check "snapshot: a null claim list fails" "$(snapshot_of)" "1|status_pages	theirs "

reset
answer GET /api/default/status_pages 200 ''
check "snapshot: an empty reply fails" "$(snapshot_of)" "1|"
answer GET /api/default/status_pages 200 '{"pages":[],"total":0}{"pages":[],"total":0}'
check "snapshot: two documents fail" "$(snapshot_of)" "1|"
answer GET /api/default/status_pages 200 '{"pages":[{"id":"P","name":""}],"total":1}'
check "snapshot: a page without its name fails" "$(snapshot_of)" "1|"
answer GET /api/default/status_pages 200 '{"pages":[{"id":"SP1","name":"theirs"}],"total":1}'
answer GET /api/default/status_pages/SP1/domains 200 ''
check "snapshot: an empty claim reply fails" "$(snapshot_of)" "1|status_pages	theirs "
answer GET /api/default/status_pages/SP1/domains 200 '[{}]'
check "snapshot: a claim without its id or hostname fails" "$(snapshot_of)" "1|status_pages	theirs "
answer GET /api/default/status_pages/SP1/domains 200 '[{"id":"D1","domain":"","released_at":null}]'
check "snapshot: a claim with an empty hostname fails" "$(snapshot_of)" "1|status_pages	theirs "
if ((bad)); then
  echo "${bad} check(s) failed" >&2
  exit 1
fi
echo "all checks passed"
