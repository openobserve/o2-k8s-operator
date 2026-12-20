#!/usr/bin/env bash
# Remote end-to-end suite: the operator in kind, installed with the Helm chart, against a real OpenObserve
# (Enterprise or Cloud) given by O2_E2E_ENDPOINT, O2_E2E_ORG, O2_E2E_USERNAME and O2_E2E_PASSWORD.
#
# The target is a shared server, so the safety rules are enforced here, not left to the caller:
#   - every object the run creates (saved views and streams included) is named with a fresh prefix P (o2e2e_<UTC time>_<random>);
#   - preflight aborts if anything named P already exists, and snapshots every object type;
#   - alerts and pipelines are created disabled, destinations point at example.com, data goes only into P streams;
#   - teardown always runs, deletes only names starting with P, and fails unless every non-P object
#     (names and counts per type) is exactly as it was before the run;
#   - credentials go only to curl's stdin and a Kubernetes Secret, and all output is scrubbed of them.
# Environment (besides the four above):
#   KIND_CLUSTER  kind cluster to create and delete (default o2-operator-e2e)
#   CHART_DIR     the chart (default ../openobserve-helm-chart/charts/o2-k8s-operator)
#   KEEP_CLUSTER  1 keeps the kind cluster (server objects are always removed)
set -euo pipefail
set +x

root="$(cd "$(dirname "$0")/../.." && pwd)"
die() { echo "remote-e2e: $*" >&2; exit 2; }

for v in O2_E2E_ENDPOINT O2_E2E_ORG O2_E2E_USERNAME O2_E2E_PASSWORD; do
  [[ -n "${!v:-}" ]] || die "$v is not set"
done
endpoint="${O2_E2E_ENDPOINT%/}"
[[ "$endpoint" == https://* ]] || die "O2_E2E_ENDPOINT must be an https:// URL"
org="$O2_E2E_ORG"
export O2_E2E_HOST="${endpoint#https://}"
O2_E2E_HOST="${O2_E2E_HOST%%/*}"

# Everything printed from here on passes through this filter, which reads the secrets from the environment.
exec > >(perl -pe 'BEGIN { $| = 1; @v = sort { length $b <=> length $a } grep { length > 2 } map { $ENV{$_} // "" } qw(O2_E2E_PASSWORD O2_E2E_USERNAME O2_E2E_ENDPOINT O2_E2E_HOST O2_E2E_ORG) } for my $v (@v) { s/\Q$v\E/<redacted>/g }') 2>&1

rand="$(od -An -N2 -tx1 /dev/urandom | tr -d ' \n')"
P="o2e2e_$(date -u +%Y%m%d%H%M%S)_${rand}"
K="${P//_/-}"
[[ "$P" =~ ^o2e2e_[0-9]{14}_[0-9a-f]{4}$ ]] || die "bad run prefix ${P}"

cluster="${KIND_CLUSTER:-o2-operator-e2e}"
chart_src="${CHART_DIR:-${root}/../openobserve-helm-chart/charts/o2-k8s-operator}"
operator_image="o2operator:e2e"
ns=o2operator
release=o2-k8s-operator
promrule_crd="https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/v0.81.0/example/prometheus-operator-crd/monitoring.coreos.com_prometheusrules.yaml"
work="$(mktemp -d)"
export KUBECONFIG="${work}/kubeconfig"

results=()
# oss_refused lists the resources an open-source server refuses as an Enterprise feature.
oss_refused=""
failures=0
throttled=0
cluster_up=0
pass() { results+=("PASS  $*"); echo "ok    $*"; }
# diff records a behaviour of this server that differs from open source, without failing the run.
diffc() { results+=("DIFF  $*"); echo "DIFF  $*"; }
failc() { results+=("FAIL  $*"); echo "FAIL  $*" >&2; failures=$((failures + 1)); }
log() { printf '\n==> %s\n' "$*"; }
# kget ARGS: kubectl get in the test namespace that never aborts the run; a missing object reads as empty.
kget() { kubectl -n "$ns" get "$@" 2>/dev/null || true; }

# call METHOD PATH [curl args...] sets CODE and BODY; credentials reach curl only through its stdin.
CODE=""
BODY=""
call() {
  local method="$1" path="$2" user pass attempt
  shift 2
  user="${O2_E2E_USERNAME//\\/\\\\}"; user="${user//\"/\\\"}"
  pass="${O2_E2E_PASSWORD//\\/\\\\}"; pass="${pass//\"/\\\"}"
  for attempt in 1 2 3 4; do
    sleep 0.3
    CODE="$(printf 'user = "%s:%s"\n' "$user" "$pass" |
      curl -sS -K - -X "$method" -o "${work}/body" -w '%{http_code}' --max-time 60 "$@" "${endpoint}${path}" || true)"
    [[ "$CODE" =~ ^[0-9]{3}$ ]] || CODE=000
    BODY="$(cat "${work}/body" 2>/dev/null || true)"
    [[ "$CODE" == 429 ]] || break
    throttled=$((throttled + 1))
    echo "HTTP 429 on ${method} ${path} (attempt ${attempt}): ${BODY:0:200}"
    sleep $((attempt * 5))
  done
  rm -f "${work}/body"
}

# get PATH: GET that must succeed; a dropped connection or a 5xx is tried again, since a GET changes nothing.
get() {
  local try
  for try in 1 2 3; do
    call GET "$1"
    [[ "$CODE" == 2* ]] && return 0
    [[ "$CODE" == 000 || "$CODE" == 5* ]] || break
    echo "GET $1 answered ${CODE} (try ${try}), retrying" >&2
    sleep $((try * 3))
  done
  echo "GET $1 answered ${CODE}: ${BODY:0:300}" >&2
  return 1
}

is_ours() { [[ -n "$1" && "$1" == "${P}"* ]]; }

# guarded_put NAME PATH BODY: replaces an object of this run, standing in for a change made in the UI.
guarded_put() {
  local name="$1" path="$2" body="$3"
  if ! is_ours "$name"; then
    echo "REFUSED to change '${name}': it does not start with ${P}" >&2
    failures=$((failures + 1))
    return 1
  fi
  call PUT "$path" -H 'Content-Type: application/json' --data-binary "$body"
  [[ "$CODE" == 2* ]] || { echo "PUT ${name} answered ${CODE}: ${BODY:0:300}" >&2; return 1; }
}

# expect LABEL JSON JQ WANT records whether the jq expression over JSON prints WANT.
expect() {
  local got
  got=$(jq -c "$3" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$4" ]]; then pass "$1 = $got"; else failc "$1 = $got, want $4"; fi
}

# guarded_delete NAME PATH: deletes only objects whose name starts with the run prefix.
guarded_delete() {
  local name="$1" path="$2"
  if ! is_ours "$name"; then
    echo "REFUSED to delete '${name}': it does not start with ${P}" >&2
    failures=$((failures + 1))
    return 0
  fi
  call DELETE "$path"
  if [[ "$CODE" == 2* || "$CODE" == 404 ]]; then
    echo "deleted ${name} (${CODE})"
  else
    echo "delete ${name} answered ${CODE}: ${BODY:0:300}" >&2
  fi
}

# snapshot FILE: every object name per type, as "type<TAB>name" lines, sorted; fails if any listing failed.
snapshot() {
  local out="$1" t fid fname err=0
  : > "$out"
  sget() { get "$1" || { err=1; return 1; }; }
  sget "/api/v2/${org}/alerts" && jq -r '.list[]? | "alerts\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/v2/${org}/folders/alerts" && jq -r '.list[]? | "folders_alerts\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/v2/${org}/folders/dashboards" && jq -r '.list[]? | "folders_dashboards\t\(.name)"' <<<"$BODY" >> "$out"
  jq -r '.list[]? | "\(.folderId)\t\(.name)"' <<<"$BODY" > "${work}/dash-folders"
  while IFS=$'\t' read -r fid fname; do
    sget "/api/${org}/dashboards?folder=${fid}" && jq -r --arg f "$fname" '.dashboards[]? | "dashboards\t\(.title // .v8.title // .v7.title)\t\($f)"' <<<"$BODY" >> "$out"
  done < "${work}/dash-folders"
  sget "/api/${org}/functions" && jq -r '.list[]? | "functions\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/${org}/alerts/templates" && jq -r '.[]? | "templates\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/${org}/alerts/destinations" && jq -r '.[]? | "destinations_alert\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/${org}/alerts/destinations?module=pipeline" && jq -r '.[]? | "destinations_pipeline\t\(.name)"' <<<"$BODY" >> "$out"
  sget "/api/${org}/pipelines" && jq -r '.list[]? | "pipelines\t\(.name)"' <<<"$BODY" >> "$out"
  # file_list holds the server's per-stream bookkeeping; a run's streams leave one entry each.
  for t in logs metrics traces metadata file_list; do
    sget "/api/${org}/streams?type=${t}" && jq -r --arg t "$t" '.list[]? | "streams_\($t)\t\(.name)"' <<<"$BODY" >> "$out"
  done
  sget "/api/${org}/savedviews" && jq -r '.views[]? | "savedviews\t\(.view_name)"' <<<"$BODY" >> "$out"
  sget "/api/${org}/slos" && jq -r '.list[]? | "slos\t\(.name)"' <<<"$BODY" >> "$out"
  # Synthetics may be switched off (their routes then answer 404); the folders API serves the type either way.
  sget "/api/v2/${org}/folders/synthetics" && jq -r '.list[]? | "folders_synthetics\t\(.name)"' <<<"$BODY" >> "$out"
  # Incident integrations are not listed: the list makes the server create the organization's default integration.
  [[ "${feat_anomaly:-}" == on ]] && sget "/api/${org}/anomaly_detection" && jq -r '.[]? | "anomalies\t\(.name)"' <<<"$BODY" >> "$out"
  if [[ "${feat_downtimes:-}" == on ]]; then
    sget "/api/v2/${org}/downtimes" && jq -r '.items[]? | "downtimes\t\(.name)"' <<<"$BODY" >> "$out"
    sget "/api/v2/${org}/folders/downtimes" && jq -r '.list[]? | "folders_downtimes\t\(.name)"' <<<"$BODY" >> "$out"
  fi
  [[ "${feat_patterns:-}" == on ]] && sget "/api/${org}/re_patterns" && jq -r '.patterns[]? | "regex_patterns\t\(.name)"' <<<"$BODY" >> "$out"
  if [[ "${feat_oncall:-}" == on ]]; then
    sget "/api/${org}/oncall/teams" && jq -r '.[]? | "oncall_teams\t\(.name)"' <<<"$BODY" >> "$out"
    # A rule has no name; its sorted dimension values stand in for one, and this run's rule claims service=<P>_svc.
    sget "/api/${org}/oncall/ownership" && jq -r '.[]? | "ownership_rules\t\(.dimensions | [.[]] | sort | join(","))"' <<<"$BODY" >> "$out"
  fi
  synthetic_list "${work}/syn" || err=1
  awk -F'\t' '{ print "synthetics\t" $1 }' "${work}/syn" >> "$out"
  LC_ALL=C sort -o "$out" "$out"
  return "$err"
}

# synthetic_list FILE: every synthetic check as "name<TAB>id<TAB>folder" lines, page by page; nothing when synthetics are off.
synthetic_list() {
  local page=0
  : > "$1"
  while :; do
    call GET "/api/${org}/synthetics?page=${page}&page_size=500"
    [[ "$CODE" == 404 && "$BODY" != *'"code"'* ]] && return 0
    [[ "$CODE" == 2* ]] || { echo "GET synthetics page ${page} answered ${CODE}: ${BODY:0:300}" >&2; return 1; }
    jq -r '.checks[]? | "\(.name)\t\(.id)\t\(.folder_id)"' <<<"$BODY" >> "$1"
    [[ "$(jq '.checks | length' <<<"$BODY")" -lt 500 ]] && return 0
    page=$((page + 1))
  done
}

# not_ours FILE: the snapshot lines of objects this run did not create.
# The server names a traces stream's time index trace_time_index_<stream>, so that metadata stream is the run's too.
not_ours() { awk -F'\t' -v p="$P" 'index($2, p) != 1 && index($2, "trace_time_index_" p) != 1' "$1"; }
ours() { awk -F'\t' -v p="$P" 'index($2, p) == 1 || index($2, "trace_time_index_" p) == 1' "$1"; }
counts() { cut -f1 "$1" | sort | uniq -c | awk '{printf "%s=%s ", $2, $1}'; }

# ingest_logs STREAM: one record into a stream of this run.
ingest() {
  local kind="$1" stream="$2" now
  is_ours "$stream" || die "refusing to ingest into ${stream}"
  now=$(($(date +%s) * 1000000))
  case "$kind" in
    logs)
      call POST "/api/${org}/${stream}/_json" -H 'Content-Type: application/json' \
        --data-binary "[{\"_timestamp\":${now},\"level\":\"info\",\"message\":\"o2e2e\"}]" ;;
    metrics)
      call POST "/api/${org}/ingest/metrics/_json" -H 'Content-Type: application/json' \
        --data-binary "[{\"__name__\":\"${stream}\",\"__type__\":\"gauge\",\"_timestamp\":${now},\"value\":1,\"o2e2e\":\"1\"}]" ;;
    traces)
      call POST "/api/${org}/v1/traces" -H 'Content-Type: application/json' -H "stream-name: ${stream}" \
        --data-binary "{\"resourceSpans\":[{\"resource\":{\"attributes\":[{\"key\":\"service.name\",\"value\":{\"stringValue\":\"o2e2e\"}}]},\"scopeSpans\":[{\"spans\":[{\"traceId\":\"5b8efff798038103d269b633813fc60c\",\"spanId\":\"eee19b7ec3c1b174\",\"name\":\"o2e2e\",\"kind\":1,\"startTimeUnixNano\":\"$((now * 1000))\",\"endTimeUnixNano\":\"$((now * 1000 + 1000000))\"}]}]}]}" ;;
  esac
  [[ "$CODE" == 2* ]] && echo "ingested into ${kind}/${stream}" || echo "ingest ${kind}/${stream} answered ${CODE}: ${BODY:0:300}" >&2
}

