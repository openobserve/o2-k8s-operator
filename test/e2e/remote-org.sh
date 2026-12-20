# Sourced by remote.sh. The org-wide kinds on a shared server write nothing org-wide:
#   (a) with the setting off, the webhook refuses an OrgSettings and a FleetConfig named with the run prefix;
#   (b) with config.orgKindsObserveOnly=true, Observe fixtures whose spec differs from the server read only: the sha256 of
#       the settings, alert calibration, fleet settings and routing GET bodies is the same before, during and after.
# Only hashes and match booleans are printed, never the bodies.

org_hash() { call GET "$1"; if [[ "$CODE" == 2* ]]; then printf '%s' "$BODY" | shasum -a 256 | cut -d' ' -f1; else echo "http-${CODE}"; fi; }
org_paths=("/api/${org}/settings" "/api/v2/${org}/alert_calibration/config" "/api/${org}/fleet/settings" "/api/${org}/oncall/routing/config")
org_hashes() { local p; for p in "${org_paths[@]}"; do org_hash "$p"; done; }

log "org-wide kinds (a): refused while O2_ENABLE_ORG_KINDS is off"
for doc in "OrgSettings|scrapeInterval: 15" "FleetConfig|yaml: 'x'"; do
  k="${doc%%|*}"
  out=$(printf 'apiVersion: openobserve.ai/v1alpha1\nkind: %s\nmetadata: {name: %s-off-%s}\nspec:\n  configRef: {name: %s-config}\n  %s\n' \
    "$k" "$K" "$(tr '[:upper:]' '[:lower:]' <<<"$k")" "$K" "${doc#*|}" | kubectl -n "$ns" apply -f - 2>&1) && {
    failc "org: ${k} was accepted while the kind is off"
    kubectl -n "$ns" delete "$(tr '[:upper:]' '[:lower:]' <<<"$k")s.openobserve.ai/${K}-off-$(tr '[:upper:]' '[:lower:]' <<<"$k")" --wait=false >/dev/null 2>&1 || true
  }
  if [[ "$out" == *"O2_ENABLE_ORG_KINDS"* ]]; then pass "org: ${k} refused by the webhook while off"; else failc "org: ${k} not refused for the setting: ${out:0:200}"; fi
done

# The Service can still route to a pod that stopped listening right after a restart, so ten probes in a row must succeed.
org_wait_webhook() {
  local i out ok=0
  for i in $(seq 1 120); do
    if out=$(kubectl -n "$ns" apply --dry-run=server -f - 2>&1 <<YAML
apiVersion: openobserve.ai/v1alpha1
kind: Function
metadata: {name: ${K}-webhook-probe}
spec: {configRef: {name: ${K}-config}, name: ${P}_webhook_probe, function: "."}
YAML
    ) || [[ "$out" != *"failed calling webhook"* ]]; then
      ok=$((ok + 1))
      [[ $ok -ge 10 ]] && return 0
    else
      ok=0
    fi
    sleep 1
  done
  failc "org: the webhook was not steadily reachable 120s after the restart"
}

# org_kubectl ARGS...: kubectl -n ns ARGS with stdin, retried while the webhook cannot be reached; prints the last output.
org_kubectl() {
  local in out rc i
  in=$(cat)
  for i in $(seq 1 30); do
    out=$(kubectl -n "$ns" "$@" 2>&1 <<<"$in") && { printf '%s' "$out"; return 0; }
    rc=$?
    [[ "$out" == *"failed calling webhook"* ]] || break
    sleep 2
  done
  printf '%s' "$out"
  return "$rc"
}

log "org-wide kinds (b): Observe only, nothing written"
before=$(org_hashes)
helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values \
  --set 'config.orgKinds={OrgSettings,AlertCalibrationConfig,FleetSettings,OncallRoutingConfig}' --set config.orgKindsObserveOnly=true \
  --wait --timeout 5m >/dev/null
