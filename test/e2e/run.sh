#!/usr/bin/env bash
# End-to-end suite: OpenObserve and the operator in a kind cluster, every example applied,
# each resource checked for Ready and against the OpenObserve API, then deleted.
# Environment:
#   INSTALL_METHOD     helm (default) or manifests (deploy.sh)
#   CHART_DIR          the chart from github.com/openobserve/openobserve-helm-chart
#                      (default ../openobserve-helm-chart/charts/o2-k8s-operator)
#   KIND_CLUSTER       kind cluster to use or create (default o2-operator-e2e)
#   OPENOBSERVE_IMAGE  server image (default public.ecr.aws/zinclabs/openobserve:latest)
#   ENTERPRISE_IMAGE   Enterprise server for the Enterprise kinds (default public.ecr.aws/zinclabs/openobserve-enterprise:latest)
#   OPERATOR_IMAGE     operator image built and loaded into kind (default o2operator:e2e); distinct tags keep parallel runs apart
#   KEEP=1             leave everything running afterwards
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
cluster="${KIND_CLUSTER:-o2-operator-e2e}"
server_image="${OPENOBSERVE_IMAGE:-public.ecr.aws/zinclabs/openobserve:latest}"
enterprise_image="${ENTERPRISE_IMAGE:-public.ecr.aws/zinclabs/openobserve-enterprise:latest}"
operator_image="${OPERATOR_IMAGE:-o2operator:e2e}"
install_method="${INSTALL_METHOD:-helm}"
ns=o2operator
release=o2-k8s-operator
chart_src="${CHART_DIR:-${root}/../openobserve-helm-chart/charts/o2-k8s-operator}"
case "$install_method" in
  helm) deploy="$release" ;;
  manifests) deploy=openobserve-operator ;;
  *) echo "INSTALL_METHOD must be helm or manifests, not ${install_method}" >&2; exit 2 ;;
esac
oo_ns=openobserve
oo_user="root@example.com"
oo_pass="Complexpass#123"
local_port="${LOCAL_PORT:-15080}"
ent_port="${ENTERPRISE_PORT:-15081}"
work="$(mktemp -d)"

# A private kubeconfig that holds only the kind cluster, so nothing here can reach another cluster.
export KUBECONFIG="${work}/kubeconfig"

failures=()
pf_pid=""
pf_ent_pid=""

