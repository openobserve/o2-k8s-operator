#!/usr/bin/env bash
# The opt-in org-wide kinds against the local in-cluster OSS and Enterprise servers only: refused on a default install,
# enabled with O2_ENABLE_ORG_KINDS and the Config's consent, then OrgSettings (only the set fields, one per organization,
# Observe mode, delete leaves values), AlertCalibrationConfig and FleetSettings (resetOnDelete), OncallRoutingConfig by
# teamRef, the fleet kinds, EnterpriseRequired on OSS, and KindDisabled after turning the setting off.
# Usage: orgkinds.sh OSS_PORT ENT_PORT USER PASSWORD NAMESPACE INSTALL_METHOD
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
oss_port="$1" ent_port="$2" user="$3" pass="$4" ns="$5" method="$6"
release=o2-k8s-operator
other_ns=orgkinds-e2e
rc=0
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

ok() { echo "ok      $*"; }
bad() { echo "FAIL    $*"; rc=1; }
api() { local port="$1" method="$2" path="$3"; shift 3; curl -sS -u "${user}:${pass}" -X "$method" -H 'Content-Type: application/json' "http://127.0.0.1:${port}${path}" "$@"; }
hash() { api "$1" GET "$2" | shasum -a 256 | cut -d' ' -f1; }
field() { kubectl -n "$ns" get "$1" -o jsonpath="$2" 2>/dev/null || true; }

# expect LABEL JSON JQ WANT: the jq expression over JSON must print WANT.
expect() {
  local got
  got=$(jq -c "$3" <<<"$2" 2>/dev/null || echo "<jq error>")
  if [[ "$got" == "$4" ]]; then ok "$1 = $got"; else bad "$1 = $got, want $4"; fi
}