# render FILE: a fixture with the run prefix, its kebab form and the organization filled in, to stdout.
render() {
  local s
  s="$(<"$1")"
  s="${s//__P__/$P}"; s="${s//__K__/$K}"; s="${s//__ORG__/$org}"; s="${s//__LOC__/${syn_location:-}}"
  s="${s//__DT_START__/${dt_start:-}}"; s="${s//__DT_END__/${dt_end:-}}"
  printf '%s\n' "$s"
}

# wait_synced RESOURCE: generation observed and Ready, polling every 2s.
wait_synced() {
  local res="$1" gen obs
  for _ in $(seq 1 60); do
    gen=$(kget "$res" -o jsonpath='{.metadata.generation}')
    obs=$(kget "$res" -o jsonpath='{.status.observedGeneration}')
    if [[ "$gen" == "$obs" ]] && kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=1s >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "${res} did not sync generation ${gen} (observed ${obs}): $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')" >&2
  return 1
}

# server_alert NAME: the alert's list entry as JSON, or empty.
server_alert() {
  get "/api/v2/${org}/alerts" >/dev/null && jq -c --arg n "$1" '[.list[]? | select(.name == $n)] | first // empty' <<<"$BODY"
}

# dashboard_folder TITLE: the folder name a dashboard titled TITLE is in now, from a fresh listing.
dashboard_folder() {
  local fid fname
  get "/api/v2/${org}/folders/dashboards" >/dev/null || return 0
  jq -r --arg p "$P" '.list[]? | select(.name | startswith($p)) | "\(.folderId)\t\(.name)"' <<<"$BODY" > "${work}/our-dash-folders"
  while IFS=$'\t' read -r fid fname; do
    get "/api/${org}/dashboards?folder=${fid}" >/dev/null || continue
    if jq -e --arg t "$1" '[.dashboards[]? | select((.title // .v8.title) == $t)] | length > 0' <<<"$BODY" >/dev/null; then
      echo "$fname"
    fi
  done < "${work}/our-dash-folders"
}

