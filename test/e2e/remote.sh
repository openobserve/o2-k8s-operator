#!/usr/bin/env bash
# Remote end-to-end suite: the operator in kind, installed with the Helm chart, against a real OpenObserve
# (Enterprise or Cloud) given by O2_E2E_ENDPOINT, O2_E2E_ORG, O2_E2E_USERNAME and O2_E2E_PASSWORD.
#
# The target is a shared server, so the safety rules are enforced here, not left to the caller:
#   - every object the run creates (saved views and streams included) is named with a fresh prefix P (o2e2e_<UTC time>_<random>);
#   - preflight aborts if anything named P already exists, and snapshots every object type;
#   - alerts and pipelines are created disabled, destinations point at example.com, data goes only into P streams;
#   - every object the server confirms creating is recorded by ID in the run's ledger (remote-ledger.sh); teardown always
#     runs, deletes only ledger objects that still carry their recorded P name, and fails unless every non-P object
#     (names and counts per type) is exactly as it was before the run; a listing only reports leftovers;
#   - credentials go only to curl's stdin and a Kubernetes Secret, and all output is scrubbed of them.
# Environment (besides the four above):
#   KIND_CLUSTER  kind cluster to create and delete (default o2-operator-e2e)
#   CHART_DIR     the chart (default ../openobserve-helm-chart/charts/o2-k8s-operator)
#   KEEP_CLUSTER  1 keeps the kind cluster (server objects are always removed)
#   O2_E2E_CA_FILE  PEM CA to trust for the endpoint, for a server with a private CA (curl and the Config both use it)
set -euo pipefail
set +x

root="$(cd "$(dirname "$0")/../.." && pwd)"
die() { echo "remote-e2e: $*" >&2; exit 2; }

for v in O2_E2E_ENDPOINT O2_E2E_ORG O2_E2E_USERNAME O2_E2E_PASSWORD; do
  [[ -n "${!v:-}" ]] || die "$v is not set"