log() { printf '\n==> %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; failures+=("$*"); }

cleanup() {
  [[ -n "$pf_pid" ]] && kill "$pf_pid" 2>/dev/null || true
  [[ -n "$pf_ent_pid" ]] && kill "$pf_ent_pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

api() {
  local method="$1" path="$2"; shift 2
  curl -sS -u "${oo_user}:${oo_pass}" -X "$method" -H 'Content-Type: application/json' "http://127.0.0.1:${local_port}${path}" "$@"
}

if [[ "$install_method" == helm ]]; then
  log "chart ${chart_src} with this checkout's CRDs"
  if [[ ! -x "${chart_src}/scripts/sync-crds.sh" ]]; then
    echo "no chart with scripts/sync-crds.sh at ${chart_src}; clone github.com/openobserve/openobserve-helm-chart next to this repository or set CHART_DIR" >&2
    exit 2
  fi
  # A copy, so the CRDs under test are this checkout's (including unreleased changes) and the chart repo is untouched.
  chart="${work}/o2-k8s-operator"
  cp -R "$chart_src" "$chart"
  OUT="${chart}/templates/crds" "${chart}/scripts/sync-crds.sh" "$root"
  "${root}/scripts/chart-parity.sh" "$chart"
fi

log "kind cluster ${cluster}"
if ! kind get clusters | grep -qx "$cluster"; then
  kind create cluster --name "$cluster" --wait 120s
fi
kind get kubeconfig --name "$cluster" > "$KUBECONFIG"
kubectl cluster-info >/dev/null

log "build and load ${operator_image}"
docker build -q -t "$operator_image" "$root" >/dev/null
kind load docker-image "$operator_image" --name "$cluster" >/dev/null

log "OpenObserve (${server_image})"
kubectl create namespace "$oo_ns" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
sed -e "s|__IMAGE__|${server_image}|" -e "s|__USER__|${oo_user}|" -e "s|__PASS__|${oo_pass}|" \
  "${root}/test/e2e/openobserve.yaml" | kubectl -n "$oo_ns" apply -f - >/dev/null
kubectl -n "$oo_ns" rollout status deploy/openobserve --timeout=300s

kubectl -n "$oo_ns" port-forward svc/openobserve "${local_port}:5080" >/dev/null 2>&1 &
pf_pid=$!
for _ in $(seq 1 60); do
  curl -sf "http://127.0.0.1:${local_port}/healthz" >/dev/null && break
  sleep 1
done
api GET /config | head -c 300; echo

log "OpenObserve Enterprise (${enterprise_image}) for the Enterprise kinds"
sed -e "s|__IMAGE__|${enterprise_image}|" -e "s|__USER__|${oo_user}|" -e "s|__PASS__|${oo_pass}|" -e "s|__NAMESPACE__|${oo_ns}|" \
  "${root}/test/e2e/openobserve-enterprise.yaml" | kubectl -n "$oo_ns" apply -f - >/dev/null
kubectl -n "$oo_ns" rollout status deploy/openobserve-enterprise --timeout=300s
kubectl -n "$oo_ns" port-forward svc/openobserve-enterprise "${ent_port}:5080" >/dev/null 2>&1 &
pf_ent_pid=$!
for _ in $(seq 1 60); do
  curl -sf "http://127.0.0.1:${ent_port}/healthz" >/dev/null && break
  sleep 1
done
ent_api() {
  local method="$1" path="$2"; shift 2
  curl -sS -u "${oo_user}:${oo_pass}" -X "$method" -H 'Content-Type: application/json' "http://127.0.0.1:${ent_port}${path}" "$@"
}
# seed CLIENT PATH BODY: an ingest the examples depend on; an HTTP error stops the run, since every later check would mislead.
seed() {
  local client="$1" path="$2" body="$3" code
  code=$("$client" POST "$path" -d "$body" -o /dev/null -w '%{http_code}') || code=000
  [[ "$code" == 2* ]] || { echo "seed ${path} answered HTTP ${code}" >&2; exit 1; }
}
ent_api GET /config | jq -c '{build_type}'
seed ent_api /api/default/default/_json '[{"level":"info","message":"e2e seed"}]'
for user in user@example.com admin@example.com; do
  ent_api POST /api/default/users -d "{\"email\":\"${user}\",\"password\":\"Complexpass#123\",\"role\":\"admin\",\"first_name\":\"e2e\",\"last_name\":\"e2e\"}" >/dev/null || true
done

log "seed streams and users the examples reference"
now=$(($(date +%s) * 1000000))
for stream in default testlogs testlogs2 testlogs3 app_logs; do
  seed api "/api/default/${stream}/_json" "[{\"_timestamp\":${now},\"level\":\"error\",\"message\":\"e2e seed\",\"k8s_container_name\":\"openobserve\",\"body\":\"{}\"}]"
done
# The logs alert example groups the default stream by these fields, which the query check at admission needs in its schema.
seed api /api/default/default/_json "[{\"_timestamp\":${now},\"level\":\"error\",\"message\":\"e2e seed\",\"host\":\"e2e\",\"service\":\"e2e\",\"response_time\":1}]"
seed api /api/default/ingest/metrics/_json "[{\"__name__\":\"cpu_usage_seconds_total\",\"__type__\":\"counter\",\"_timestamp\":${now},\"value\":1,\"host\":\"e2e\"}]"
seed api /api/default/v1/traces "{\"resourceSpans\":[{\"resource\":{\"attributes\":[{\"key\":\"service.name\",\"value\":{\"stringValue\":\"e2e\"}}]},\"scopeSpans\":[{\"spans\":[{\"traceId\":\"5b8efff798038103d269b633813fc60c\",\"spanId\":\"eee19b7ec3c1b174\",\"name\":\"seed\",\"kind\":1,\"startTimeUnixNano\":\"$((now * 1000))\",\"endTimeUnixNano\":\"$((now * 1000 + 1000000))\"}]}]}]}"
# Synthetics need the routes (ZO_SYNTHETICS_ENABLED) and a registered location; the examples probe from aws-us-east-1,
# which a self-hosted server only has when someone registers it, so the root user registers it here (checks are disabled).
code=$(curl -sS -o "${work}/locations" -w '%{http_code}' -u "${oo_user}:${oo_pass}" "http://127.0.0.1:${local_port}/api/default/synthetics/locations" || true)
if [[ "$code" != 200 ]]; then
  synthetics="synthetics are switched off on this server (GET /api/default/synthetics/locations answered ${code})"
elif jq -e '[.locations[]? | select(.id == "aws-us-east-1")] | length > 0' "${work}/locations" >/dev/null; then
  synthetics=on
elif api POST /api/default/synthetics/locations -d '{"kind":"public","id":"aws-us-east-1","region":"us-east-1","label":"e2e (no probe runs)"}' | jq -e '.location.id' >/dev/null; then
  synthetics=on
else
  synthetics="no location could be registered on this server"
fi
echo "synthetics: ${synthetics} ($(jq '.locations | length' "${work}/locations" 2>/dev/null || echo 0) location(s) before the run)"
for user in user@example.com admin@example.com alerts@example.com; do
  api POST /api/default/users -d "{\"email\":\"${user}\",\"password\":\"Complexpass#123\",\"role\":\"admin\",\"first_name\":\"e2e\",\"last_name\":\"e2e\"}" >/dev/null || true
done

log "deploy the operator (${install_method})"
endpoint="http://openobserve.${oo_ns}.svc:5080"
ent_endpoint="http://openobserve-enterprise.${oo_ns}.svc:5080"
# The two methods name their objects differently, so a cluster left by the other one would run two operators.
if [[ "$install_method" == helm ]] && kubectl -n "$ns" get deploy/openobserve-operator >/dev/null 2>&1; then
  echo "a deploy.sh install is already in ${ns}; use a fresh cluster for INSTALL_METHOD=helm" >&2; exit 1
fi
if [[ "$install_method" == manifests ]] && helm -n "$ns" status "$release" >/dev/null 2>&1; then
  echo "a Helm release is already in ${ns}; use a fresh cluster for INSTALL_METHOD=manifests" >&2; exit 1
fi
if [[ "$install_method" == helm ]]; then
  helm upgrade --install "$release" "$chart" --namespace "$ns" --create-namespace \
    --set image.repository="${operator_image%:*}" --set image.tag="${operator_image##*:}" --set image.pullPolicy=IfNotPresent \
    --set "config.allowedEndpoints={${endpoint},${ent_endpoint}}" --set config.allowInsecureEndpoints=true \
    --set config.resyncIntervalSeconds=60 --set config.statusReadback.intervalSeconds=20 \
    --wait --timeout 5m
  kubectl -n "$ns" rollout status "deploy/${deploy}" --timeout=120s

  log "helm upgrade keeps the webhook certificate"
  ca_before=$(kubectl get validatingwebhookconfiguration "${release}-validating-webhook" -o jsonpath='{.webhooks[0].clientConfig.caBundle}')
  helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values --wait --timeout 5m >/dev/null
  ca_after=$(kubectl get validatingwebhookconfiguration "${release}-validating-webhook" -o jsonpath='{.webhooks[0].clientConfig.caBundle}')
  secret_ca=$(kubectl -n "$ns" get secret "${release}-webhook-cert" -o jsonpath='{.data.ca\.crt}')
  if [[ -n "$ca_before" && "$ca_before" == "$ca_after" && "$ca_after" == "$secret_ca" ]]; then
    echo "caBundle unchanged across helm upgrade and equal to the Secret's ca.crt"
  else
    fail "helm upgrade changed the webhook CA or caBundle does not match the Secret"
  fi
else
  "${root}/deploy.sh" --image "${operator_image%:*}" --tag "${operator_image##*:}" --image-pull-policy IfNotPresent \
    --allowed-endpoints "${endpoint},${ent_endpoint}" --allow-insecure-endpoints
  # A short drift-correction interval, so settings.sh can watch a change made in OpenObserve being undone.
  kubectl -n "$ns" patch configmap openobserve-operator-config --type merge -p '{"data":{"RESYNC_INTERVAL_SECONDS":"60","STATUS_READBACK_INTERVAL_SECONDS":"20"}}' >/dev/null
  kubectl -n "$ns" rollout restart "deploy/${deploy}" >/dev/null
  kubectl -n "$ns" rollout status "deploy/${deploy}" --timeout=180s
fi

# A Ready pod is not yet behind the Service, and a slow runner can still time out calls: ten probes in a row must succeed.
log "wait for the admission webhook"
good=0
for i in $(seq 1 120); do
  if out=$(kubectl -n "$ns" apply --dry-run=server -f - 2>&1 <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Function
metadata:
  name: e2e-webhook-probe
spec:
  configRef:
    name: openobserve-account
  name: e2e_webhook_probe
  function: "."
YAML
  ) || [[ "$out" != *"failed calling webhook"* ]]; then
    good=$((good + 1))
    if [[ $good -ge 10 ]]; then echo "webhook steadily reachable after ${i}s"; break; fi
  else
    good=0
  fi
  sleep 1
done

log "Config openobserve-account"
# Right after a rolling restart the webhook Service can still route to a terminating pod, so the apply is retried.
for attempt in $(seq 1 30); do
  if kubectl -n "$ns" apply -f - >/dev/null 2>"${work}/apply-err" <<YAML
apiVersion: v1
kind: Secret
metadata:
  name: openobserve-credentials
type: Opaque
stringData:
  username: ${oo_user}
  password: ${oo_pass}
---
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: openobserve-account
spec:
  endpoint: http://openobserve.${oo_ns}.svc:5080
  organization: default
  credentialsSecretRef:
    name: openobserve-credentials
    key: password
YAML
  then break; fi
  grep -q 'failed calling webhook' "${work}/apply-err" && ((attempt < 30)) || { cat "${work}/apply-err" >&2; exit 1; }
  sleep 2
done
kubectl -n "$ns" wait --for=condition=Ready config/openobserve-account --timeout=120s
kubectl -n "$ns" apply -f - >/dev/null <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: openobserve-enterprise
spec:
  endpoint: ${ent_endpoint}
  organization: default
  credentialsSecretRef:
    name: openobserve-credentials
    key: password
YAML
kubectl -n "$ns" wait --for=condition=Ready config/openobserve-enterprise --timeout=120s

# Examples written to show a rejection; the suite fails if one of these is accepted.
expect_reject=" functions/function-test-failure-example.yaml "
# Pipeline destinations the open source server refused as Enterprise only, which current releases do; older ones accept them.
oss_refused=" "

# Waits up to 90s for name to be Ready; returns 2 as soon as it reports EnterpriseRequired instead.
ready_or_required() {
  local name="$1" cond
  for _ in $(seq 1 45); do
    cond=$(kubectl -n "$ns" get "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)
    [[ "$cond" == True/* ]] && return 0
    [[ "$cond" == */EnterpriseRequired ]] && return 2
    sleep 2
  done
  return 1
}

# Applies a directory of examples in dependency order and waits for each resource to be Ready.
apply_dir() {
  local kind="$1" dir="$2"
  local f
  for f in "${root}/examples/${dir}"/*.yaml; do
    [[ -e "$f" ]] || continue
    local rel="${dir}/$(basename "$f")"
    if [[ "$expect_reject" == *" ${rel} "* ]]; then
      if kubectl -n "$ns" apply -f "$f" >/dev/null 2>&1; then
        fail "${rel} was accepted but should have been rejected"
        kubectl -n "$ns" delete -f "$f" --wait=false >/dev/null 2>&1 || true
      else
        echo "${rel} rejected as expected"
      fi
      continue
    fi
    local dest skip=""
    for dest in $oss_refused; do
      grep -Eq "destination_name: \"?${dest}\"?([[:space:]]|$)" "$f" && skip="$dest"
    done
    if [[ -n "$skip" ]]; then
      echo "SKIP    ${rel}: sends to ${skip}, which this open source server refuses as Enterprise only"
      continue
    fi
    # A webhook call that times out or finds no endpoint is the test cluster, not the example; retry it.
    local tries=0 rc
    while :; do
      rc=0; out=$(kubectl -n "$ns" apply -f "$f" 2>&1) || rc=$?
      [[ $rc -ne 0 && "$out" == *"failed calling webhook"* && $tries -lt 10 ]] || break
      tries=$((tries + 1)); sleep 3
    done
    if [[ $rc -ne 0 ]]; then
      fail "apply ${rel}: ${out}"
      continue
    fi
    echo "$out"
  done
  local name rc
  for name in $(kubectl -n "$ns" get "$kind" -o name); do
    rc=0; ready_or_required "$name" || rc=$?
    if [[ $rc -eq 2 && "$kind" == destinations && -n "$(kubectl -n "$ns" get "$name" -o jsonpath='{.spec.destinationTypeName}')" ]]; then
      echo "ok      ${name}: EnterpriseRequired, this open source server refuses pipeline destinations"
      oss_refused+="$(kubectl -n "$ns" get "$name" -o jsonpath='{.spec.name}') "
      # Removed so checks.sh and the later steps see only what the server holds; a never-synced delete sends nothing.
      kubectl -n "$ns" delete "$name" --wait=true --timeout=60s >/dev/null || fail "delete ${name}"
    elif [[ $rc -ne 0 ]]; then
      fail "${name} not Ready: $(kubectl -n "$ns" get "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    fi
  done
}

log "examples"
apply_dir folders.openobserve.ai folders
apply_dir alerttemplates alerttemplates
apply_dir destinations destinations
apply_dir functions functions
apply_dir alerts alerts
apply_dir pipelines pipelines
apply_dir dashboards dashboards
apply_dir streams.openobserve.ai streams
apply_dir savedviews.openobserve.ai savedviews
apply_dir compositealerts.openobserve.ai compositealerts
apply_dir slos.openobserve.ai slos
if [[ "$synthetics" == on ]]; then
  apply_dir synthetics.openobserve.ai synthetics
  # The password example ships no Secret, so no known password is ever published; the run makes one with a random password.
  kubectl -n "$ns" create secret generic partner-status-password --from-literal=password="$(od -An -N18 -tx1 /dev/urandom | tr -d ' \n')" >/dev/null
  kubectl -n "$ns" label secret partner-status-password openobserve.ai/status-page-password=true >/dev/null
  apply_dir statuspages.openobserve.ai statuspages
else
  echo "SKIP synthetics and status pages: ${synthetics}"
fi

log "operator permissions"
if forbidden=$(kubectl -n "$ns" logs "deploy/${deploy}" --all-containers --tail=-1 2>/dev/null | grep -i 'forbidden' | head -5) && [[ -n "$forbidden" ]]; then
  fail "operator logged RBAC errors: ${forbidden}"
else
  echo "no RBAC errors in the operator log"
fi

log "server state"
"${root}/test/e2e/checks.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "checks.sh"
# Alerts referenced by an SLO's indicator or used by a composite must be Ready like the rest.
for name in $(kubectl -n "$ns" get alerts -o name); do
  kubectl -n "$ns" wait --for=condition=Ready "$name" --timeout=90s >/dev/null 2>&1 ||
    fail "${name} not Ready: $(kubectl -n "$ns" get "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
done

log "updates keep identity"
"${root}/test/e2e/updates.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "updates.sh"

log "managementPolicy DryRun writes nothing, and a flip to Enforce syncs"
"${root}/test/e2e/dryrun.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "dryrun.sh"

log "optional settings, dropped fields, UI-set values, folders, streams, saved views and drift correction"
"${root}/test/e2e/settings.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "settings.sh"

log "status read-back and query validation at admission"
"${root}/test/e2e/livestatus.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "livestatus.sh"

log "composite alerts, SLOs, SLO alerts and synthetic checks"
"${root}/test/e2e/objectives.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" "$synthetics" || fail "objectives.sh"

log "status pages and a pipeline destination in use"
if [[ "$synthetics" == on ]]; then
  "${root}/test/e2e/statuspages.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "statuspages.sh"
else
  echo "SKIP status pages: ${synthetics}"
fi

log "Secret writes are off by default: an IncidentIntegration then reports SecretWriteForbidden and creates nothing"
kubectl -n "$ns" apply -f - >/dev/null <<'YAML' || fail "apply no-secret-write"
apiVersion: openobserve.ai/v1alpha1
kind: IncidentIntegration
metadata:
  name: no-secret-write
spec:
  configRef: {name: openobserve-enterprise}
  name: no_secret_write
  enabled: false
  tokenSecretRef: {name: no-secret-write-token}
YAML
reason=""
for _ in $(seq 1 45); do
  reason=$(kubectl -n "$ns" get incidentintegration.openobserve.ai/no-secret-write -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)
  [[ "$reason" == SecretWriteForbidden ]] && break
  sleep 2
done
if [[ "$reason" == SecretWriteForbidden ]]; then
  echo "ok      SecretWriteForbidden: $(kubectl -n "$ns" get incidentintegration.openobserve.ai/no-secret-write -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
else
  fail "no-secret-write reason '${reason}', want SecretWriteForbidden"
fi
if [[ "$(ent_api GET /api/v2/default/incidents/integrations | jq '[.integrations[]? | select(.name == "no_secret_write")] | length')" == 0 ]]; then
  echo "ok      no integration was created on the server"
else
  fail "an integration was created although its token could not be stored"
fi
kubectl -n "$ns" get secret no-secret-write-token >/dev/null 2>&1 && fail "the token Secret was created without the grant"
kubectl -n "$ns" delete incidentintegration.openobserve.ai/no-secret-write --wait=true --timeout=60s >/dev/null || fail "delete no-secret-write"
if [[ "$install_method" == helm ]]; then
  helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values --set rbac.secretsWrite=true --wait --timeout 3m >/dev/null || fail "helm upgrade --set rbac.secretsWrite=true"
else
  kubectl apply -f "${root}/manifests/06-secrets-write.yaml" >/dev/null || fail "apply 06-secrets-write.yaml"
fi
echo "Secret writes enabled for the IncidentIntegration examples"

log "Enterprise kinds: anomaly alerts, downtimes, regex patterns, on-call, incident integrations"
"${root}/test/e2e/enterprise.sh" "$ent_port" "$oo_user" "$oo_pass" "$ns" || fail "enterprise.sh"
"${root}/test/e2e/identity.sh" "$local_port" "$ent_port" "$oo_user" "$oo_pass" "$ns" "$install_method" || fail "identity.sh"


"${root}/test/e2e/orgkinds.sh" "$local_port" "$ent_port" "$oo_user" "$oo_pass" "$ns" "$install_method" || fail "orgkinds.sh"
if [[ "${KEEP:-0}" != 1 ]]; then
  log "delete everything and check the server is clean"
  for kind in statuspagedomains.openobserve.ai statuspages.openobserve.ai streampatternassociations.openobserve.ai regexpatterns.openobserve.ai oncallownershiprules.openobserve.ai oncallteams.openobserve.ai downtimes.openobserve.ai anomalyalerts.openobserve.ai incidentintegrations.openobserve.ai synthetics.openobserve.ai compositealerts.openobserve.ai savedviews.openobserve.ai streams.openobserve.ai dashboards pipelines slos.openobserve.ai alerts functions destinations alerttemplates folders.openobserve.ai; do
    kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=180s >/dev/null || fail "delete ${kind}"
  done
  "${root}/test/e2e/checks.sh" --deleted "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "server not clean after delete"

  if [[ "$install_method" == helm ]]; then
    log "helm uninstall keeps the CRDs"
    kubectl -n "$ns" delete configs.openobserve.ai --all --wait=true --timeout=120s >/dev/null || fail "delete configs"
    helm uninstall "$release" --namespace "$ns" --wait --timeout 3m || fail "helm uninstall"
    kept=$(kubectl get crds -o name | grep -c '\.openobserve\.ai$' || true)
    want_crds=$(find "${root}/manifests" -maxdepth 1 -name '01-*.crd.yaml' | wc -l | tr -d ' ')
    if [[ "$kept" == "$want_crds" ]]; then
      echo "all ${want_crds} openobserve.ai CRDs kept (helm.sh/resource-policy: keep)"
    else
      fail "expected ${want_crds} openobserve.ai CRDs after helm uninstall, found ${kept}"
    fi
    if left=$(kubectl get clusterroles,clusterrolebindings,validatingwebhookconfigurations -o name | grep "${release}") && [[ -n "$left" ]]; then
      fail "helm uninstall left cluster objects: ${left}"
    else
      echo "no cluster-scoped objects of the release remain"
    fi
  fi
fi

log "summary"
if ((${#failures[@]})); then
  printf 'FAILED (%d):\n' "${#failures[@]}"
  printf '  - %s\n' "${failures[@]}"
  exit 1
fi
echo "PASSED (INSTALL_METHOD=${install_method})"