# sweep: deletes every object of this run still on the server, children before their folders.
sweep() {
  local name id fid t
  sweep_enterprise
  # Composites, then SLOs (which take their SLO alerts along), then alerts: the server refuses to delete an alert
  # a composite still uses or an SLO measures.
  get "/api/v2/${org}/alerts" && jq -r '.list[]? | "\(if .alert_type == "composite" then 0 else 1 end)\t\(.name)\t\(.alert_id)\t\(.folder_id)"' <<<"$BODY" | sort > "${work}/a"
  while IFS=$'\t' read -r kind name id fid; do
    [[ "$kind" == 0 ]] && is_ours "$name" && guarded_delete "$name" "/api/v2/${org}/alerts/${id}?folder=${fid}"
  done < "${work}/a"
  # Enterprise authorizes an SLO as an alert of the folder the request names; a folder still holding an SLO is kept.
  : > "${work}/keep-folders"
  get "/api/${org}/slos" && jq -r '.list[]? | "\(.name)\t\(.id)\t\(.folder_id)"' <<<"$BODY" > "${work}/l"
  while IFS=$'\t' read -r name id fid; do
    is_ours "$name" || continue
    guarded_delete "$name" "/api/${org}/slos/${id}?folder=${fid}"
    [[ "$CODE" == 2* || "$CODE" == 404 ]] || echo "$fid" >> "${work}/keep-folders"
  done < "${work}/l"
  while IFS=$'\t' read -r kind name id fid; do
    [[ "$kind" == 1 ]] && is_ours "$name" && guarded_delete "$name" "/api/v2/${org}/alerts/${id}?folder=${fid}"
  done < "${work}/a"
  synthetic_list "${work}/l" || true
  while IFS=$'\t' read -r name id fid; do
    is_ours "$name" && guarded_delete "$name" "/api/${org}/synthetics/${id}?folder=${fid}"
  done < "${work}/l"
  get "/api/${org}/pipelines" && jq -r '.list[]? | "\(.name)\t\(.pipeline_id)"' <<<"$BODY" > "${work}/l"
  while IFS=$'\t' read -r name id; do
    is_ours "$name" && guarded_delete "$name" "/api/${org}/pipelines/${id}"
  done < "${work}/l"
  get "/api/v2/${org}/folders/dashboards" && jq -r '.list[]? | "\(.folderId)"' <<<"$BODY" > "${work}/f"
  while read -r fid; do
    get "/api/${org}/dashboards?folder=${fid}" || continue
    jq -r '.dashboards[]? | "\(.title // .v8.title)\t\(.dashboard_id // .v8.dashboardId)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/dashboards/${id}?folder=${fid}"
    done < "${work}/l"
  done < "${work}/f"
  for t in "" "?module=pipeline"; do
    get "/api/${org}/alerts/destinations${t}" && jq -r '.[]?.name' <<<"$BODY" > "${work}/l"
    while read -r name; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/alerts/destinations/${name}"
    done < "${work}/l"
  done
  get "/api/${org}/alerts/templates" && jq -r '.[]?.name' <<<"$BODY" > "${work}/l"
  while read -r name; do
    is_ours "$name" && guarded_delete "$name" "/api/${org}/alerts/templates/${name}"
  done < "${work}/l"
  get "/api/${org}/functions" && jq -r '.list[]?.name' <<<"$BODY" > "${work}/l"
  while read -r name; do
    is_ours "$name" && guarded_delete "$name" "/api/${org}/functions/${name}"
  done < "${work}/l"
  for t in alerts dashboards synthetics downtimes; do
    get "/api/v2/${org}/folders/${t}" && jq -r '.list[]? | "\(.name)\t\(.folderId)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      if is_ours "$name" && grep -qxF "$id" "${work}/keep-folders" 2>/dev/null; then
        echo "kept folder ${name}: an SLO of this run could not be deleted from it" >&2
        continue
      fi
      is_ours "$name" && guarded_delete "$name" "/api/v2/${org}/folders/${t}/${id}"
    done < "${work}/l"
  done
  get "/api/${org}/savedviews" && jq -r '.views[]? | "\(.view_name)\t\(.view_id)"' <<<"$BODY" > "${work}/l"
  while IFS=$'\t' read -r name id; do
    is_ours "$name" && guarded_delete "$name" "/api/${org}/savedviews/${id}"
  done < "${work}/l"
  for t in logs metrics traces metadata file_list; do
    get "/api/${org}/streams?type=${t}" && jq -r '.list[]?.name' <<<"$BODY" > "${work}/l"
    while read -r name; do
      if [[ "$t" == metadata || "$t" == file_list ]] && [[ "$name" == trace_time_index_* ]] && is_ours "${name#trace_time_index_}"; then
        # The guard checks the traced stream's name, which must start with the run prefix.
        guarded_delete "${name#trace_time_index_}" "/api/${org}/streams/trace_time_index_${name#trace_time_index_}?type=${t}"
      else
        is_ours "$name" && guarded_delete "$name" "/api/${org}/streams/${name}?type=${t}"
      fi
    done < "${work}/l"
  done
  return 0
}

# sweep_enterprise: deletes this run's Enterprise objects, guarded by the prefix like every other delete.
sweep_enterprise() {
  local name id rest
  if [[ "${feat_patterns:-}" == on ]]; then
    # Associations live on this run's streams; removing them lets the run's patterns be deleted.
    get "/api/${org}/streams/${P}_redact/schema?type=logs" >/dev/null 2>&1 &&
      jq -c '[.pattern_associations[]?]' <<<"$BODY" > "${work}/assoc" 2>/dev/null &&
      [[ "$(cat "${work}/assoc")" != "[]" && -s "${work}/assoc" ]] &&
      guarded_put "${P}_redact" "/api/${org}/streams/${P}_redact/settings?type=logs" "{\"pattern_associations\":{\"add\":[],\"remove\":$(cat "${work}/assoc")}}"
    get "/api/${org}/re_patterns" && jq -r '.patterns[]? | "\(.name)\t\(.id)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/re_patterns/${id}"
    done < "${work}/l"
  fi
  if [[ "${feat_oncall:-}" == on ]]; then
    get "/api/${org}/oncall/ownership" && jq -r '.[]? | "\(.dimensions | [.[]] | sort | join(","))\t\(.id)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/oncall/ownership/${id}"
    done < "${work}/l"
    get "/api/${org}/oncall/teams" && jq -r '.[]? | "\(.name)\t\(.id)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/oncall/teams/${id}"
    done < "${work}/l"
  fi
  if [[ "${feat_downtimes:-}" == on ]]; then
    get "/api/v2/${org}/downtimes" && jq -r '.items[]? | "\(.name)\t\(.id)\t\(.status)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id rest; do
      is_ours "$name" || continue
      [[ "$rest" == active || "$rest" == scheduled ]] && call POST "/api/v2/${org}/downtimes/${id}/cancel"
      guarded_delete "$name" "/api/v2/${org}/downtimes/${id}"
    done < "${work}/l"
  fi
  if [[ "${feat_anomaly:-}" == on ]]; then
    get "/api/${org}/anomaly_detection" && jq -r '.[]? | "\(.name)\t\(.anomaly_id)"' <<<"$BODY" > "${work}/l"
    while IFS=$'\t' read -r name id; do
      is_ours "$name" && guarded_delete "$name" "/api/${org}/anomaly_detection/${id}"
    done < "${work}/l"
  fi
  # Integrations are found by the IDs this run recorded, never by listing them.
  if [[ -s "${work}/incidents" ]]; then
    while IFS=$'\t' read -r name id; do
      call GET "/api/v2/${org}/incidents/integrations/${id}/senders"
      [[ "$CODE" == 404 ]] && continue
      guarded_delete "$name" "/api/v2/${org}/incidents/integrations/${id}"
    done < "${work}/incidents"
  fi
  return 0
}

# slo_slices_cleanup: the server creates its internal logs stream slo_slices with an organization's first SLO. It is
# deleted only when this run's preflight did not have it and no SLO is left; otherwise it is kept and reported.
slices_deleted=0
slo_slices_cleanup() {
  grep -qx $'streams_logs\tslo_slices' "${work}/pre.snap" && return 0
  get "/api/${org}/streams?type=logs" >/dev/null || return 0
  jq -e '[.list[]? | select(.name == "slo_slices")] | length > 0' <<<"$BODY" >/dev/null || return 0
  if ! get "/api/${org}/slos" >/dev/null; then
    diffc "teardown: kept slo_slices, which this run's SLO made the server create: the SLO list could not be read"
    return 0
  fi
  if [[ "$(jq '.list | length' <<<"$BODY")" != 0 ]]; then
    diffc "teardown: kept slo_slices, which this run's SLO made the server create: SLOs still exist ($(jq -r '[.list[].name] | join(", ")' <<<"$BODY"))"
    return 0
  fi
  call DELETE "/api/${org}/streams/slo_slices?type=logs"
  if [[ "$CODE" == 2* ]]; then
    slices_deleted=1
    echo "deleted slo_slices, created by the server for this run's SLO and absent before it"
  else
    diffc "teardown: deleting slo_slices answered ${CODE}: ${BODY:0:200}"
  fi
}