# wait_reason RESOURCE REASON [TRIES]: polls every 2s until the Ready reason is REASON.
wait_reason() {
  local got=""
  for _ in $(seq 1 "${3:-45}"); do
    got=$(field "$1" '{.status.conditions[?(@.type=="Ready")].reason}')
    [[ "$got" == "$2" ]] && return 0
    sleep 2
  done
  echo "  $1 Ready reason ${got:-none}, want $2: $(field "$1" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

# wait_synced RESOURCE REASONS: the latest generation is observed with a Ready reason in REASONS (a|b).
wait_synced() {
  local gen obs
  for _ in $(seq 1 60); do
    gen=$(field "$1" '{.metadata.generation}')
    obs=$(field "$1" '{.status.observedGeneration}')
    [[ "$gen" == "$obs" && "|$2|" == *"|$(field "$1" '{.status.conditions[?(@.type=="Ready")].reason}')|"* ]] && return 0
    sleep 2
  done
  echo "  $1 did not reach $2 at generation ${gen} (observed ${obs}): $(field "$1" '{.status.conditions[?(@.type=="Ready")].message}')"
  return 1
}

gone() {
  for _ in $(seq 1 "${2:-40}"); do
    kubectl -n "${3:-$ns}" get "$1" >/dev/null 2>&1 || return 0
    sleep 3
  done
  return 1
}

# refused NAME YAML WANT: the apply must fail with a message containing WANT.
refused() {
  local out
  if out=$(kubectl apply -f - 2>&1 <<<"$2"); then
    bad "$1 was accepted"
    kubectl delete -f - --wait=false >/dev/null 2>&1 <<<"$2" || true
  elif [[ "$out" == *"$3"* ]]; then
    ok "$1 refused: $(grep -o 'denied the request: .*' <<<"$out" | head -1 | cut -c1-160)"
  else
    bad "$1 refused for another reason: ${out}"
  fi
}

# set_kinds VALUE: O2_ENABLE_ORG_KINDS through the install method's own path, then waits for the webhook.
set_kinds() {
  if [[ "$method" == helm ]]; then
    # --set with {} would pass one empty string, which the chart's schema refuses; an empty list needs --set-json.
    local kinds=(--set "config.orgKinds={$1}")
    [[ -z "$1" ]] && kinds=(--set-json 'config.orgKinds=[]')
    helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values "${kinds[@]}" --wait --timeout 3m >/dev/null
  else
    kubectl -n "$ns" patch configmap openobserve-operator-config --type merge -p "{\"data\":{\"O2_ENABLE_ORG_KINDS\":\"$1\"}}" >/dev/null
    kubectl -n "$ns" rollout restart deploy/openobserve-operator >/dev/null
    kubectl -n "$ns" rollout status deploy/openobserve-operator --timeout=180s >/dev/null
  fi
  wait_webhook
}

# wait_webhook: right after a restart the Service can still route to a pod that stopped listening, so ten probes in a row must reach it.
wait_webhook() {
  local out good=0
  for _ in $(seq 1 120); do
    out=$(kubectl -n "$ns" apply --dry-run=server -f - 2>&1 <<<"$(settings_doc probe openobserve-account Enforce 15)") || true
    if [[ "$out" != *"failed calling webhook"* && "$out" != *"connection refused"* && "$out" != *"no endpoints"* ]]; then
      good=$((good + 1))
      [[ $good -ge 10 ]] && return 0
    else
      good=0
    fi
    sleep 1
  done
  echo "  the OrgSettings webhook is not steadily reachable: ${out}"
}

# kubectl_webhook ARGS...: kubectl -n ns ARGS, retried while the webhook cannot be reached.
kubectl_webhook() {
  local out
  for _ in $(seq 1 30); do
    out=$(kubectl -n "$ns" "$@" 2>&1) && return 0
    [[ "$out" == *"failed calling webhook"* ]] || break
    sleep 2
  done
  echo "$out" >&2
  return 1
}

settings_doc() {
  cat <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: OrgSettings
metadata: {name: $1, namespace: ${ns}}
spec:
  configRef: {name: $2}
  managementPolicy: $3
  scrapeInterval: $4
YAML
}

kind_doc() {
  local kind="$1" name="$2" config="$3" extra="$4"
  printf 'apiVersion: openobserve.ai/v1alpha1\nkind: %s\nmetadata: {name: %s, namespace: %s}\nspec:\n  configRef: {name: %s}\n%s\n' "$kind" "$name" "$ns" "$config" "$extra"
}

good_yaml='    receivers:
      otlp:
        protocols:
          grpc: {}
    exporters:
      debug: {}
    service:
      pipelines:
        logs:
          receivers: [otlp]
          exporters: [debug]'

declare -a every_kind=(
  "OrgSettings|scrapeInterval: 20"
  "AlertCalibrationConfig|frequencyMinutes: 120"
  "FleetSettings|resetOnDelete: false"
  "OncallRoutingConfig|defaultTeamId: none"
  "FleetConfig|yaml: 'x'"
  "Fleet|name: e2e-fleet"
  "FleetToken|name: e2e-token\n  tokenSecretRef: {name: e2e-token}"
)

if [[ "$method" == helm ]]; then
  chart_src="${CHART_DIR:-${root}/../openobserve-helm-chart/charts/o2-k8s-operator}"
  chart="${work}/o2-k8s-operator"
  cp -R "$chart_src" "$chart"
  OUT="${chart}/templates/crds" "${chart}/scripts/sync-crds.sh" "$root" 2>/dev/null
fi

if [[ "$method" == manifests ]] && ! kubectl get crd orgsettings.openobserve.ai >/dev/null 2>&1; then
  # deploy.sh installs a fixed list of CRDs that predates these kinds; the operator skips a kind whose CRD is missing.
  echo "deploy.sh did not install the org kind CRDs; applying them from manifests/ and restarting the operator"
  for f in orgsettings alertcalibrationconfigs fleetsettings oncallroutingconfigs fleetconfigs fleets fleettokens; do
    kubectl apply -f "${root}/manifests/01-o2${f}.crd.yaml" >/dev/null
    kubectl wait --for condition=established --timeout=60s "crd/${f}.openobserve.ai" >/dev/null
  done
  kubectl -n "$ns" rollout restart deploy/openobserve-operator >/dev/null
  kubectl -n "$ns" rollout status deploy/openobserve-operator --timeout=180s >/dev/null
fi
wait_webhook

echo "--- 1. default install: every org kind is refused and nothing reaches a server"
oss_before=$(hash "$oss_port" /api/default/settings)
for entry in "${every_kind[@]}"; do
  k="${entry%%|*}"
  refused "${k} while off" "$(kind_doc "$k" "off-$(tr '[:upper:]' '[:lower:]' <<<"$k")" openobserve-account "$(printf '%b' "  ${entry#*|}")")" "O2_ENABLE_ORG_KINDS"
done
[[ "$(hash "$oss_port" /api/default/settings)" == "$oss_before" ]] && ok "OSS settings untouched" || bad "OSS settings changed while every org kind was off"

echo "--- 2. enable the kinds; a Config without consent is still refused"
set_kinds all
refused "OrgSettings on a Config without consent" "$(settings_doc consent-probe openobserve-account Enforce 15)" "openobserve.ai/org-wide-kinds"
for c in openobserve-account openobserve-enterprise; do
  kubectl_webhook annotate "config.openobserve.ai/${c}" openobserve.ai/org-wide-kinds=org --overwrite
done
kubectl create namespace "$other_ns" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$other_ns" apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Secret
metadata: {name: creds}
stringData: {username: "${user}", password: "${pass}"}
---
apiVersion: openobserve.ai/v1alpha1
kind: Config
metadata:
  name: same-server
  annotations: {openobserve.ai/org-wide-kinds: org}
spec:
  endpoint: http://openobserve.openobserve.svc:5080/
  organization: default
  credentialsSecretRef: {name: creds, key: password}
YAML
ok "consent annotation on the Configs; a second Config for the OSS server in ${other_ns}"

echo "--- 2b. the skill's org-kinds examples pass the CRD schema and the webhook (server dry run, nothing is written)"
for f in "${root}"/skills/openobserve-k8s-operator/examples/org-kinds/*.yaml; do
  out=$(yq eval 'select(.kind != "Config" and .kind != "Secret") | .metadata.namespace = "'"$ns"'" | .spec.configRef.name = "openobserve-enterprise"' "$f" |
    kubectl apply --dry-run=server -f - 2>&1) && ok "skill example ${f##*/} accepted" || bad "skill example ${f##*/} refused: ${out}"
done

echo "--- 3. OrgSettings on OSS and Enterprise"
for target in "oss|${oss_port}|openobserve-account" "ent|${ent_port}|openobserve-enterprise"; do
  IFS='|' read -r label port config <<<"$target"
  res="orgsettings.openobserve.ai/settings-${label}"
  api "$port" POST /api/default/settings -d '{"span_id_field_name":"e2e_span_set_in_the_ui"}' >/dev/null
  kubectl apply -f - >/dev/null <<<"$(settings_doc "settings-${label}" "$config" Enforce 37)"
  if wait_synced "$res" Applied; then
    body=$(api "$port" GET /api/default/settings)
    expect "${label}: scrape_interval written" "$body" .data.scrape_interval 37
    expect "${label}: span_id_field_name set through the API survives" "$body" .data.span_id_field_name '"e2e_span_set_in_the_ui"'
  else
    bad "${label}: OrgSettings not Applied"
  fi
  if [[ "$label" == oss ]]; then
    refused "second OrgSettings for the same server and organization in ${other_ns}" \
      "$(settings_doc second same-server Enforce 15 | sed "s/namespace: ${ns}/namespace: ${other_ns}/")" "${ns}/settings-oss"
  fi
  before=$(hash "$port" /api/default/settings)
  kubectl -n "$ns" patch "$res" --type merge -p '{"spec":{"managementPolicy":"Observe","scrapeInterval":41}}' >/dev/null
  if wait_synced "$res" Observed; then
    [[ "$(field "$res" '{.status.conditions[?(@.type=="Drifted")].status}')" == True ]] && ok "${label}: Observe reports Drifted=True ($(field "$res" '{.status.conditions[?(@.type=="Drifted")].message}'))" || bad "${label}: Drifted is not True"
    [[ "$(field "$res" '{.status.observed.scrapeInterval}')" == 37 ]] && ok "${label}: status.observed.scrapeInterval = 37" || bad "${label}: status.observed = $(field "$res" '{.status.observed}')"
  else
    bad "${label}: Observe mode not reached"
  fi
  [[ "$(hash "$port" /api/default/settings)" == "$before" ]] && ok "${label}: GET body hash unchanged in Observe mode" || bad "${label}: Observe mode changed the settings"
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null
  expect "${label}: delete leaves the values" "$(api "$port" GET /api/default/settings)" .data.scrape_interval 37
done

echo "--- 4. AlertCalibrationConfig and FleetSettings on Enterprise"
for reset in false true; do
  res="alertcalibrationconfigs.openobserve.ai/calibration-${reset}"
  kubectl apply -f - >/dev/null <<<"$(kind_doc AlertCalibrationConfig "calibration-${reset}" openobserve-enterprise "  frequencyMinutes: 120
  windowMinutes: 600
  resetOnDelete: ${reset}")"
  wait_synced "$res" Applied || bad "calibration resetOnDelete=${reset} not Applied"
  expect "calibration (resetOnDelete ${reset}): set" "$(api "$ent_port" GET /api/v2/default/alert_calibration/config)" '[.frequency_minutes,.window_minutes]' '[120,600]'
  kubectl -n "$ns" patch "$res" --type merge -p '{"spec":{"frequencyMinutes":180}}' >/dev/null
  wait_synced "$res" Applied || true
  expect "calibration (resetOnDelete ${reset}): changed" "$(api "$ent_port" GET /api/v2/default/alert_calibration/config)" .frequency_minutes 180
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null
  want='[180,600]'; [[ "$reset" == true ]] && want='[1440,43200]'
  expect "calibration delete with resetOnDelete ${reset}" "$(api "$ent_port" GET /api/v2/default/alert_calibration/config)" '[.frequency_minutes,.window_minutes]' "$want"

  res="fleetsettings.openobserve.ai/fleet-settings-${reset}"
  kubectl apply -f - >/dev/null <<<"$(kind_doc FleetSettings "fleet-settings-${reset}" openobserve-enterprise "  restrictedComponents: [exec]
  fleetDefaults: {heartbeatIntervalSecs: 45}
  resetOnDelete: ${reset}")"
  wait_synced "$res" Applied || bad "fleet settings resetOnDelete=${reset} not Applied"
  expect "fleet settings (resetOnDelete ${reset}): set" "$(api "$ent_port" GET /api/default/fleet/settings)" '[.restricted_components,.fleet_defaults.heartbeat_interval_secs]' '[["exec"],45]'
  kubectl -n "$ns" patch "$res" --type merge -p '{"spec":{"fleetDefaults":{"heartbeatIntervalSecs":50}}}' >/dev/null
  wait_synced "$res" Applied || true
  expect "fleet settings (resetOnDelete ${reset}): changed" "$(api "$ent_port" GET /api/default/fleet/settings)" .fleet_defaults.heartbeat_interval_secs 50
  kubectl -n "$ns" delete "$res" --wait=true --timeout=60s >/dev/null
  want='[["exec"],50]'; [[ "$reset" == true ]] && want='[[],30]'
  expect "fleet settings delete with resetOnDelete ${reset}" "$(api "$ent_port" GET /api/default/fleet/settings)" '[.restricted_components,.fleet_defaults.heartbeat_interval_secs]' "$want"
done

echo "--- 5. OncallRoutingConfig on Enterprise, by teamRef"
kubectl apply -f - >/dev/null <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: OncallTeam
metadata: {name: routing-team, namespace: ${ns}}
spec:
  configRef: {name: openobserve-enterprise}
  name: e2e-routing-team
  members:
  - email: ${user}
YAML
if wait_reason oncallteams.openobserve.ai/routing-team Created 45 || [[ "$(field oncallteams.openobserve.ai/routing-team '{.status.conditions[?(@.type=="Ready")].status}')" == True ]]; then
  tid=$(field oncallteams.openobserve.ai/routing-team '{.status.teamId}')
  kubectl apply -f - >/dev/null <<<"$(kind_doc OncallRoutingConfig routing openobserve-enterprise '  defaultTeamRef: routing-team')"
  wait_synced oncallroutingconfigs.openobserve.ai/routing Applied || bad "routing not Applied"
  expect "routing: default team is the OncallTeam's ID" "$(api "$ent_port" GET /api/default/oncall/routing/config)" .default_team_id "\"${tid}\""
  kubectl -n "$ns" delete oncallroutingconfigs.openobserve.ai/routing --wait=true --timeout=60s >/dev/null
  expect "routing: delete clears the default team" "$(api "$ent_port" GET /api/default/oncall/routing/config)" .default_team_id null
else
  bad "OncallTeam routing-team not Ready"
fi
kubectl -n "$ns" delete oncallteams.openobserve.ai/routing-team --wait=true --timeout=90s >/dev/null || bad "delete the routing team"

echo "--- 6. fleet kinds on Enterprise"
kubectl apply -f - >/dev/null <<<"$(kind_doc FleetConfig bad-config openobserve-enterprise "  configId: e2e-bad
  yaml: |
    receivers: {}")"
wait_reason fleetconfigs.openobserve.ai/bad-config ValidationFailed && ok "bad yaml: ValidationFailed ($(field fleetconfigs.openobserve.ai/bad-config '{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-120))" || bad "bad yaml not ValidationFailed"
code=$(api "$ent_port" GET /api/default/fleet/configs/e2e-bad -o /dev/null -w '%{http_code}')
[[ "$code" == 404 ]] && ok "bad yaml: nothing created on the server" || bad "bad yaml: GET configs/e2e-bad answered ${code}"
kubectl -n "$ns" delete fleetconfigs.openobserve.ai/bad-config --wait=true --timeout=60s >/dev/null

kubectl apply -f - >/dev/null <<<"$(kind_doc FleetConfig edge-config openobserve-enterprise "  configId: e2e-edge
  message: v1
  yaml: |
${good_yaml}")"
wait_synced fleetconfigs.openobserve.ai/edge-config Created || bad "FleetConfig not Created"
[[ "$(field fleetconfigs.openobserve.ai/edge-config '{.status.version}')" == 1 ]] && ok "good yaml published as version 1" || bad "version $(field fleetconfigs.openobserve.ai/edge-config '{.status.version}'), want 1"
kubectl -n "$ns" patch fleetconfigs.openobserve.ai/edge-config --type merge -p "$(jq -nc --arg y "$(sed 's/^    //' <<<"$good_yaml" | sed 's/debug: {}/debug: {verbosity: basic}/')" '{spec:{yaml:$y, message:"v2"}}')" >/dev/null
wait_synced fleetconfigs.openobserve.ai/edge-config Published || bad "yaml change not Published"
expect "a yaml change is version 2" "$(api "$ent_port" GET /api/default/fleet/configs/e2e-edge)" .latest_version 2
refused "an exported FleetConfig still holding a placeholder" "$(kind_doc FleetConfig exported-config openobserve-enterprise "  configId: e2e-edge
  adopt: true
  yaml: |
${good_yaml}
    extensions:
      bearertokenauth: {token: REDACTED_BY_O2_EXPORT}")" "spec.yaml:extensions.bearertokenauth.token: still holds REDACTED_BY_O2_EXPORT"
expect "the refused export published nothing" "$(api "$ent_port" GET /api/default/fleet/configs/e2e-edge)" .latest_version 2

kubectl apply -f - >/dev/null <<<"$(kind_doc Fleet edge-fleet openobserve-enterprise '  name: e2e-edge-fleet
  fleetConfigRef: edge-config
  settings: {heartbeatIntervalSecs: 60}')"
wait_synced fleets.openobserve.ai/edge-fleet Created || bad "Fleet not Created"
fid=$(field fleets.openobserve.ai/edge-fleet '{.status.fleetId}')
expect "fleet: runs e2e-edge version 2, with its override" "$(api "$ent_port" GET "/api/default/fleet/fleets/${fid}")" '[.state.desired.config,.state.desired.version,.settings.heartbeat_interval_secs]' '["e2e-edge",2,60]'

kubectl apply -f - >/dev/null <<<"$(kind_doc FleetToken edge-token openobserve-enterprise '  name: e2e-edge-token
  fleetRef: edge-fleet
  expiresInDays: 7
  tokenSecretRef: {name: e2e-edge-token}')"
# A reconcile on a cached copy without the new status takes the token back from its Secret and reports Synced.
wait_synced fleettokens.openobserve.ai/edge-token 'Created|Synced' || bad "FleetToken not Created"
kid=$(field fleettokens.openobserve.ai/edge-token '{.status.tokenId}')
expect "one enrollment token issued for the new fleet" "$(api "$ent_port" GET '/api/default/fleet/tokens?offset=0&limit=1000')" \
  "[.items[] | select(.fleet.id == \"${fid}\" or .name == \"e2e-edge-token\") | .id]" "[\"${kid}\"]"
if kubectl -n "$ns" get secret e2e-edge-token -o jsonpath='{.data.token}' | base64 -d | grep -q '^o2ft_'; then ok "token Secret holds an o2ft_ token (value not printed)"; else bad "token Secret holds no o2ft_ token"; fi
kubectl -n "$ns" get fleettokens.openobserve.ai/edge-token -o json | grep -q 'o2ft_[A-Za-z0-9]\{20,\}' && bad "the token appears in the FleetToken object" || ok "the token is not in the FleetToken object"

kubectl -n "$ns" delete fleetconfigs.openobserve.ai/edge-config --wait=false >/dev/null
wait_reason fleetconfigs.openobserve.ai/edge-config ConfigInUse && ok "FleetConfig used by a fleet: ConfigInUse, kept" || bad "FleetConfig delete while in use"
kubectl -n "$ns" delete fleettokens.openobserve.ai/edge-token --wait=true --timeout=60s >/dev/null
expect "deleted token is listed as revoked" "$(api "$ent_port" GET '/api/default/fleet/tokens?offset=0&limit=1000')" "[.items[] | select(.id == \"${kid}\") | .revoked]" '[true]'
kubectl -n "$ns" delete fleets.openobserve.ai/edge-fleet --wait=true --timeout=120s >/dev/null || bad "delete the fleet"
gone fleetconfigs.openobserve.ai/edge-config 40 && ok "FleetConfig deleted once the fleet was gone" || bad "FleetConfig still there: $(field fleetconfigs.openobserve.ai/edge-config '{.status.conditions[?(@.type=="Ready")].message}')"
code=$(api "$ent_port" GET /api/default/fleet/configs/e2e-edge -o /dev/null -w '%{http_code}')
[[ "$code" == 404 ]] && ok "configuration gone from the server" || bad "GET configs/e2e-edge answered ${code}"

echo "--- 7. on OSS every Enterprise kind reports EnterpriseRequired"
declare -a ent_kinds=(
  "AlertCalibrationConfig|alertcalibrationconfigs|  frequencyMinutes: 120"
  "FleetSettings|fleetsettings|  resetOnDelete: false"
  "OncallRoutingConfig|oncallroutingconfigs|  defaultTeamId: none"
  "FleetConfig|fleetconfigs|  configId: e2e-oss\n  yaml: |\n${good_yaml}"
  "Fleet|fleets|  name: e2e-oss-fleet"
  "FleetToken|fleettokens|  name: e2e-oss-token\n  fleetId: default\n  tokenSecretRef: {name: e2e-oss-token}"
)
for entry in "${ent_kinds[@]}"; do
  IFS='|' read -r k plural extra <<<"$entry"
  kubectl apply -f - >/dev/null <<<"$(kind_doc "$k" oss-probe openobserve-account "$(printf '%b' "$extra")")"
  wait_reason "${plural}.openobserve.ai/oss-probe" EnterpriseRequired 30 && ok "OSS ${k}: EnterpriseRequired" || bad "OSS ${k} did not report EnterpriseRequired"
  kubectl -n "$ns" delete "${plural}.openobserve.ai/oss-probe" --wait=true --timeout=60s >/dev/null || bad "delete OSS ${k}"
done
kubectl -n "$ns" get secret e2e-oss-token >/dev/null 2>&1 && bad "a token Secret was written for OSS" || ok "nothing was created for the OSS probes"

echo "--- 8. turning the setting off with an object present: KindDisabled"
kubectl apply -f - >/dev/null <<<"$(settings_doc parked openobserve-account Observe 15)"
wait_synced orgsettings.openobserve.ai/parked Observed || bad "parked OrgSettings not Observed"
before=$(hash "$oss_port" /api/default/settings)
set_kinds ""
wait_reason orgsettings.openobserve.ai/parked KindDisabled 60 && ok "setting off: KindDisabled" || bad "setting off: not KindDisabled"
refused "OrgSettings spec change while off" "$(settings_doc parked openobserve-account Observe 16)" "O2_ENABLE_ORG_KINDS"
[[ "$(hash "$oss_port" /api/default/settings)" == "$before" ]] && ok "server untouched while the kind is off" || bad "server changed while the kind was off"
set_kinds all
kubectl -n "$ns" delete orgsettings.openobserve.ai/parked --wait=true --timeout=90s >/dev/null && ok "turned on again and deleted" || bad "parked OrgSettings not deleted"
kubectl delete namespace "$other_ns" --wait=false >/dev/null 2>&1 || true

exit "$rc"