done
endpoint="${O2_E2E_ENDPOINT%/}"
[[ "$endpoint" == https://* ]] || die "O2_E2E_ENDPOINT must be an https:// URL"
ca_file="${O2_E2E_CA_FILE:-}"
[[ -z "$ca_file" || ( -f "$ca_file" && -r "$ca_file" ) ]] || die "O2_E2E_CA_FILE is not a readable file"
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
# crds_up is set once the chart installed the CRDs, so teardown reads the run's resources only when their types exist.
crds_up=0
pass() { results+=("PASS  $*"); echo "ok    $*"; }
# diff records a behaviour of this server that differs from open source, without failing the run.
diffc() { results+=("DIFF  $*"); echo "DIFF  $*"; }
failc() { results+=("FAIL  $*"); echo "FAIL  $*" >&2; failures=$((failures + 1)); }
log() { printf '\n==> %s\n' "$*"; }
# kget ARGS: kubectl get in the test namespace that never aborts the run; a missing object reads as empty.
kget() { kubectl -n "$ns" get "$@" 2>/dev/null || true; }

# call METHOD PATH [curl args...] sets CODE and BODY; credentials reach curl only through its stdin. The reply stays in
# memory: it is never written to a file or printed, since a server may echo the request's credentials in it.
CODE=""
BODY=""
call() {
  local method="$1" path="$2" user pass attempt out
  shift 2
  user="${O2_E2E_USERNAME//\\/\\\\}"; user="${user//\"/\\\"}"
  pass="${O2_E2E_PASSWORD//\\/\\\\}"; pass="${pass//\"/\\\"}"
  for attempt in 1 2 3 4; do
    sleep "${E2E_CALL_DELAY:-0.3}"
    out="$(printf 'user = "%s:%s"\n' "$user" "$pass" |
      curl -sS -K - ${ca_file:+--cacert "$ca_file"} -X "$method" -o - -w '\n%{http_code}' --max-time 60 "$@" "${endpoint}${path}" 2>/dev/null || true)"
    CODE="${out##*$'\n'}"
    BODY="${out%$'\n'*}"
    [[ "$out" == *$'\n'* ]] || BODY=""
    [[ "$CODE" =~ ^[0-9]{3}$ ]] || CODE=000
    [[ "$CODE" == 429 ]] || break
    throttled=$((throttled + 1))
    echo "HTTP 429 on ${method} ${path} (attempt ${attempt})"
    sleep $((attempt * 5))
  done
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
  echo "GET $1 answered ${CODE}" >&2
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
  [[ "$CODE" == 2* ]] || { echo "PUT ${name} answered ${CODE}" >&2; return 1; }
}

# expect LABEL JSON JQ WANT records whether the jq expression over JSON prints WANT.
expect() {
  local got
  got=$(jq -c "$3" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$4" ]]; then pass "$1 = $got"; else failc "$1 = $got, want $4"; fi
}

# expect_with NAME JSON ID PROGRAM WANT is expect with ID given to PROGRAM as $id, never written into the program text.
expect_with() {
  local got
  got=$(jq -c --arg id "$3" "$4" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$5" ]]; then pass "$1 = $got"; else failc "$1 = $got, want $5"; fi
}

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
  if [[ "$CODE" == 2* ]]; then
    echo "ingested into ${kind}/${stream}"
    ledger_ingested "$kind" "$stream"
  else
    echo "ingest ${kind}/${stream} answered ${CODE}" >&2
  fi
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

# shellcheck source=remote-statuspages.sh
source "${root}/test/e2e/remote-statuspages.sh"
# shellcheck source=remote-inventory.sh
source "${root}/test/e2e/remote-inventory.sh"
# shellcheck source=remote-ledger.sh
source "${root}/test/e2e/remote-ledger.sh"

teardown() {
  local rc=$?
  set +e
  trap - EXIT
  if ((crds_up)); then
    # The status IDs are recorded before the resources go, so a server object their finalizers leave behind is still known.
    ledger_harvest || true
  fi
  if ((cluster_up)); then
    log "teardown: delete the custom resources through the operator"
    for kind in statuspagedomains.openobserve.ai statuspages.openobserve.ai streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai synthetics.openobserve.ai compositealerts.openobserve.ai savedviews.openobserve.ai streams.openobserve.ai prometheusrulebindings dashboards pipelines slos.openobserve.ai alerts functions destinations alerttemplates folders.openobserve.ai; do
      kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=180s >/dev/null 2>&1 || echo "delete ${kind} did not finish"
    done
  fi
  log "teardown: delete what is left of the objects in the run's ledger"
  ledger_sweep
  if [[ -s "${work}/pre.snap" ]]; then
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
      # The organization-wide slo_slices stream the server makes with its first SLO is never deleted; it is reported only.
      if grep -qx $'streams_logs\tslo_slices' "${work}/new"; then
        diffc "snapshot: the organization's slo_slices stream appeared during the run (the server makes it with the first SLO); it is left in place"
      fi
      awk -F'\t' 'index($2, "o2e2e_") != 1 && index($2, "trace_time_index_o2e2e_") != 1 &&
        !($1 == "streams_logs" && $2 == "slo_slices")' "${work}/new" > "${work}/new.real"
      if [[ ! -s "${work}/gone.real" ]]; then
        pass "snapshot: no non-${P} object that was there before the run is gone"
      else
        sed 's/^/  GONE (was there before the run): /' "${work}/gone.real"
        failc "snapshot: non-${P} objects that were there before the run are gone (see GONE above)"
      fi
      # Others use a shared server during the run, and the run creates only P objects, so a new object is reported only.
      if [[ -s "${work}/new.real" ]]; then
        sed 's/^/  NEW (appeared during the run, not created by it): /' "${work}/new.real"
        diffc "snapshot: $(wc -l < "${work}/new.real" | tr -d ' ') non-${P} object(s) appeared during the run (see NEW above); nothing was deleted for them"
      else
        pass "snapshot: no non-${P} object appeared during the run"
      fi
      if ((other_runs > 0)); then
        awk -F'\t' 'index($2, "o2e2e_") == 1 || index($2, "trace_time_index_o2e2e_") == 1' "${work}/gone" | sed 's/^/  other o2e2e run: gone /'
        awk -F'\t' 'index($2, "o2e2e_") == 1 || index($2, "trace_time_index_o2e2e_") == 1' "${work}/new" | sed 's/^/  other o2e2e run: new /'
        echo "note: ${other_runs} change(s) belong to another o2e2e run's own prefix, not to ${P}; reported, not counted"
      fi
      # The matches are written out first: grep -q stopping early would break the pipe and hide leftovers.
      ours "${work}/post.snap" > "${work}/post.ours"
      if [[ -s "${work}/post.ours" ]]; then
        sed 's/^/  left: /' "${work}/post.ours"
        # Only a stream the ledger sent a delete for may still be listed, since OpenObserve deletes streams asynchronously.
        if [[ -s "${work}/deleted-streams" ]]; then
          grep -vxFf "${work}/deleted-streams" "${work}/post.ours" > "${work}/post.ours.kept" || true
        else
          cp "${work}/post.ours" "${work}/post.ours.kept"
        fi
        if [[ -s "${work}/post.ours.kept" ]]; then
          sed 's/^/  not deleted: /' "${work}/post.ours.kept"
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
    echo "off (HTTP ${CODE})"
  fi
}
feat_anomaly=$(feature "/api/${org}/anomaly_detection")
feat_downtimes=$(feature "/api/v2/${org}/downtimes")
feat_patterns=$(feature "/api/${org}/re_patterns")
feat_oncall=$(feature "/api/${org}/oncall/teams")
feat_incidents=$(feature "/api/v2/${org}/incidents/integrations/o2e2e-preflight-missing/senders")
# Status pages are open source too; their routes are missing (a bare 404) when synthetics are off or the server is older.
status_pages_probe || die "status pages: ${feat_status_pages}; cannot tell whether the server has them"
echo "build_type ${build_type}: anomaly alerts ${feat_anomaly}; downtimes ${feat_downtimes}; regex patterns ${feat_patterns}; on-call ${feat_oncall}; incident integrations ${feat_incidents}; status pages ${feat_status_pages}"
dt_start="$(date -u -v+30d +%Y-%m-%dT00:00:00Z 2>/dev/null || date -u -d '+30 days' +%Y-%m-%dT00:00:00Z)"
dt_end="$(date -u -v+30d +%Y-%m-%dT01:00:00Z 2>/dev/null || date -u -d '+30 days' +%Y-%m-%dT01:00:00Z)"

log "preflight: snapshot and collision check"
pre_rc=0
preflight_snapshot "${work}/pre.snap" || pre_rc=$?
((pre_rc != 1)) || die "could not snapshot the server; nothing was created, and nothing will be deleted"
((pre_rc != 2)) || die "objects named ${P}* already exist; nothing was created, and nothing will be deleted"
ledger_init
echo "objects: $(counts "${work}/pre.snap")"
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
  # The ID is rendered into a YAML flow list, so only a plain identifier is used.
  if [[ -n "$syn_location" && ! "$syn_location" =~ ^[A-Za-z0-9_.-]+$ ]]; then
    syn_location=""
    synthetics="the first online public location has an ID that is not a plain identifier"
  elif [[ -n "$syn_location" ]]; then synthetics=on; else synthetics="no online public location probes http here"; fi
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
crds_up=1
kubectl -n "$ns" rollout status "deploy/${release}" --timeout=120s

log "Config ${K}-config"
kubectl -n "$ns" create secret generic "${K}-creds" \
  --from-env-file=<(printf 'username=%s\npassword=%s\n' "$O2_E2E_USERNAME" "$O2_E2E_PASSWORD") >/dev/null
ca_ref=""
if [[ -n "$ca_file" ]]; then
  kubectl -n "$ns" create secret generic "${K}-ca" --from-file=ca.crt="$ca_file" >/dev/null
  ca_ref="caBundleSecretRef: {name: ${K}-ca, key: ca.crt}"
fi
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
  ${ca_ref}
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
  if [[ "$f" == *96-statuspage*.yaml ]] && [[ "$synthetics" != on || "$feat_status_pages" != on ]]; then
    [[ "$f" == *96-statuspage.yaml ]] && results+=("SKIP  status pages: $([[ "$synthetics" != on ]] && echo "${synthetics}" || echo "${feat_status_pages}")")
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
for kind in folders.openobserve.ai alerttemplates destinations functions alerts pipelines dashboards prometheusrulebindings streams.openobserve.ai savedviews.openobserve.ai compositealerts.openobserve.ai slos.openobserve.ai synthetics.openobserve.ai statuspages.openobserve.ai anomalyalerts.openobserve.ai downtimes.openobserve.ai regexpatterns.openobserve.ai streampatternassociations.openobserve.ai oncallteams.openobserve.ai oncallownershiprules.openobserve.ai incidentintegrations.openobserve.ai; do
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

ledger_harvest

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

if [[ "$synthetics" == on && "$feat_status_pages" == on ]]; then
  log "status page in draft over the run's synthetic check, and a custom domain claim on a .invalid hostname"
  res="statuspage.openobserve.ai/${K}-status"
  spid=$(kget "$res" -o jsonpath='{.status.statusPageId}')
  if [[ -z "$spid" ]]; then
    failc "status page: not synced: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  elif ! ledger_segment "$spid"; then
    failc "status page: status.statusPageId is not a plain identifier, so it is not put in a request"
    spid=""
  else
    get "/api/${org}/status_pages/${spid}" >/dev/null || true
    expect "status page: on the server, in draft" "$BODY" '[.name, .visibility]' "[\"${P}_status\",0]"
    expect "status page: the component shows the run's check" "$BODY" '[.components[]? | [.name, .check_ids]]' "[[\"${P}_component\",[\"${yid:-}\"]]]"
    cid=$(jq -r '.components[0].id // empty' <<<"$BODY")
    kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"o2e2e edited"}}' >/dev/null 2>&1 || true
    wait_synced "$res" || true
    get "/api/${org}/status_pages/${spid}" >/dev/null || true
    expect "status page: update kept the id" "\"$(kget "$res" -o jsonpath='{.status.statusPageId}')\"" . "\"${spid}\""
    expect "status page: description updated, still draft, component kept" "$BODY" '[.description, .visibility, .components[0].id]' "[\"o2e2e edited\",0,\"${cid}\"]"
  fi
  res="statuspagedomain.openobserve.ai/${K}-domain"
  reason=""
  for _ in $(seq 1 45); do
    reason=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$reason" == AwaitingDNS || "$reason" == EnterpriseRequired || "$reason" == FeatureDisabled ]] && break
    sleep 2
  done
  why=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')
  case "$(domain_verdict "$edition" "$reason")" in
    pass) pass "open source: ${res} reports EnterpriseRequired (${why:0:80})" ;;
    skip) results+=("SKIP  status page domain: custom domains are off here (${why:0:120})") ;;
    claimed)
      did=$(kget "$res" -o jsonpath='{.status.domainId}')
      if ! ledger_segment "$did" || ! ledger_segment "${spid:-}"; then
        failc "status page domain: the claim or page ID in status is not a plain identifier, so it is not put in a request"
      else
        pass "status page domain: claimed ${K}.o2e2e.invalid, waiting for DNS (${why:0:100})"
        expect "status page domain: a record to publish" "\"$(kget "$res" -o jsonpath='{.status.dnsRecord.type}')\"" '. == "TXT" or . == "CNAME"' true
        get "/api/${org}/status_pages/${spid}/domains" >/dev/null || true
        expect_with "status page domain: on the server, never verified" "$BODY" "$did" '[.[]? | select(.id == $id) | [.domain, .verification_state != 1]]' "[[\"${K}.o2e2e.invalid\",true]]"
        kubectl -n "$ns" delete "$res" --wait=true --timeout=120s >/dev/null 2>&1 || true
        get "/api/${org}/status_pages/${spid}/domains" >/dev/null || true
        expect_with "status page domain: released with its resource" "$BODY" "$did" '[.[]? | select(.id == $id and .released_at == null)] | length' 0
      fi
      ;;
    *) failc "status page domain on ${edition}: reason '${reason}', want $([[ "$edition" == opensource ]] && echo EnterpriseRequired || echo AwaitingDNS): ${why}" ;;
  esac