teardown() {
  local rc=$?
  set +e
  trap - EXIT
  if ((cluster_up)); then
    # Integrations are swept by ID, since listing them creates the organization's default integration.
    for res in $(kget incidentintegrations.openobserve.ai -o name); do
      iid=$(kget "$res" -o jsonpath='{.status.integrationId}')
      [[ -n "$iid" ]] && printf '%s\t%s\n' "$(kget "$res" -o jsonpath='{.spec.name}')" "$iid" >> "${work}/incidents"
    done
    log "teardown: delete the custom resources through the operator"
    for kind in streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai synthetics.openobserve.ai compositealerts.openobserve.ai savedviews.openobserve.ai streams.openobserve.ai prometheusrulebindings dashboards pipelines slos.openobserve.ai alerts functions destinations alerttemplates folders.openobserve.ai; do
      kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=180s >/dev/null 2>&1 || echo "delete ${kind} did not finish"
    done
  fi
  if [[ -s "${work}/pre.snap" ]]; then
    log "teardown: server-side sweep of ${P}* objects"
    sweep
    slo_slices_cleanup
    log "teardown: compare the server with the preflight snapshot"
    if snapshot "${work}/post.snap"; then
      not_ours "${work}/pre.snap" > "${work}/pre.other"
      not_ours "${work}/post.snap" > "${work}/post.other"
      echo "before: $(counts "${work}/pre.other")"
      echo "after:  $(counts "${work}/post.other")"
      comm -23 "${work}/pre.other" "${work}/post.other" > "${work}/gone"
      comm -13 "${work}/pre.other" "${work}/post.other" > "${work}/new"
      # Another o2e2e run against the same server creates and deletes its own prefixed objects meanwhile.
      other_runs=$(cat "${work}/gone" "${work}/new" | awk -F'\t' 'index($2, "o2e2e_") == 1 || index($2, "trace_time_index_o2e2e_") == 1' | wc -l | tr -d ' ')
      awk -F'\t' 'index($2, "o2e2e_") != 1 && index($2, "trace_time_index_o2e2e_") != 1' "${work}/gone" > "${work}/gone.real"
      # Creating the organization's first SLO makes the server create its internal slo_slices stream.
      if grep -qx $'streams_logs\tslo_slices' "${work}/new" && ((slices_deleted)); then
        echo "slo_slices is still listed: OpenObserve deletes streams asynchronously"
      fi
      awk -F'\t' -v d="$slices_deleted" 'index($2, "o2e2e_") != 1 && index($2, "trace_time_index_o2e2e_") != 1 &&
        !(d == 1 && $1 == "streams_logs" && $2 == "slo_slices")' "${work}/new" > "${work}/new.real"
      if [[ ! -s "${work}/gone.real" && ! -s "${work}/new.real" ]]; then
        pass "snapshot: every non-${P} object is exactly as before (names and counts per type)"
      else
        sed 's/^/  GONE (was there before the run): /' "${work}/gone.real"
        sed 's/^/  NEW (appeared during the run, not created by it): /' "${work}/new.real"
        failc "snapshot: non-${P} objects differ from the preflight snapshot (see GONE/NEW above)"
      fi
      if ((other_runs > 0)); then
        awk -F'\t' 'index($2, "o2e2e_") == 1 || index($2, "trace_time_index_o2e2e_") == 1' "${work}/gone" | sed 's/^/  other o2e2e run: gone /'
        awk -F'\t' 'index($2, "o2e2e_") == 1 || index($2, "trace_time_index_o2e2e_") == 1' "${work}/new" | sed 's/^/  other o2e2e run: new /'
        echo "note: ${other_runs} change(s) belong to another o2e2e run's own prefix, not to ${P}; reported, not counted"
      fi
      if ours "${work}/post.snap" | grep -q .; then
        ours "${work}/post.snap" | sed 's/^/  left: /'
        if ours "${work}/post.snap" | cut -f1 | grep -qv '^streams_'; then
          failc "teardown: objects of this run are still on the server"
        else
          echo "only stream deletions of this run are still pending on the server (OpenObserve deletes streams asynchronously)"
        fi
      else
        pass "teardown: no ${P}* object left on the server"
      fi
    else
      failc "teardown: could not take the closing snapshot"
    fi
  fi
  if ((cluster_up)) && [[ "${KEEP_CLUSTER:-0}" != 1 ]]; then
    kind delete cluster --name "$cluster" >/dev/null 2>&1 && echo "deleted kind cluster ${cluster}"
  fi
  rm -rf "$work"
  log "summary (prefix ${P}, HTTP 429 retries: ${throttled})"
  printf '%s\n' "${results[@]}"
  if ((failures)) || ((rc)); then
    echo "FAILED (${failures} check(s), exit ${rc})"
    exit 1
  fi
  echo "PASSED"
}
trap teardown EXIT

log "run prefix ${P}"

log "Enterprise features (read-only probes)"
call GET /config
[[ "$CODE" == 2* ]] || call GET "/api/${org}/config"
build_type="$(jq -r '.build_type // "unknown"' <<<"$BODY" 2>/dev/null || echo unknown)"
# feature PATH: on, "open source", or the reason it is off; the incident check reads a missing ID's senders, not the list.
feature() {
  call GET "$1" >&2
  local msg
  msg="$(jq -r '.message? // empty' <<<"$BODY" 2>/dev/null || true)"
  if [[ "$CODE" == 2* || ( "$CODE" == 404 && "$msg" == "Integration not found" ) ]]; then
    echo on
  elif [[ "$build_type" == opensource || "$msg" == "Not Supported" ]]; then
    echo "open source"
  else
    echo "off (HTTP ${CODE} ${msg:-${BODY:0:80}})"
  fi
}
feat_anomaly=$(feature "/api/${org}/anomaly_detection")
feat_downtimes=$(feature "/api/v2/${org}/downtimes")
feat_patterns=$(feature "/api/${org}/re_patterns")
feat_oncall=$(feature "/api/${org}/oncall/teams")
feat_incidents=$(feature "/api/v2/${org}/incidents/integrations/o2e2e-preflight-missing/senders")
echo "build_type ${build_type}: anomaly alerts ${feat_anomaly}; downtimes ${feat_downtimes}; regex patterns ${feat_patterns}; on-call ${feat_oncall}; incident integrations ${feat_incidents}"
dt_start="$(date -u -v+30d +%Y-%m-%dT00:00:00Z 2>/dev/null || date -u -d '+30 days' +%Y-%m-%dT00:00:00Z)"
dt_end="$(date -u -v+30d +%Y-%m-%dT01:00:00Z 2>/dev/null || date -u -d '+30 days' +%Y-%m-%dT01:00:00Z)"

log "preflight: snapshot and collision check"
snapshot "${work}/pre.snap" || die "could not snapshot the server"
echo "objects: $(counts "${work}/pre.snap")"
if ours "${work}/pre.snap" | grep -q .; then
  ours "${work}/pre.snap" | sed 's/^/  collision: /'
  rm -f "${work}/pre.snap"
  die "objects named ${P}* already exist; nothing was created"
fi
if old=$(grep -c $'\to2e2e_' "${work}/pre.snap") && ((old > 0)); then
  echo "note: ${old} object(s) from earlier o2e2e runs exist; they are not this run's and are left alone"
fi

log "edition"
call GET /config
[[ "$CODE" == 2* ]] || call GET "/api/${org}/config"
edition="$(jq -r '.build_type // "unknown"' <<<"$BODY" 2>/dev/null || echo unknown)"
echo "build_type: ${edition}"

log "synthetics"
syn_location=""
call GET "/api/${org}/synthetics/locations"
if [[ "$CODE" == 404 && "$BODY" != *'"code"'* ]]; then
  synthetics="synthetics are switched off on this server (their routes answer 404)"
elif [[ "$CODE" != 2* ]]; then
  synthetics="the locations list answered ${CODE}"
else
  syn_location=$(jq -r '[.locations[]? | select(.kind == "public" and .enabled and .status == "online" and ((.types // []) | index("http")))][0].id // empty' <<<"$BODY")
  if [[ -n "$syn_location" ]]; then synthetics=on; else synthetics="no online public location probes http here"; fi
fi
echo "synthetics: ${synthetics}${syn_location:+, location ${syn_location}}"

log "SLOs"
# The by-ID SLO routes are checked before the handler, so a missing ID answers 404 only where this account may use them.
call GET "/api/${org}/slos/o2e2e-preflight-missing?folder=default"
case "$CODE" in
  404) slos=on ;;
  *) slos="this account may create SLOs but not read, update or delete one by ID (GET /slos/{id} answered ${CODE}), so a test SLO could not be removed" ;;
esac
echo "slos: ${slos}"

log "streams ${P}_*"
ingest logs "${P}_logs"
ingest logs "${P}_pipein"
ingest logs "${P}_redact"
ingest metrics "${P}_metric"
ingest traces "${P}_traces"
want="streams_logs	${P}_logs
streams_logs	${P}_pipein
streams_logs	${P}_redact
streams_metrics	${P}_metric
streams_traces	${P}_traces"
for i in $(seq 1 40); do
  : > "${work}/s"
  for t in logs metrics traces; do
    get "/api/${org}/streams?type=${t}" && jq -r --arg t "$t" --arg p "$P" '.list[]? | select(.name | startswith($p)) | "streams_\($t)\t\(.name)"' <<<"$BODY" >> "${work}/s"
  done
  if [[ "$(LC_ALL=C sort "${work}/s")" == "$(LC_ALL=C sort <<<"$want")" ]]; then
    pass "streams: logs, metrics and traces streams of this run exist (after ${i} check(s))"
    break
  fi
  ((i == 40)) && { failc "streams: not all streams appeared: $(tr '\n' ' ' < "${work}/s")"; exit 1; }
  sleep 3
done

log "kind cluster ${cluster} and the operator"
[[ -x "${chart_src}/scripts/sync-crds.sh" ]] || die "no chart at ${chart_src}; clone github.com/openobserve/openobserve-helm-chart next to this repository or set CHART_DIR"
chart="${work}/o2-k8s-operator"
cp -R "$chart_src" "$chart"
OUT="${chart}/templates/crds" "${chart}/scripts/sync-crds.sh" "$root"
"${root}/scripts/chart-parity.sh" "$chart"
if ! kind get clusters | grep -qx "$cluster"; then
  kind create cluster --name "$cluster" --wait 120s >/dev/null
