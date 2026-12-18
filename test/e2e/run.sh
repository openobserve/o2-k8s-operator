#!/usr/bin/env bash
# End-to-end suite: OpenObserve and the operator in a kind cluster, every example applied,
# each resource checked for Ready and against the OpenObserve API, then deleted.
# Environment:
#   KIND_CLUSTER       kind cluster to use or create (default o2-operator-e2e)
#   OPENOBSERVE_IMAGE  server image (default public.ecr.aws/zinclabs/openobserve:latest)
#   KEEP=1             leave everything running afterwards
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
cluster="${KIND_CLUSTER:-o2-operator-e2e}"
server_image="${OPENOBSERVE_IMAGE:-public.ecr.aws/zinclabs/openobserve:latest}"
operator_image="o2operator:e2e"
ns=o2operator
oo_ns=openobserve
oo_user="root@example.com"
oo_pass="Complexpass#123"
local_port="${LOCAL_PORT:-15080}"
work="$(mktemp -d)"

# A private kubeconfig that holds only the kind cluster, so nothing here can reach another cluster.
export KUBECONFIG="${work}/kubeconfig"

failures=()
pf_pid=""

log() { printf '\n==> %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; failures+=("$*"); }

cleanup() {
  [[ -n "$pf_pid" ]] && kill "$pf_pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

api() {
  local method="$1" path="$2"; shift 2
  curl -sS -u "${oo_user}:${oo_pass}" -X "$method" -H 'Content-Type: application/json' "http://127.0.0.1:${local_port}${path}" "$@"
}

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

log "seed streams and users the examples reference"
now=$(($(date +%s) * 1000000))
for stream in default testlogs testlogs2 testlogs3 app_logs; do
  api POST "/api/default/${stream}/_json" -d "[{\"_timestamp\":${now},\"level\":\"error\",\"message\":\"e2e seed\",\"k8s_container_name\":\"openobserve\",\"body\":\"{}\"}]" >/dev/null
done
api POST /api/default/ingest/metrics/_json -d "[{\"__name__\":\"cpu_usage_seconds_total\",\"__type__\":\"counter\",\"_timestamp\":${now},\"value\":1,\"host\":\"e2e\"}]" >/dev/null
api POST /api/default/v1/traces -d "{\"resourceSpans\":[{\"resource\":{\"attributes\":[{\"key\":\"service.name\",\"value\":{\"stringValue\":\"e2e\"}}]},\"scopeSpans\":[{\"spans\":[{\"traceId\":\"5b8efff798038103d269b633813fc60c\",\"spanId\":\"eee19b7ec3c1b174\",\"name\":\"seed\",\"kind\":1,\"startTimeUnixNano\":\"$((now * 1000))\",\"endTimeUnixNano\":\"$((now * 1000 + 1000000))\"}]}]}]}" >/dev/null
for user in user@example.com admin@example.com alerts@example.com; do
  api POST /api/default/users -d "{\"email\":\"${user}\",\"password\":\"Complexpass#123\",\"role\":\"admin\",\"first_name\":\"e2e\",\"last_name\":\"e2e\"}" >/dev/null || true
done

log "deploy the operator"
"${root}/deploy.sh" --image o2operator --tag e2e --image-pull-policy IfNotPresent \
  --allowed-endpoints "http://openobserve.${oo_ns}.svc:5080" --allow-insecure-endpoints

log "Config openobserve-account"
kubectl -n "$ns" apply -f - >/dev/null <<YAML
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
kubectl -n "$ns" wait --for=condition=Ready config/openobserve-account --timeout=120s

# Examples written to show a rejection; the suite fails if one of these is accepted.
expect_reject=" functions/function-test-failure-example.yaml "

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
    if ! out=$(kubectl -n "$ns" apply -f "$f" 2>&1); then
      fail "apply ${rel}: ${out}"
      continue
    fi
    echo "$out"
  done
  local name
  for name in $(kubectl -n "$ns" get "$kind" -o name); do
    if ! kubectl -n "$ns" wait --for=condition=Ready "$name" --timeout=90s >/dev/null 2>&1; then
      fail "${name} not Ready: $(kubectl -n "$ns" get "$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    fi
  done
}

log "examples"
apply_dir alerttemplates alerttemplates
apply_dir destinations destinations
apply_dir functions functions
apply_dir alerts alerts
apply_dir pipelines pipelines
apply_dir dashboards dashboards

log "operator permissions"
if forbidden=$(kubectl -n "$ns" logs deploy/openobserve-operator --all-containers --tail=-1 2>/dev/null | grep -i 'forbidden' | head -5) && [[ -n "$forbidden" ]]; then
  fail "operator logged RBAC errors: ${forbidden}"
else
  echo "no RBAC errors in the operator log"
fi

log "server state"
"${root}/test/e2e/checks.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "checks.sh"

log "updates keep identity"
"${root}/test/e2e/updates.sh" "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "updates.sh"


if [[ "${KEEP:-0}" != 1 ]]; then
  log "delete everything and check the server is clean"
  for kind in dashboards pipelines alerts functions destinations alerttemplates; do
    kubectl -n "$ns" delete "$kind" --all --wait=true --timeout=180s >/dev/null || fail "delete ${kind}"
  done
  "${root}/test/e2e/checks.sh" --deleted "$local_port" "$oo_user" "$oo_pass" "$ns" || fail "server not clean after delete"
fi

log "summary"
if ((${#failures[@]})); then
  printf 'FAILED (%d):\n' "${#failures[@]}"
  printf '  - %s\n' "${failures[@]}"
  exit 1
fi
echo "PASSED"
