#!/usr/bin/env bash
# The opt-in identity kinds (IngestionToken, OpenObserveServiceAccount, OpenObserveRole, OpenObserveGroup) against the
# local servers only: refused while off, consent on the Config, tokens in owned Secrets that work, rotation, deletion,
# edition errors, roles and groups on an Enterprise server with OpenFGA, and a kind turned off with an object present.
# Tokens are read into variables and never printed.
# Usage: identity.sh OSS_PORT ENT_PORT USER PASSWORD NAMESPACE INSTALL_METHOD
# Environment: FGA_PORT (default ENT_PORT+100) for the OpenFGA-backed server's port-forward; CHART_DIR as in run.sh.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
oss_port="$1" ent_port="$2" user="$3" pass="$4" ns="$5" method="$6"
fga_port="${FGA_PORT:-$((ent_port + 100))}"
oo_ns=openobserve
enterprise_image="${ENTERPRISE_IMAGE:-public.ecr.aws/zinclabs/openobserve-enterprise:latest}"
release=o2-k8s-operator
case "$method" in
  helm) deploy="$release" cm="${release}-config" ;;
  manifests) deploy=openobserve-operator cm=openobserve-operator-config ;;
  *) echo "INSTALL_METHOD must be helm or manifests" >&2; exit 2 ;;
esac
oss_endpoint="http://openobserve.${oo_ns}.svc:5080"
ent_endpoint="http://openobserve-enterprise.${oo_ns}.svc:5080"
fga_endpoint="http://openobserve-enterprise-fga.${oo_ns}.svc:5080"
work="$(mktemp -d)"
pf_pid=""
rc=0