fi
cluster_up=1
kind get kubeconfig --name "$cluster" > "$KUBECONFIG"
docker build -q -t "$operator_image" "$root" >/dev/null
kind load docker-image "$operator_image" --name "$cluster" >/dev/null
kubectl apply --server-side -f "$promrule_crd" >/dev/null
kubectl wait --for condition=established --timeout=60s crd/prometheusrules.monitoring.coreos.com >/dev/null
helm upgrade --install "$release" "$chart" --namespace "$ns" --create-namespace \
  --set image.repository=o2operator --set image.tag=e2e --set image.pullPolicy=IfNotPresent \
  --set "config.allowedEndpoints={${endpoint}}" --set config.allowInsecureEndpoints=false \
  --set config.resyncIntervalSeconds=60 --set rbac.secretsWrite=true \
  --wait --timeout 5m >/dev/null
kubectl -n "$ns" rollout status "deploy/${release}" --timeout=120s

log "Config ${K}-config"
kubectl -n "$ns" create secret generic "${K}-creds" \
  --from-env-file=<(printf 'username=%s\npassword=%s\n' "$O2_E2E_USERNAME" "$O2_E2E_PASSWORD") >/dev/null
for i in $(seq 1 30); do
  if kubectl -n "$ns" apply -f - >/dev/null 2>"${work}/err" <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: ${K}-config
spec:
  endpoint: ${endpoint}
  organization: ${org}
  credentialsSecretRef:
    name: ${K}-creds
    key: password
YAML
  then break; fi
  grep -q 'failed calling webhook' "${work}/err" || { cat "${work}/err"; exit 1; }
  sleep 2
done
if kubectl -n "$ns" wait --for=condition=Ready "config/${K}-config" --timeout=180s >/dev/null; then
  pass "edition: build_type ${edition} accepted; Config Ready ($(kget "config/${K}-config" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}'))"
else
  failc "edition: Config not Ready: $(kget "config/${K}-config" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  exit 1
fi

ent_kinds_list="anomalyalerts.openobserve.ai downtimes.openobserve.ai regexpatterns.openobserve.ai streampatternassociations.openobserve.ai oncallteams.openobserve.ai oncallownershiprules.openobserve.ai incidentintegrations.openobserve.ai"

log "create every kind"
# apply_doc YAML: one object, retried while the server rate-limits the webhook's lookups or the webhook is starting.
apply_doc() {
  local doc="$1" out attempt
  for attempt in 1 2 3 4 5 6; do
    if out=$(printf '%s\n' "$doc" | kubectl -n "$ns" apply -f - 2>&1); then
      echo "$out"
      return 0
    fi
    if grep -q -e 'rate_limit_exceeded' -e '(status 429)' <<<"$out"; then
      throttled=$((throttled + 1))
      echo "rate limited (attempt ${attempt}), retrying in $((attempt * 15))s: $(grep -o '"message":"[^"]*"' <<<"$out" | head -1)"
      sleep $((attempt * 15))
    elif grep -q 'failed calling webhook' <<<"$out"; then
      sleep 3
    else
      echo "$out" >&2
      return 1
    fi
  done
  echo "$out" >&2
  return 1
}
for f in "${root}"/test/e2e/remote/[0-9]*.yaml; do
  ent_feat=""
  case "$f" in
    *97-anomaly.yaml) ent_feat="$feat_anomaly" ;;
    *97-downtime.yaml) ent_feat="$feat_downtimes" ;;
    *97-patterns.yaml) ent_feat="$feat_patterns" ;;
    *97-oncall.yaml) ent_feat="$feat_oncall" ;;
    *97-incident.yaml) ent_feat="$feat_incidents" ;;
  esac
  if [[ -n "$ent_feat" && "$ent_feat" != on && "$ent_feat" != "open source" ]]; then
    results+=("SKIP  $(basename "$f" .yaml | sed 's/^97-//'): ${ent_feat}")
    continue
  fi
  if [[ "$f" == *synthetics.yaml && "$synthetics" != on ]]; then
    results+=("SKIP  synthetics: ${synthetics}")
    continue
  fi
  if [[ "$f" == *slos.yaml && "$slos" != on ]]; then
    diffc "slo: SKIP, ${slos}"
    continue
  fi
  render "$f" | awk -v dir="${work}/docs" -v base="$(basename "$f" .yaml)" 'BEGIN { n = 0; system("mkdir -p " dir) } /^---$/ { n++; next } { print > (dir "/" base "-" n ".yaml") }'
done
for d in "${work}"/docs/*.yaml; do
  grep -q '^kind:' "$d" || continue
  what="$(awk '/^kind:/ { k = $2 } /^  name:/ && !n { n = $2 } END { print k "/" n }' "$d")"
  if apply_doc "$(<"$d")" 2>"${work}/err"; then
    :
  elif [[ "$what" == Function/* ]] && grep -q 'Access to this endpoint is blocked' "${work}/err"; then
    diffc "function test: the server blocks the function test API (HTTP 403 'Access to this endpoint is blocked'), so the webhook rejects ${what} with spec.test.enabled; retried without the test"
    if apply_doc "$(sed 's/^    enabled: true$/    enabled: false/' "$d")"; then
      pass "apply ${what} without the function test"
    else
      failc "apply ${what} without the function test: $(cat "${work}/err")"
    fi
  else
    failc "apply ${what}: $(cat "${work}/err")"
  fi
  sleep 3
done
for kind in folders.openobserve.ai alerttemplates destinations functions alerts pipelines dashboards prometheusrulebindings streams.openobserve.ai savedviews.openobserve.ai compositealerts.openobserve.ai slos.openobserve.ai synthetics.openobserve.ai anomalyalerts.openobserve.ai downtimes.openobserve.ai regexpatterns.openobserve.ai streampatternassociations.openobserve.ai oncallteams.openobserve.ai oncallownershiprules.openobserve.ai incidentintegrations.openobserve.ai; do
  for res in $(kget "$kind" -o name); do
    if [[ "$edition" == opensource && "$kind" == *.openobserve.ai && " ${ent_kinds_list} " == *" ${kind} "* ]]; then
      reason=""
      for _ in $(seq 1 45); do
        reason=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
        [[ "$reason" == EnterpriseRequired ]] && break
        sleep 2
      done
      if [[ "$reason" == EnterpriseRequired ]]; then
        pass "open source: ${res} reports EnterpriseRequired ($(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-80))"
      else
        failc "open source: ${res} reason '${reason}', want EnterpriseRequired: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
      fi
      continue
    fi
    if kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=180s >/dev/null 2>&1; then
      pass "ready: ${res}"
    else
      why=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')
      if [[ "$edition" == opensource && "$why" == *"Not supported in the open source version"* ]]; then
        diffc "ready: ${res}: open source refuses it (${why})"
        oss_refused+=" ${res##*/} "
      else
        failc "ready: ${res}: ${why}"
      fi
    fi
  done
done

log "server state"
check_named() {
  local label="$1" path="$2" filter="$3" name="$4"
  get "$path" >/dev/null || { failc "server: ${label} ${name}: list failed"; return; }
  if jq -e --arg n "$name" "$filter" <<<"$BODY" >/dev/null; then
    pass "server: ${label} ${name} exists"
  else
    failc "server: ${label} ${name} not found"
  fi
}
check_named template "/api/${org}/alerts/templates" '[.[]? | select(.name == $n)] | length == 1' "${P}_tpl"
check_named "alert destination" "/api/${org}/alerts/destinations" '[.[]? | select(.name == $n and (.url | startswith("https://example.com/")))] | length == 1' "${P}_dest"
[[ "$oss_refused" == *" ${K}-pdest "* ]] || check_named "pipeline destination" "/api/${org}/alerts/destinations?module=pipeline" '[.[]? | select(.name == $n and (.url | startswith("https://example.com/")))] | length == 1' "${P}_pdest"
check_named function "/api/${org}/functions" '[.list[]? | select(.name == $n)] | length == 1' "${P}_fn"
for p in pipe_rt pipe_sql; do
  check_named "disabled pipeline" "/api/${org}/pipelines" '[.list[]? | select(.name == $n and .enabled == false)] | length == 1' "${P}_${p}"
done
for a in alert_sql alert_promql alert_custom alert_rt alert_traces prom; do
  folder="${P}_alerts"
  [[ "$a" == prom ]] && folder="${P}_prom"
  s="$(server_alert "${P}_${a}")"
  if [[ -z "$s" ]]; then
    failc "server: alert ${P}_${a} not found"
  elif jq -e --arg f "$folder" '.enabled == false and .folder_name == $f' <<<"$s" >/dev/null; then
    pass "server: alert ${P}_${a} exists, disabled, in folder ${folder}"
  else
    failc "server: alert ${P}_${a} is $(jq -c '{enabled, folder_name}' <<<"$s"), want disabled in ${folder}"
  fi