fi

log "managementPolicy DryRun: a prefixed alert and dashboard plan Create and write nothing"
dryrun_docs="apiVersion: openobserve.ai/v1alpha1
kind: Alert
metadata:
  name: ${K}-dryrun-alert
spec:
  configRef:
    name: ${K}-config
  managementPolicy: DryRun
  name: ${P}_dryrun_alert
  enabled: false
  streamName: ${P}_logs
  streamType: logs
  isRealTime: false
  folderName: ${P}_dryrun_folder
  queryCondition:
    type: sql
    sql: SELECT count(*) AS total FROM \"${P}_logs\"
  triggerCondition: {frequency: 60, frequencyType: minutes, period: 60, operator: \">=\", threshold: 1000000, silence: 60}
  destinations: [${P}_dest]
---
apiVersion: openobserve.ai/v1alpha1
kind: Dashboard
metadata:
  name: ${K}-dryrun-dashboard
spec:
  configRef:
    name: ${K}-config
  managementPolicy: DryRun
  title: ${P}_dryrun_dashboard
  folderName: ${P}_dryrun_folder
  dashboard: {title: ${P}_dryrun_dashboard, version: 5, tabs: [{tabId: default, name: Default, panels: []}]}"
if apply_doc "$dryrun_docs" 2>"${work}/err"; then
  for res in "alert/${K}-dryrun-alert" "dashboard/${K}-dryrun-dashboard"; do
    reason=""
    for _ in $(seq 1 45); do
      reason=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
      [[ "$reason" == DryRun ]] && break
      sleep 2
    done
    action=$(kget "$res" -o jsonpath='{.status.plannedChanges.action}')
    if [[ "$reason" == DryRun && "$action" == Create ]]; then pass "dryrun: ${res} plans Create"; else failc "dryrun: ${res} reason '${reason}', action '${action}'"; fi
  done
  [[ -z "$(server_alert "${P}_dryrun_alert")" ]] && pass "dryrun: no alert on the server" || failc "dryrun: the DryRun alert was created"
  get "/api/v2/${org}/folders/alerts" >/dev/null && ! jq -e --arg n "${P}_dryrun_folder" '[.list[]? | select(.name == $n)] | length > 0' <<<"$BODY" >/dev/null &&
    pass "dryrun: no folder on the server" || failc "dryrun: the DryRun alert's folder was created"
  [[ -z "$(dashboard_folder "${P}_dryrun_dashboard")" ]] && pass "dryrun: no dashboard on the server" || failc "dryrun: the DryRun dashboard was created"
  kubectl -n "$ns" delete "alert/${K}-dryrun-alert" "dashboard/${K}-dryrun-dashboard" --wait=true --timeout=60s >/dev/null || failc "dryrun: delete"
else
  failc "dryrun: refused at admission: $(head -c 300 "${work}/err")"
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

ledger_harvest || true
log "delete through the operator"
for kind in statuspagedomains.openobserve.ai statuspages.openobserve.ai streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai synthetics.openobserve.ai compositealerts.openobserve.ai savedviews.openobserve.ai streams.openobserve.ai prometheusrulebindings dashboards pipelines slos.openobserve.ai alerts functions destinations alerttemplates folders.openobserve.ai; do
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
ours "${work}/mid.snap" > "${work}/mid.ours"
grep -v -E $'^(folders_[a-z]+|streams_[a-z]+)\t' "${work}/mid.ours" > "${work}/mid.left" || true
if [[ -s "${work}/mid.left" ]]; then
  sed 's/^/  left: /' "${work}/mid.left"
  failc "delete: objects the operator created are still on the server"
else
  pass "delete: no alert, composite, SLO, synthetic, status page, domain claim, dashboard, pipeline, function, template, destination, saved view, anomaly alert, downtime, regex pattern, on-call team or ownership rule of this run is left (folders and streams are removed by the sweep)"
fi