cleanup() {
  [[ -n "$pf_pid" ]] && kill "$pf_pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

ok() { echo "ok      $*"; }
bad() { echo "FAIL    $*"; rc=1; }
skip() { echo "SKIP    $*"; }
# api PORT METHOD PATH [curl args]: the root account against one local server.
api() {
  local port="$1" method="$2" path="$3"; shift 3
  curl -sS -u "${user}:${pass}" -X "$method" -H 'Content-Type: application/json' "http://127.0.0.1:${port}${path}" "$@"
}
field() { kubectl -n "$ns" get "$1" -o jsonpath="$2" 2>/dev/null || true; }
reason() { field "$1" '{.status.conditions[?(@.type=="Ready")].reason}'; }

# wait_reason RESOURCE REASONS [TRIES]: polls every 2s until the Ready reason is REASONS, one reason or several joined by |.
wait_reason() {
  local got=""
  for _ in $(seq 1 "${3:-45}"); do
    got=$(reason "$1")
    [[ -n "$got" && "|$2|" == *"|${got}|"* ]] && return 0
    sleep 2
  done
  echo "  $1 Ready reason ${got:-none}, want $2: $(field "$1" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

# wait_synced RESOURCE: the latest generation is observed and Ready.
wait_synced() {
  local gen obs
  for _ in $(seq 1 45); do
    gen=$(field "$1" '{.metadata.generation}')
    obs=$(field "$1" '{.status.observedGeneration}')
    if [[ "$gen" == "$obs" ]] && kubectl -n "$ns" wait --for=condition=Ready "$1" --timeout=1s >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "  $1 did not sync generation ${gen}: $(field "$1" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

gone() {
  for _ in $(seq 1 "${2:-30}"); do
    kubectl -n "$ns" get "$1" >/dev/null 2>&1 || return 0
    sleep 2
  done
  return 1
}

# check LABEL GOT WANT
check() { if [[ "$2" == "$3" ]]; then ok "$1 = $2"; else bad "$1 = $2, want $3"; fi; }

# token_field PORT NAME JQ: a jq answer over the named ingestion token, so the list's token values are never printed.
token_field() { api "$1" GET /api/default/ingestion-tokens | jq -c --arg n "$2" "[.data[] | select(.name == \$n)] | $3"; }
sa_count() { api "$1" GET /api/default/service_accounts | jq --arg e "$2" '[.data[] | select(.email == $e)] | length'; }
secret_key() { kubectl -n "$ns" get secret "$1" -o "jsonpath={.data.$2}" 2>/dev/null | base64 -d 2>/dev/null || true; }

# apply_refused LABEL WANT DOC: passes when the API server refuses DOC with a message containing WANT; called
# without a pipe so a failure reaches rc, and retried while a restarted webhook is not reachable yet.
apply_refused() {
  local out=""
  for _ in $(seq 1 15); do
    if out=$(kubectl -n "$ns" apply -f - 2>&1 <<<"$3"); then
      bad "$1: accepted, want a refusal containing '$2'"
      return
    fi
    [[ "$out" == *"failed calling webhook"* ]] || break
    sleep 2
  done
  if [[ "$out" == *"$2"* ]]; then ok "$1: refused (${2})"; else bad "$1: refused, but not with '$2': ${out}"; fi
}

# wait_webhook: after a restart, waits until three dry runs in a row reach the new pod's identity webhook.
wait_webhook() {
  local good=0 out
  for _ in $(seq 1 90); do
    out=$(kubectl -n "$ns" apply --dry-run=server -f - 2>&1 <<'YAML' || true
apiVersion: openobserve.ai/v1alpha1
kind: IngestionToken
metadata: {name: e2e-identity-webhook-probe}
spec: {configRef: {name: openobserve-account}, name: e2e_identity_probe}
YAML
    )
    if [[ "$out" == *"failed calling webhook"* ]]; then good=0; else good=$((good + 1)); fi
    ((good >= 3)) && return 0
    sleep 2
  done
}

# set_identity_kinds VALUE: "all" or "" through the install method, then waits for the new pod and its webhook.
set_identity_kinds() {
  local value="$1"
  if [[ "$method" == helm ]]; then
    # --set "x={}" would give [""], which the schema refuses, so the list goes in as JSON.
    local list="[]"
    [[ -n "$value" ]] && list="[\"${value}\"]"
    helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values --set-json "config.identityKinds=${list}" \
      --set "config.allowedEndpoints={${oss_endpoint},${ent_endpoint},${fga_endpoint}}" --wait --timeout 5m >/dev/null
  else
    kubectl -n "$ns" patch configmap "$cm" --type merge \
      -p "{\"data\":{\"O2_ENABLE_IDENTITY_KINDS\":\"${value}\",\"O2_ALLOWED_ENDPOINTS\":\"${oss_endpoint},${ent_endpoint},${fga_endpoint}\"}}" >/dev/null
    kubectl -n "$ns" rollout restart "deploy/${deploy}" >/dev/null
  fi
  kubectl -n "$ns" rollout status "deploy/${deploy}" --timeout=180s >/dev/null
  wait_webhook
}

# A copy of the chart with this checkout's CRDs, as run.sh installs it, for helm upgrade.
chart="${work}/o2-k8s-operator"
if [[ "$method" == helm ]]; then
  cp -R "${CHART_DIR:-${root}/../openobserve-helm-chart/charts/o2-k8s-operator}" "$chart"
  OUT="${chart}/templates/crds" "${chart}/scripts/sync-crds.sh" "$root" 2>/dev/null
fi

config() {
  local name="$1" endpoint="$2" consent="$3"
  kubectl -n "$ns" apply -f - >/dev/null <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: ${name}
  annotations: {${consent:+openobserve.ai/org-wide-kinds: "${consent}"}}
spec:
  endpoint: ${endpoint}
  organization: default
  credentialsSecretRef: {name: openobserve-credentials, key: password}
YAML
  kubectl -n "$ns" wait --for=condition=Ready "config/${name}" --timeout=120s >/dev/null
}

token_yaml() {
  cat <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: IngestionToken
metadata: {name: $1}
spec:
  configRef: {name: $2}
  name: $3
  enabled: ${4:-true}
  adopt: ${5:-false}
  tokenSecretRef: {name: $1-token}
YAML
}

sa_yaml() {
  cat <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: OpenObserveServiceAccount
metadata: {name: $1}
spec:
  configRef: {name: $2}
  email: $3
  firstName: e2e
  rotateToken: ${4:-0}
  tokenSecretRef: {name: $1-creds}
YAML
}

role_yaml() {
  cat <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: OpenObserveRole
metadata: {name: $1}
spec:
  configRef: {name: $2}
  name: $3
  permissions:
  - {object: stream, permission: AllowList}
  - {object: ${4:-dashboard}, permission: ${5:-AllowGet}}
YAML
}

group_yaml() {
  cat <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: OpenObserveGroup
metadata: {name: $1}
spec:
  configRef: {name: $2}
  name: $3
  roleRefs: [${4:-}]
  users: [${5:-}]
YAML
}

if [[ "$method" == manifests ]]; then
  # deploy.sh applies a fixed CRD list that does not name the identity kinds yet (left to the merge), so they are applied here.
  for f in ingestiontokens openobserveserviceaccounts openobserveroles openobservegroups; do
    kubectl apply -f "${root}/manifests/01-o2${f}.crd.yaml" >/dev/null
    kubectl wait --for=condition=Established "crd/${f}.openobserve.ai" --timeout=60s >/dev/null
  done
fi

echo "== 1. default install: every identity kind is refused and nothing reaches a server"
config identity-oss "$oss_endpoint" ""
config identity-ent "$ent_endpoint" ""
off="is an org-wide kind and is off in this operator"
for c in identity-oss identity-ent; do
  apply_refused "IngestionToken via ${c}" "IngestionToken ${off}" "$(token_yaml off-tok "$c" e2e_tok_off)"
  apply_refused "OpenObserveServiceAccount via ${c}" "OpenObserveServiceAccount ${off}" "$(sa_yaml off-sa "$c" e2e-sa-off@example.com)"
  apply_refused "OpenObserveRole via ${c}" "OpenObserveRole ${off}" "$(role_yaml off-role "$c" e2e_role_off)"
  apply_refused "OpenObserveGroup via ${c}" "OpenObserveGroup ${off}" "$(group_yaml off-group "$c" e2e_group_off)"
done
for port in "$oss_port" "$ent_port"; do
  check "port ${port}: no token e2e_tok_off" "$(token_field "$port" e2e_tok_off length)" 0
  check "port ${port}: no account e2e-sa-off" "$(sa_count "$port" e2e-sa-off@example.com)" 0
done

echo "== 2. enable the kinds; a Config without consent is refused until annotated"
set_identity_kinds all
check "ConfigMap O2_ENABLE_IDENTITY_KINDS" "$(kubectl -n "$ns" get configmap "$cm" -o jsonpath='{.data.O2_ENABLE_IDENTITY_KINDS}')" all
apply_refused "IngestionToken without consent" "openobserve.ai/org-wide-kinds" "$(token_yaml consent-tok identity-oss e2e_tok_consent false)"
for c in identity-oss identity-ent; do
  kubectl -n "$ns" annotate config "$c" openobserve.ai/org-wide-kinds=identity --overwrite >/dev/null
done
if token_yaml consent-tok identity-oss e2e_tok_consent false | kubectl -n "$ns" apply -f - >/dev/null 2>&1; then
  ok "IngestionToken allowed once the Config is annotated"
  # A second reconcile that reads the cached object before the first status lands recovers the token from its Secret: Updated.
  wait_reason ingestiontoken.openobserve.ai/consent-tok "Created|Updated" || bad "consent-tok not created"
  check "oss: one token e2e_tok_consent" "$(token_field "$oss_port" e2e_tok_consent length)" 1
  kubectl -n "$ns" delete ingestiontoken.openobserve.ai/consent-tok --wait=true --timeout=60s >/dev/null || bad "delete consent-tok"
else
  bad "IngestionToken refused after the Config was annotated"
fi

# server_checks SRV PORT CONFIG ENDPOINT: ingestion token and service account lifecycle on one server.
server_checks() {
  local srv="$1" port="$2" cfg="$3" endpoint="$4" tok code old new
  local res="ingestiontoken.openobserve.ai/tok-${srv}" name="e2e_tok_${srv}"
  echo "== 3. ${srv}: IngestionToken"
  token_yaml "tok-${srv}" "$cfg" "$name" true | kubectl -n "$ns" apply -f - >/dev/null
  wait_synced "$res" && ok "${srv}: token Ready ($(reason "$res"))" || bad "${srv}: token not Ready"
  tok=$(secret_key "tok-${srv}-token" token)
  check "${srv}: Secret holds a token" "$([[ -n "$tok" ]] && echo yes || echo no)" yes
  code=$(curl -s -o /dev/null -w '%{http_code}' -u "collector:${tok}" -H 'Content-Type: application/json' \
    "http://127.0.0.1:${port}/api/default/e2e_identity_${srv}/_json" -d '[{"message":"posted with the ingestion token"}]')
  check "${srv}: a record posted with the token" "$code" 200
  kubectl -n "$ns" patch "$res" --type merge -p '{"spec":{"enabled":false}}' >/dev/null
  wait_synced "$res" || bad "${srv}: disable not synced"
  check "${srv}: server shows the token disabled" "$(token_field "$port" "$name" '.[0].enabled')" false
  code=$(curl -s -o /dev/null -w '%{http_code}' -u "collector:${tok}" -H 'Content-Type: application/json' \
    "http://127.0.0.1:${port}/api/default/e2e_identity_${srv}/_json" -d '[{"message":"refused"}]')
  check "${srv}: the disabled token is refused" "$code" 401
  kubectl -n "$ns" patch "$res" --type merge -p '{"spec":{"enabled":true}}' >/dev/null
  wait_synced "$res" || true
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null || bad "${srv}: delete token"
  check "${srv}: deleted token is still listed, disabled" "$(token_field "$port" "$name" '[length, .[0].enabled]')" "[1,false]"
  if kubectl -n "$ns" get events --field-selector "involvedObject.name=tok-${srv}" -o jsonpath='{.items[*].message}' | grep -q "OpenObserve has no delete API"; then
    ok "${srv}: an Event says the token was disabled, not deleted"
  else
    bad "${srv}: no Event about the disabled token"
  fi
  token_yaml "tok-${srv}" "$cfg" "$name" true | kubectl -n "$ns" apply -f - >/dev/null
  wait_reason "$res" IngestionTokenExists && ok "${srv}: the same name again is IngestionTokenExists" || bad "${srv}: want IngestionTokenExists"
  check "${srv}: still disabled without adopt" "$(token_field "$port" "$name" '.[0].enabled')" false
  token_yaml "tok-${srv}" "$cfg" "$name" true true | kubectl -n "$ns" apply -f - >/dev/null
  wait_reason "$res" Adopted && ok "${srv}: adopted" || bad "${srv}: want Adopted"
  check "${srv}: adopt re-enabled the token" "$(token_field "$port" "$name" '.[0].enabled')" true
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null || bad "${srv}: delete adopted token"
  check "${srv}: token disabled at the end" "$(token_field "$port" "$name" '.[0].enabled')" false

  echo "== 3. ${srv}: OpenObserveServiceAccount"
  local sres="openobserveserviceaccount.openobserve.ai/sa-${srv}" email="e2e-sa-${srv}@example.com"
  sa_yaml "sa-${srv}" "$cfg" "$email" 0 | kubectl -n "$ns" apply -f - >/dev/null
  wait_synced "$sres" && ok "${srv}: service account Ready" || bad "${srv}: service account not Ready"
  check "${srv}: Secret username" "$(secret_key "sa-${srv}-creds" username)" "$email"
  old=$(secret_key "sa-${srv}-creds" token)
  check "${srv}: account on the server" "$(sa_count "$port" "$email")" 1
  kubectl -n "$ns" apply -f - >/dev/null <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata: {name: sa-${srv}-config}
spec:
  endpoint: ${endpoint}
  organization: default
  credentialsSecretRef: {name: sa-${srv}-creds, key: token}
YAML
  if kubectl -n "$ns" wait --for=condition=Ready "config/sa-${srv}-config" --timeout=90s >/dev/null 2>&1; then
    ok "${srv}: a Config built on the service account's Secret is Ready"
  else
    bad "${srv}: Config on the service account's Secret not Ready: $(field "config/sa-${srv}-config" '{.status.conditions[?(@.type=="Ready")].message}')"
  fi
  sa_yaml "sa-${srv}" "$cfg" "$email" 1 | kubectl -n "$ns" apply -f - >/dev/null
  wait_reason "$sres" TokenRotated && ok "${srv}: rotated" || bad "${srv}: want TokenRotated"
  new=$(secret_key "sa-${srv}-creds" token)
  check "${srv}: the Secret changed" "$([[ -n "$new" && "$new" != "$old" ]] && echo yes || echo no)" yes
  sleep 2
  check "${srv}: the old token gets 401" "$(curl -s -o /dev/null -w '%{http_code}' -u "${email}:${old}" "http://127.0.0.1:${port}/api/organizations")" 401
  check "${srv}: the new token works" "$(curl -s -o /dev/null -w '%{http_code}' -u "${email}:${new}" "http://127.0.0.1:${port}/api/organizations")" 200
  apply_refused "${srv}: the Config's own account" SelfReference "$(sa_yaml "sa-self-${srv}" "$cfg" "$user" 0)"
  kubectl -n "$ns" delete "config/sa-${srv}-config" --wait=true --timeout=60s >/dev/null || bad "${srv}: delete sa Config"
  kubectl -n "$ns" delete "$sres" --wait=true --timeout=60s >/dev/null || bad "${srv}: delete service account"
  check "${srv}: account gone from the server" "$(sa_count "$port" "$email")" 0
  check "${srv}: token Secret gone with its owner" "$(gone "secret/sa-${srv}-creds" 15 && echo yes || echo no)" yes
}

server_checks oss "$oss_port" identity-oss "$oss_endpoint"
server_checks ent "$ent_port" identity-ent "$ent_endpoint"

echo "== 4. roles and groups: edition errors"
for pair in "oss:identity-oss:EnterpriseRequired" "ent:identity-ent:FeatureDisabled"; do
  IFS=: read -r srv cfg want <<<"$pair"
  role_yaml "role-${srv}" "$cfg" "e2e_role_${srv}" | kubectl -n "$ns" apply -f - >/dev/null
  group_yaml "group-${srv}" "$cfg" "e2e_group_${srv}" | kubectl -n "$ns" apply -f - >/dev/null
  wait_reason "openobserverole.openobserve.ai/role-${srv}" "$want" && ok "${srv}: role ${want}" || bad "${srv}: role want ${want}"
  wait_reason "openobservegroup.openobserve.ai/group-${srv}" "$want" && ok "${srv}: group ${want}" || bad "${srv}: group want ${want}"
  kubectl -n "$ns" delete "openobservegroup.openobserve.ai/group-${srv}" "openobserverole.openobserve.ai/role-${srv}" --wait=true --timeout=60s >/dev/null ||
    bad "${srv}: delete role and group"
done

echo "== 4. roles and groups on Enterprise with OpenFGA"
kubectl -n "$oo_ns" apply -f "${root}/test/e2e/openfga.yaml" >/dev/null
sed -e "s|__IMAGE__|${enterprise_image}|" -e "s|__USER__|${user}|" -e "s|__PASS__|${pass}|" \
  "${root}/test/e2e/openobserve-enterprise-fga.yaml" | kubectl -n "$oo_ns" apply -f - >/dev/null
fga_up=""
if kubectl -n "$oo_ns" rollout status deploy/openfga --timeout=180s >/dev/null 2>&1 &&
  kubectl -n "$oo_ns" rollout status deploy/openobserve-enterprise-fga --timeout=300s >/dev/null 2>&1; then
  kubectl -n "$oo_ns" port-forward svc/openobserve-enterprise-fga "${fga_port}:5080" >/dev/null 2>&1 &
  pf_pid=$!
  for _ in $(seq 1 60); do
    curl -sf "http://127.0.0.1:${fga_port}/healthz" >/dev/null && break
    sleep 1
  done
  [[ "$(api "$fga_port" GET /api/default/roles -o /dev/null -w '%{http_code}' || true)" == 200 ]] && fga_up=yes
fi
if [[ "$fga_up" != yes ]]; then
  skip "roles and groups with OpenFGA: the public image did not serve /api/default/roles with OpenFGA ($(kubectl -n "$oo_ns" logs deploy/openobserve-enterprise-fga --tail=3 2>&1 | tr '\n' ' ' | cut -c1-300))"
else
  api "$fga_port" POST /api/default/users -d '{"email":"member@example.com","password":"Complexpass#123","role":"admin","first_name":"e2e","last_name":"e2e"}' >/dev/null || true
  config identity-fga "$fga_endpoint" identity
  rres=openobserverole.openobserve.ai/readers gres=openobservegroup.openobserve.ai/sre
  role_yaml readers identity-fga e2e_readers | kubectl -n "$ns" apply -f - >/dev/null
  wait_synced "$rres" && ok "fga: role Ready ($(reason "$rres"))" || bad "fga: role not Ready"
  check "fga: role listed" "$(api "$fga_port" GET /api/default/roles | jq -c 'index("e2e_readers") != null')" true
  check "fga: role permissions" "$(api "$fga_port" GET /api/default/roles/e2e_readers/permissions | jq -c 'sort_by(.object) | map(.object + "=" + .permission)')" \
    '["dashboard:_all_default=AllowGet","stream:_all_default=AllowList"]'
  # A user added outside Kubernetes stays: the role's users are not owned while spec.users is unset.
  api "$fga_port" PUT /api/default/roles/e2e_readers -d '{"add":[],"remove":[],"add_users":["member@example.com"]}' >/dev/null
  role_yaml readers identity-fga e2e_readers alert AllowAll | kubectl -n "$ns" apply -f - >/dev/null
  wait_synced "$rres" || bad "fga: permission edit not synced"
  check "fga: permissions after the edit (delta: dashboard removed, alert added)" \
    "$(api "$fga_port" GET /api/default/roles/e2e_readers/permissions | jq -c 'sort_by(.object) | map(.object + "=" + .permission)')" \
    '["alert:_all_default=AllowAll","stream:_all_default=AllowList"]'
  check "fga: users untouched while spec.users is unset" "$(api "$fga_port" GET /api/default/roles/e2e_readers/users | jq -c .)" '["member@example.com"]'
  group_yaml sre identity-fga e2e_sre readers member@example.com | kubectl -n "$ns" apply -f - >/dev/null
  wait_synced "$gres" && ok "fga: group Ready ($(reason "$gres"))" || bad "fga: group not Ready"
  check "fga: group listed" "$(api "$fga_port" GET /api/default/groups | jq -c 'index("e2e_sre") != null')" true
  check "fga: group holds the referenced role and the member" "$(api "$fga_port" GET /api/default/groups/e2e_sre | jq -c '[.roles, .users]')" '[["e2e_readers"],["member@example.com"]]'
  check "fga: resolvedRoles" "$(field "$gres" '{.status.resolvedRoles}')" '["e2e_readers"]'
  kubectl -n "$ns" delete "$gres" --wait=true --timeout=60s >/dev/null || bad "fga: delete group"
  kubectl -n "$ns" delete "$rres" --wait=true --timeout=60s >/dev/null || bad "fga: delete role"
  check "fga: group gone" "$(api "$fga_port" GET /api/default/groups | jq -c 'index("e2e_sre") != null')" false
  check "fga: role gone" "$(api "$fga_port" GET /api/default/roles | jq -c 'index("e2e_readers") != null')" false
  kubectl -n "$ns" delete config/identity-fga --wait=true --timeout=60s >/dev/null || bad "fga: delete Config"
fi
[[ -n "$pf_pid" ]] && kill "$pf_pid" 2>/dev/null || true
pf_pid=""
kubectl -n "$oo_ns" delete -f "${root}/test/e2e/openfga.yaml" --wait=false >/dev/null 2>&1 || true
kubectl -n "$oo_ns" delete deploy/openobserve-enterprise-fga svc/openobserve-enterprise-fga --wait=false >/dev/null 2>&1 || true
echo "OpenFGA and the Enterprise server with it removed"

echo "== 5. turning the kind off with an object present"
dres=ingestiontoken.openobserve.ai/dormant
token_yaml dormant identity-oss e2e_tok_dormant true | kubectl -n "$ns" apply -f - >/dev/null
wait_synced "$dres" || bad "dormant token not Ready"
set_identity_kinds ""
wait_reason "$dres" KindDisabled && ok "the token reports KindDisabled" || bad "want KindDisabled"
check "server untouched while off" "$(token_field "$oss_port" e2e_tok_dormant '.[0].enabled')" true
if kubectl -n "$ns" patch "$dres" --type merge -p '{"spec":{"enabled":false}}' >/dev/null 2>&1; then
  bad "a spec change of a disabled kind was accepted"
else
  ok "a spec change of a disabled kind is refused"
fi
kubectl -n "$ns" delete "$dres" --wait=false >/dev/null
sleep 6
check "the deleted object waits on its finalizer" "$(kubectl -n "$ns" get "$dres" -o name 2>/dev/null)" "$dres"
check "server still untouched" "$(token_field "$oss_port" e2e_tok_dormant '.[0].enabled')" true
set_identity_kinds all
check "re-enabled: the object is cleaned up" "$(gone "$dres" 45 && echo yes || echo no)" yes
check "server clean: the token is disabled" "$(token_field "$oss_port" e2e_tok_dormant '.[0].enabled')" false

# The skill's identity examples pass the CRD schema and the webhook; a server dry run writes nothing, token included.
for f in "${root}"/skills/openobserve-k8s-operator/examples/identity/*.yaml; do
  out=$(yq eval 'select(.kind != "Config" and .kind != "Secret") | .metadata.namespace = "'"$ns"'" | .spec.configRef.name = "identity-ent"' "$f" |
    kubectl apply --dry-run=server -f - 2>&1) && echo "ok      skill example ${f##*/} accepted" || bad "skill example ${f##*/} refused: ${out}"
done

kubectl -n "$ns" delete config/identity-oss config/identity-ent --wait=true --timeout=60s >/dev/null || bad "delete identity Configs"
if ((rc)); then echo "identity: FAILED"; else echo "identity: all checks passed"; fi
exit "$rc"