done
for d in dash1:dash_a dash2:dash_b; do
  f="$(dashboard_folder "${P}_${d%%:*}")"
  if [[ "$f" == "${P}_${d##*:}" ]]; then
    pass "server: dashboard ${P}_${d%%:*} exists in folder ${f}"
  else
    failc "server: dashboard ${P}_${d%%:*} found in folder '${f}', want ${P}_${d##*:}"
  fi
done

log "updates keep identity"
dash="dashboard/${K}-dash1"
before=$(kget "$dash" -o jsonpath='{.status.dashboardId}')
kubectl -n "$ns" patch "$dash" --type=merge -p '{"spec":{"description":"o2e2e edited"}}' >/dev/null 2>&1 || true
if wait_synced "$dash" && [[ "$(kget "$dash" -o jsonpath='{.status.dashboardId}')" == "$before" && -n "$before" ]]; then
  pass "update: dashboard edit kept id ${before}"
else
  failc "update: dashboard edit changed id ${before} -> $(kget "$dash" -o jsonpath='{.status.dashboardId}')"
fi
kubectl -n "$ns" patch "$dash" --type=merge -p "{\"spec\":{\"folderName\":\"${P}_dash_b\"}}" >/dev/null 2>&1 || true
if wait_synced "$dash" && [[ "$(kget "$dash" -o jsonpath='{.status.dashboardId}')" == "$before" ]] &&
  [[ "$(dashboard_folder "${P}_dash1")" == "${P}_dash_b" ]]; then
  pass "update: dashboard folder move kept id ${before} and the server shows it in ${P}_dash_b"
else
  failc "update: dashboard folder move: id $(kget "$dash" -o jsonpath='{.status.dashboardId}'), server folder '$(dashboard_folder "${P}_dash1")'"
fi
alert="alert/${K}-alert-sql"
aid=$(kget "$alert" -o jsonpath='{.status.openobserveId}')
kubectl -n "$ns" patch "$alert" --type=merge -p "{\"spec\":{\"folderName\":\"${P}_alerts2\"}}" >/dev/null 2>&1 || true
s=""
wait_synced "$alert" && s="$(server_alert "${P}_alert_sql")"
if [[ -n "$aid" && "$(jq -r '.alert_id' <<<"${s:-null}")" == "$aid" && "$(jq -r '.folder_name' <<<"${s:-null}")" == "${P}_alerts2" ]] &&
  jq -e '.enabled == false' <<<"$s" >/dev/null; then
  pass "update: alert folder move kept id ${aid}, now in ${P}_alerts2, still disabled"
else
  failc "update: alert folder move: id ${aid}, server $(jq -c '{alert_id, folder_name, enabled}' <<<"${s:-null}")"
fi
alert="alert/${K}-alert-custom"
aid=$(kget "$alert" -o jsonpath='{.status.openobserveId}')
kubectl -n "$ns" patch "$alert" --type=merge -p '{"spec":{"description":"o2e2e field update"}}' >/dev/null 2>&1 || true
s=""
wait_synced "$alert" && s="$(server_alert "${P}_alert_custom")"
if [[ -n "$aid" && "$(jq -r '.alert_id' <<<"${s:-null}")" == "$aid" && "$(jq -r '.description' <<<"${s:-null}")" == "o2e2e field update" ]] &&
  jq -e --arg f "${P}_alerts" '.enabled == false and .folder_name == $f' <<<"$s" >/dev/null; then
  pass "update: alert field update applied, id ${aid}, folder and disabled state preserved"
else
  failc "update: alert field update: id ${aid}, server $(jq -c '{alert_id, description, enabled, folder_name}' <<<"${s:-null}")"
fi

log "spec.name is immutable"
for res in "function/${K}-fn" "pipeline/${K}-pipe-sql" "alerttemplate/${K}-tpl" "destination/${K}-dest"; do
  if out=$(kubectl -n "$ns" patch "$res" --type=merge -p "{\"spec\":{\"name\":\"${P}_renamed\"}}" 2>&1); then
    failc "immutability: ${res} accepted a spec.name change"
  elif grep -q 'cannot be changed' <<<"$out"; then
    pass "immutability: ${res} refused a spec.name change"
  else
    failc "immutability: ${res} refused for another reason: ${out}"
  fi
done

log "optional settings reach the server"
aid=$(kget alert/"${K}-alert-settings" -o jsonpath='{.status.openobserveId}')
get "/api/v2/${org}/alerts/${aid}" >/dev/null || true
a="$BODY"
expect "settings: template" "$a" .template "\"${P}_tpl\""
expect "settings: pending_period_sec" "$a" .pending_period_sec 300
expect "settings: notify_on_recovery" "$a" .notify_on_recovery true
expect "settings: recovery_destinations" "$a" .recovery_destinations "[\"${P}_dest\"]"
expect "settings: keep_firing_for" "$a" .keep_firing_for 600
expect "settings: suppress_repeats" "$a" .suppress_repeats true
if [[ "$(jq -c .warning_destinations <<<"$a")" == null ]]; then
  diffc "settings: warning_destinations dropped by this server (needs OpenObserve v1.3.0-rc1 or later)"
else
  expect "settings: warning_destinations" "$a" .warning_destinations "[\"${P}_dest\"]"
fi
expect "settings: runbook_url" "$a" .runbook_url '"https://example.com/o2e2e/runbook"'
expect "settings: priority" "$a" .priority 3
expect "settings: tags" "$a" '.tags | sort' "[\"o2e2e\",\"${P}\"]"
expect "settings: trigger warning_threshold" "$a" .trigger_condition.warning_threshold 500000
expect "settings: trigger notify_on_warning" "$a" .trigger_condition.notify_on_warning true
expect "settings: still disabled" "$a" .enabled false
get "/api/${org}/alerts/templates/${P}_tpl_content" >/dev/null || true
expect "template kind content" "$BODY" .kind '"content"'
fid=$(kget folder.openobserve.ai/"${K}-folder-alerts" -o jsonpath='{.status.folderId}')
get "/api/v2/${org}/folders/alerts/${fid}" >/dev/null || true
expect "folder icon from the spec" "$BODY" .icon '"🧪"'

if [[ "$edition" == enterprise ]]; then
  log "Enterprise-only alert setting: createsIncident"
  incident="apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: ${K}-alert-incident
spec:
  configRef:
    name: ${K}-config
  name: ${P}_alert_incident
  enabled: false
  createsIncident: true
  streamName: ${P}_logs
  streamType: logs
  isRealTime: false
  folderName: ${P}_alerts
  queryCondition:
    type: sql
    sql: SELECT count(*) AS total FROM \"${P}_logs\"
  triggerCondition: {frequency: 60, frequencyType: minutes, period: 60, operator: \">=\", threshold: 1000000, silence: 60}
  destinations: [${P}_dest]"
  if apply_doc "$incident" 2>"${work}/err"; then
    if kubectl -n "$ns" wait --for=condition=Ready "alert/${K}-alert-incident" --timeout=120s >/dev/null 2>&1; then
      get "/api/v2/${org}/alerts/$(kget "alert/${K}-alert-incident" -o jsonpath='{.status.openobserveId}')" >/dev/null || true
      expect "enterprise: creates_incident" "$BODY" .creates_incident true
    else
      diffc "enterprise: createsIncident alert not Ready: $(kget "alert/${K}-alert-incident" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    fi
  else
    diffc "enterprise: createsIncident refused at admission: $(head -c 300 "${work}/err")"
  fi
fi

log "settings the server did not keep are reported, not failed"
res="alert/${K}-alert-settings"
fd_status=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="FieldsDropped")].status}')
fd_msg=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="FieldsDropped")].message}')
if [[ "$(jq -c .warning_destinations <<<"$a")" == null ]]; then
  if [[ "$fd_status" == True && "$fd_msg" == *spec.warningDestinations* ]]; then
    pass "dropped: FieldsDropped=True names spec.warningDestinations, which this server dropped"
  else
    failc "dropped: FieldsDropped=${fd_status} '${fd_msg}', want True naming spec.warningDestinations"
  fi
elif [[ "$fd_status" == False ]]; then
  pass "dropped: FieldsDropped=False, the server kept every setting"
else
  failc "dropped: FieldsDropped=${fd_status} '${fd_msg}' although the server kept warning_destinations"
fi
if kubectl -n "$ns" wait --for=condition=Ready "$res" --timeout=1s >/dev/null 2>&1; then
  pass "dropped: the alert is still Ready"
else
  failc "dropped: the alert is not Ready"
fi