kubectl -n "$ns" rollout status "deploy/${release}" --timeout=180s >/dev/null
org_wait_webhook
org_kubectl annotate "config.openobserve.ai/${K}-config" openobserve.ai/org-wide-kinds=org --overwrite </dev/null >/dev/null
call GET "/api/${org}/settings"
scrape=$(jq -r '(.data.scrape_interval // 15) + 1' <<<"$BODY" 2>/dev/null || echo 16)
call GET "/api/v2/${org}/alert_calibration/config"
freq=$(jq -r 'if (.frequency_minutes // 1440) >= 43200 then 60 else (.frequency_minutes // 1440) + 1 end' <<<"$BODY" 2>/dev/null || echo 61)
call GET "/api/${org}/fleet/settings"
hb=$(jq -r 'if (.fleet_defaults.heartbeat_interval_secs // 30) >= 3600 then 5 else (.fleet_defaults.heartbeat_interval_secs // 30) + 1 end' <<<"$BODY" 2>/dev/null || echo 31)
org_fixtures="apiVersion: openobserve.ai/v1alpha1
kind: OrgSettings
metadata: {name: ${K}-orgsettings}
spec: {configRef: {name: ${K}-config}, managementPolicy: Observe, scrapeInterval: ${scrape}}
---
apiVersion: openobserve.ai/v1alpha1
kind: AlertCalibrationConfig
metadata: {name: ${K}-calibration}
spec: {configRef: {name: ${K}-config}, managementPolicy: Observe, frequencyMinutes: ${freq}, resetOnDelete: false}
---
apiVersion: openobserve.ai/v1alpha1
kind: FleetSettings
metadata: {name: ${K}-fleetsettings}
spec: {configRef: {name: ${K}-config}, managementPolicy: Observe, fleetDefaults: {heartbeatIntervalSecs: ${hb}}, resetOnDelete: false}
---
apiVersion: openobserve.ai/v1alpha1
kind: OncallRoutingConfig
metadata: {name: ${K}-routing}
spec: {configRef: {name: ${K}-config}, managementPolicy: Observe, defaultTeamId: ${P}_no_such_team}"
if out=$(org_kubectl apply -f - <<<"$org_fixtures"); then
  for res in "orgsettings.openobserve.ai/${K}-orgsettings" "alertcalibrationconfigs.openobserve.ai/${K}-calibration" \
    "fleetsettings.openobserve.ai/${K}-fleetsettings" "oncallroutingconfigs.openobserve.ai/${K}-routing"; do
    reason=""
    for _ in $(seq 1 45); do
      reason=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
      [[ "$reason" == Observed || "$reason" == EnterpriseRequired || "$reason" == FeatureDisabled ]] && break
      sleep 2
    done
    kind="${res%%.*}"
    case "${edition}/${reason}" in
      */Observed)
        if [[ "$edition" == opensource && "$kind" != orgsettings ]]; then
          failc "org: ${kind} Observed on open source, want EnterpriseRequired"
        else
          pass "org: ${kind} Observed, Drifted=$(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Drifted")].status}')"
        fi ;;
      opensource/EnterpriseRequired) [[ "$kind" == orgsettings ]] && failc "org: OrgSettings reports EnterpriseRequired on open source" || pass "org: ${kind} EnterpriseRequired on open source" ;;
      */EnterpriseRequired | */FeatureDisabled) diffc "org: SKIP ${kind}: ${reason} ($(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-160))" ;;
      *) failc "org: ${kind} Ready reason '${reason}': $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' | cut -c1-200)" ;;
    esac
  done
else
  failc "org: Observe fixtures refused: ${out:0:300}"
fi
during=$(org_hashes)
if [[ "$during" == "$before" ]]; then pass "org: the four GET body hashes match while observing"; else failc "org: a GET body hash changed while observing"; fi
kubectl -n "$ns" delete -f - --wait=true --timeout=120s >/dev/null 2>&1 <<<"$org_fixtures" || failc "org: deleting the Observe fixtures"
after=$(org_hashes)
if [[ "$after" == "$before" ]]; then pass "org: the four GET body hashes match after deleting the fixtures"; else failc "org: a GET body hash changed after deleting the fixtures"; fi
helm upgrade "$release" "$chart" --namespace "$ns" --reuse-values --set-json 'config.orgKinds=[]' --set config.orgKindsObserveOnly=false \
  --wait --timeout 5m >/dev/null || failc "org: restoring the Helm values"
org_wait_webhook
kubectl -n "$ns" annotate "config.openobserve.ai/${K}-config" openobserve.ai/org-wide-kinds- >/dev/null 2>&1 || true