log "streams: created, refused without adopt, adopted, updated"
stream_settings() { get "/api/${org}/streams/$1/schema?type=logs" >/dev/null && jq -c .settings <<<"$BODY"; }
st=$(stream_settings "${P}_managed" || true)
expect "stream: created max_query_range" "${st:-null}" .max_query_range 24
expect "stream: created full_text_search_keys" "${st:-null}" .full_text_search_keys '["message"]'
expect "stream: created index_fields" "${st:-null}" '(.index_fields // []) - (.bloom_filter_fields // [])' '["level"]'
before=$(stream_settings "${P}_logs" || true)
stream_doc() {
  printf 'apiVersion: openobserve.ai/v1alpha1\nkind: Stream\nmetadata:\n  name: %s-stream-adopt\nspec:\n  configRef:\n    name: %s-config\n  name: %s_logs\n  streamType: logs\n  adopt: %s\n  fullTextSearchKeys: [message, level]\n' "$K" "$K" "$P" "$1"
}
if apply_doc "$(stream_doc false)" 2>"${work}/err"; then
  reason=""
  for _ in $(seq 1 30); do
    reason=$(kget "stream.openobserve.ai/${K}-stream-adopt" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$reason" == StreamExists ]] && break
    sleep 2
  done
  if [[ "$reason" == StreamExists ]]; then pass "stream: existing ${P}_logs refused with StreamExists"; else failc "stream: existing ${P}_logs reason '${reason}', want StreamExists"; fi
  expect "stream: refused stream settings unchanged" "$(stream_settings "${P}_logs" || echo null)" . "${before:-null}"
  apply_doc "$(stream_doc true)" >/dev/null 2>&1 || true
  if wait_synced "stream.openobserve.ai/${K}-stream-adopt"; then
    st=$(stream_settings "${P}_logs" || true)
    expect "stream: adopted full_text_search_keys" "${st:-null}" '.full_text_search_keys | sort' '["level","message"]'
    expect "stream: adopted status" "\"$(kget "stream.openobserve.ai/${K}-stream-adopt" -o jsonpath='{.status.adopted}')\"" . '"true"'
  else
    failc "stream: adopting ${P}_logs did not sync"
  fi
else
  failc "stream: apply ${K}-stream-adopt: $(cat "${work}/err")"
fi
kubectl -n "$ns" patch "stream.openobserve.ai/${K}-stream-new" --type=merge -p '{"spec":{"maxQueryRange":48,"indexFields":[]}}' >/dev/null 2>&1 || true
if wait_synced "stream.openobserve.ai/${K}-stream-new"; then
  st=$(stream_settings "${P}_managed" || true)
  expect "stream: update max_query_range" "${st:-null}" .max_query_range 48
  expect "stream: update index_fields cleared" "${st:-null}" '(.index_fields // []) - (.bloom_filter_fields // [])' '[]'
else
  failc "stream: update of ${P}_managed did not sync"
fi
kubectl -n "$ns" delete "stream.openobserve.ai/${K}-stream-adopt" --wait=true --timeout=120s >/dev/null 2>&1 || true
get "/api/${org}/streams/${P}_logs/schema?type=logs" >/dev/null || true
expect "stream: Retain kept ${P}_logs after its resource was deleted" "$BODY" .name "\"${P}_logs\""

log "saved views: created, renamed in place, refused without adopt"
res="savedview.openobserve.ai/${K}-view"
vid=$(kget "$res" -o jsonpath='{.status.viewId}')
get "/api/${org}/savedviews/${vid}" >/dev/null || true
expect "view: name" "$BODY" .view_name "\"${P}_view\""
expect "view: data" "$BODY" .data.data.query "\"level = 'error'\""
if [[ "$(jq -r '.view_type // "none"' <<<"$BODY")" == none ]]; then
  diffc "view: this server stores saved views without view_type"
else
  expect "view: type" "$BODY" .view_type '"logs"'
fi
kubectl -n "$ns" patch "$res" --type=merge -p "{\"spec\":{\"name\":\"${P}_view_renamed\"}}" >/dev/null 2>&1 || true
wait_synced "$res" || true
get "/api/${org}/savedviews/${vid}" >/dev/null || true
expect "view: rename kept the id" "\"$(kget "$res" -o jsonpath='{.status.viewId}')\"" . "\"${vid}\""
expect "view: renamed on the server" "$BODY" .view_name "\"${P}_view_renamed\""
dup="apiVersion: openobserve.ai/v1alpha1
kind: SavedView
metadata:
  name: ${K}-view-dup
spec:
  configRef:
    name: ${K}-config
  name: ${P}_view_renamed
  data: {query: o2e2e}"
if apply_doc "$dup" 2>"${work}/err"; then
  reason=""
  for _ in $(seq 1 30); do
    reason=$(kget "savedview.openobserve.ai/${K}-view-dup" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$reason" == SavedViewExists ]] && break
    sleep 2
  done
  if [[ "$reason" == SavedViewExists ]]; then pass "view: same-name view refused with SavedViewExists"; else failc "view: same-name view reason '${reason}', want SavedViewExists"; fi
  kubectl -n "$ns" delete "savedview.openobserve.ai/${K}-view-dup" --wait=true --timeout=60s >/dev/null 2>&1 || true
  get "/api/${org}/savedviews/${vid}" >/dev/null || true
  expect "view: refused resource left the original" "$BODY" .view_id "\"${vid}\""
else
  failc "view: apply ${K}-view-dup: $(cat "${work}/err")"
fi

log "composite alert: children by alertRef, validated, disabled, updated in place"
res="compositealert.openobserve.ai/${K}-composite"
cid=$(kget "$res" -o jsonpath='{.status.alertId}')
ka=$(kget "alert/${K}-child-a" -o jsonpath='{.status.openobserveId}')
kb=$(kget "alert/${K}-child-b" -o jsonpath='{.status.openobserveId}')
if [[ -z "$cid" ]]; then
  why=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')
  if grep -q -e composite_super_cluster_unsupported -e composite_writes_disabled <<<"$why"; then
    diffc "composite: this server does not take composite alerts: ${why}"
  else
    failc "composite: not synced: ${why}"
  fi
else
  get "/api/v2/${org}/alerts/${cid}" >/dev/null || true
  expect "composite: alert_type" "$BODY" .alert_type '"composite"'
  expect "composite: disabled" "$BODY" .enabled false
  expect "composite: expression over the children's IDs" "$BODY" .composite_condition.expression "\"({${ka}} && (!{${kb}}))\""
  expect "composite: silence" "$BODY" .trigger_condition.silence 10
  s="$(server_alert "${P}_composite")"
  expect "composite: in folder ${P}_obj" "${s:-null}" .folder_name "\"${P}_obj\""
  expect "composite: Validated" "\"$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Validated")].status}')\"" . '"True"'
  kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"o2e2e composite edited"}}' >/dev/null 2>&1 || true
  wait_synced "$res" || true
  get "/api/v2/${org}/alerts/${cid}" >/dev/null || true
  expect "composite: edit kept the id" "\"$(kget "$res" -o jsonpath='{.status.alertId}')\"" . "\"${cid}\""
  expect "composite: description on the server" "$BODY" .description '"o2e2e composite edited"'
  expect "composite: still disabled" "$BODY" .enabled false
fi

log "SLO over ${P}_logs and a disabled SLO alert naming it by sloRef"
res="slo.openobserve.ai/${K}-slo"
sid=$(kget "$res" -o jsonpath='{.status.sloId}')
if [[ "$slos" != on ]]; then
  echo "skipped: ${slos}"
elif [[ -z "$sid" ]]; then
  failc "slo: not synced: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
else
  get "/api/${org}/slos/${sid}?folder=$(kget "$res" -o jsonpath='{.status.folderId}')" >/dev/null || true
  expect "slo: on the server, disabled" "$BODY" '[.name, .enabled]' "[\"${P}_slo\",false]"
  expect "slo: counts ${P}_logs" "$BODY" .config.source.query.stream "\"${P}_logs\""
  expect "slo: in folder ${P}_obj" "$BODY" .folder_id "\"$(kget "$res" -o jsonpath='{.status.folderId}')\""
  kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"target":99.9}}' >/dev/null 2>&1 || true
  wait_synced "$res" || true
  get "/api/${org}/slos/${sid}?folder=$(kget "$res" -o jsonpath='{.status.folderId}')" >/dev/null || true
  expect "slo: update kept the id" "\"$(kget "$res" -o jsonpath='{.status.sloId}')\"" . "\"${sid}\""
  expect "slo: target updated" "$BODY" .target 99.9
  aid=$(kget "alert/${K}-slo-alert" -o jsonpath='{.status.openobserveId}')
  get "/api/v2/${org}/alerts/${aid}" >/dev/null || true
  expect "slo alert: sloRef resolved to the SLO's ID" "$BODY" .query_condition.slo_condition.slo_id "\"${sid}\""
  expect "slo alert: disabled" "$BODY" .enabled false
fi

if [[ "$synthetics" == on ]]; then
  log "synthetic check of example.com, disabled, credentials from a Secret"
  res="synthetic.openobserve.ai/${K}-synthetic"
  yid=$(kget "$res" -o jsonpath='{.status.syntheticId}')
  if [[ -z "$yid" ]]; then
    failc "synthetic: not synced: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    get "/api/${org}/synthetics/${yid}" >/dev/null || true
    expect "synthetic: on the server, disabled, targeting example.com" "$BODY" '[.name, .enabled, .target]' "[\"${P}_synthetic\",false,\"https://example.com/o2e2e\"]"
    expect "synthetic: location" "$BODY" .locations "[\"${syn_location}\"]"
    expect "synthetic: basic auth sent" "$BODY" .auth.type '"basic"'
    kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"frequency":{"type":"hours","interval":48}}}' >/dev/null 2>&1 || true
    wait_synced "$res" || true
    get "/api/${org}/synthetics/${yid}" >/dev/null || true
    expect "synthetic: update kept the id" "\"$(kget "$res" -o jsonpath='{.status.syntheticId}')\"" . "\"${yid}\""
    expect "synthetic: interval updated, still disabled" "$BODY" '[.frequency.interval, .enabled]' '[48,false]'
  fi
fi

log "org-wide kinds: refused while off, then Observe-only reads"
# shellcheck source=remote-org.sh
source "${root}/test/e2e/remote-org.sh"

if [[ "$edition" != opensource ]]; then
  log "Enterprise kinds: anomaly alert, downtime, regex pattern and association, on-call team and rule, incident integration"
  # shellcheck source=remote-enterprise.sh
  source "${root}/test/e2e/remote-enterprise.sh"
fi

log "identity kinds (off by default): refused by the webhook, nothing on the server"
# shellcheck source=remote-identity.sh
source "${root}/test/e2e/remote-identity.sh"

log "a value set in the UI survives an operator update when the spec leaves it unset"
res="alert/${K}-alert-sql"
aid=$(kget "$res" -o jsonpath='{.status.openobserveId}')
afid=$(kget "$res" -o jsonpath='{.status.folderId}')
if get "/api/v2/${org}/alerts/${aid}" >/dev/null; then
  ui=$(jq -c 'del(.id, .owner, .last_triggered_at, .last_satisfied_at, .updated_at, .last_edited_by)
    | .priority = 4 | .tags = ["o2e2e-ui"] | .runbook_url = "https://example.com/o2e2e/ui" | .pending_period_sec = 60' <<<"$BODY")
  if guarded_put "${P}_alert_sql" "/api/v2/${org}/alerts/${aid}?folder=${afid}" "$ui"; then
    kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"o2e2e edited after a UI change"}}' >/dev/null 2>&1 || true
    wait_synced "$res" || true
    get "/api/v2/${org}/alerts/${aid}" >/dev/null || true
    expect "ui: operator update applied" "$BODY" .description '"o2e2e edited after a UI change"'
    expect "ui: priority kept" "$BODY" .priority 4
    expect "ui: tags kept" "$BODY" .tags '["o2e2e-ui"]'
    expect "ui: runbook_url kept" "$BODY" .runbook_url '"https://example.com/o2e2e/ui"'
    expect "ui: pending_period_sec kept" "$BODY" .pending_period_sec 60
    expect "ui: still disabled" "$BODY" .enabled false
  else
    failc "ui: could not change ${P}_alert_sql through the API"
  fi
fi
res="alerttemplate/${K}-tpl-content"
kubectl -n "$ns" patch "$res" --type=json -p '[{"op":"remove","path":"/spec/kind"},{"op":"replace","path":"/spec/body","value":"{\"title\": \"o2e2e edited\"}"}]' >/dev/null 2>&1 || true
wait_synced "$res" || true
get "/api/${org}/alerts/templates/${P}_tpl_content" >/dev/null || true
expect "ui: template edited" "$BODY" '.body | fromjson | .title' '"o2e2e edited"'
expect "ui: template kind kept when spec.kind is removed" "$BODY" .kind '"content"'
res="folder.openobserve.ai/${K}-folder-dash-a"
dfid=$(kget "$res" -o jsonpath='{.status.folderId}')
if guarded_put "${P}_dash_a" "/api/v2/${org}/folders/dashboards/${dfid}" "{\"name\":\"${P}_dash_a\",\"description\":\"o2e2e dashboards folder\",\"icon\":\"o2:redis\"}"; then
  kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"o2e2e edited after a UI icon change"}}' >/dev/null 2>&1 || true
  wait_synced "$res" || true
  get "/api/v2/${org}/folders/dashboards/${dfid}" >/dev/null || true
  expect "ui: folder description updated" "$BODY" .description '"o2e2e edited after a UI icon change"'
  expect "ui: folder icon kept" "$BODY" .icon '"o2:redis"'
fi

log "a Folder that still holds alerts is not deleted"
kubectl -n "$ns" delete "folder.openobserve.ai/${K}-folder-alerts" --wait=false >/dev/null 2>&1 || true
reason=""
for _ in $(seq 1 30); do
  reason=$(kget "folder.openobserve.ai/${K}-folder-alerts" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
  [[ "$reason" == FolderNotEmpty ]] && break
  sleep 3
done
if [[ "$reason" == FolderNotEmpty ]]; then
  pass "folder: ${P}_alerts reports FolderNotEmpty while it holds alerts"
else
  failc "folder: ${P}_alerts reason '${reason}', want FolderNotEmpty"
fi
get "/api/v2/${org}/folders/alerts/${fid}" >/dev/null || true
expect "folder: ${P}_alerts still on the server" "$BODY" .name "\"${P}_alerts\""

log "drift correction undoes a change made in OpenObserve"
if get "/api/${org}/alerts/templates/${P}_tpl" >/dev/null; then
  want_body=$(jq -r .body <<<"$BODY")
  if guarded_put "${P}_tpl" "/api/${org}/alerts/templates/${P}_tpl" "$(jq -c '.body = "{\"o2e2e\":\"drifted\"}"' <<<"$BODY")"; then
    restored=""
    for i in $(seq 1 30); do
      sleep 6
      get "/api/${org}/alerts/templates/${P}_tpl" >/dev/null || continue
      if [[ "$(jq -r .body <<<"$BODY")" == "$want_body" ]]; then restored=$i; break; fi
    done
    if [[ -n "$restored" ]]; then pass "drift: template body restored by the resync after about $((restored * 6))s"; else failc "drift: template body still changed after 180s"; fi
  fi
fi

log "delete through the operator"
for kind in streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai synthetics.openobserve.ai compositealerts.openobserve.ai savedviews.openobserve.ai streams.openobserve.ai prometheusrulebindings dashboards pipelines slos.openobserve.ai alerts functions destinations alerttemplates folders.openobserve.ai; do
  if kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=180s >/dev/null 2>"${work}/err"; then
    pass "delete: ${kind}"
  else
    failc "delete: ${kind}: $(cat "${work}/err")"
  fi
done
gone=""
for i in $(seq 1 20); do
  get "/api/${org}/streams?type=logs" >/dev/null || continue
  if ! jq -e --arg n "${P}_managed" '[.list[]? | select(.name == $n)] | length > 0' <<<"$BODY" >/dev/null; then gone=$i; break; fi
  sleep 3
done
if [[ -n "$gone" ]]; then
  pass "delete: stream ${P}_managed (deletionPolicy Delete) deleted with its resource"
else
  diffc "delete: stream ${P}_managed still listed 60s after the operator deleted it (OpenObserve deletes streams asynchronously)"
fi
if [[ -s "${work}/incidents" ]]; then
  iid=$(tail -1 "${work}/incidents" | cut -f2)
  call GET "/api/v2/${org}/incidents/integrations/${iid}/senders"
  if [[ "$CODE" == 404 ]]; then pass "delete: incident integration ${iid} deleted with its resource"; else failc "delete: incident integration ${iid} answered ${CODE}"; fi
  if kubectl -n "$ns" get secret "${K}-incident-token" >/dev/null 2>&1; then
    sleep 10
    kubectl -n "$ns" get secret "${K}-incident-token" >/dev/null 2>&1 && failc "delete: the token Secret outlived its resource" || pass "delete: the token Secret went with its resource"
  else
    pass "delete: the token Secret went with its resource"
  fi
fi
snapshot "${work}/mid.snap"
if ours "${work}/mid.snap" | grep -v -E $'^(folders_[a-z]+|streams_[a-z]+)\t' | grep -q .; then
  ours "${work}/mid.snap" | grep -v -E $'^(folders_[a-z]+|streams_[a-z]+)\t' | sed 's/^/  left: /'
  failc "delete: objects the operator created are still on the server"
else
  pass "delete: no alert, composite, SLO, synthetic, dashboard, pipeline, function, template, destination, saved view, anomaly alert, downtime, regex pattern, on-call team or ownership rule of this run is left (folders and streams are removed by the sweep)"
fi
