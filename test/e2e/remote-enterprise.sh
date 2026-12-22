# Sourced by remote.sh: checks of the Enterprise kinds against the real server, with remote.sh's helpers, run prefix and
# safety guards. Every object it reads or changes is one of this run's (P-prefixed, or found by an ID this run recorded).

# ent_on FEATURE LABEL: true when the feature is on; otherwise records the skip and its reason.
ent_on() {
  [[ "$1" == on ]] && return 0
  results+=("SKIP  $2: $1")
  return 1
}

if ent_on "$feat_anomaly" "anomaly alert"; then
  res="anomalyalert.openobserve.ai/${K}-anomaly"
  aid=$(kget "$res" -o jsonpath='{.status.anomalyId}')
  if [[ -z "$aid" ]]; then
    failc "anomaly: not synced: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    get "/api/${org}/anomaly_detection/${aid}" >/dev/null || true
    expect "anomaly: on the server, disabled, not delivering" "$BODY" '[.name, .stream_name, .enabled, .alert_enabled]' "[\"${P}_anomaly\",\"${P}_logs\",false,false]"
    expect "anomaly: minimal training, no retrain" "$BODY" '[.training_window_days, .retrain_interval_days]' '[1,0]'
    expect "anomaly: in folder ${P}_ent" "$BODY" .folder_id "\"$(kget "folder.openobserve.ai/${K}-folder-ent" -o jsonpath='{.status.folderId}')\""
    expect "anomaly: not trained (disabled)" "$BODY" .is_trained false
    kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"description":"o2e2e edited"}}' >/dev/null 2>&1 || true
    wait_synced "$res" || true
    get "/api/${org}/anomaly_detection/${aid}" >/dev/null || true
    expect "anomaly: update kept the id" "\"$(kget "$res" -o jsonpath='{.status.anomalyId}')\"" . "\"${aid}\""
    expect "anomaly: description updated, still disabled" "$BODY" '[.description, .enabled]' '["o2e2e edited",false]'
  fi
fi

if ent_on "$feat_downtimes" "downtime"; then
  res="downtime.openobserve.ai/${K}-downtime"
  did=$(kget "$res" -o jsonpath='{.status.downtimeId}')
  if [[ -z "$did" ]]; then
    failc "downtime: not synced: $(kget "$res" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    get "/api/v2/${org}/downtimes/${did}" >/dev/null || true
    custom=$(kget "alert/${K}-alert-custom" -o jsonpath='{.status.openobserveId}')
    entf=$(kget "folder.openobserve.ai/${K}-folder-ent" -o jsonpath='{.status.folderId}')
    expect "downtime: scheduled a month ahead, no banner, no notifications" "$BODY" '[.name, .status, .show_banner, .notifications]' "[\"${P}_downtime\",\"scheduled\",false,null]"
    expect "downtime: targets only this run's alert and folder" "$BODY" '[.targets[] | [.module, .folders.kind, (.folders.folder_ids // []), (.ids // [])]]' \
      "[[\"alerts\",\"all\",[],[\"${custom}\"]],[\"anomaly_detections\",\"some\",[\"${entf}\"],[]]]"
    version=$(jq .version <<<"$BODY")
    kubectl -n "$ns" patch "$res" --type=merge -p '{"spec":{"reason":"o2e2e edited"}}' >/dev/null 2>&1 || true
    wait_synced "$res" || true
    get "/api/v2/${org}/downtimes/${did}" >/dev/null || true
    expect "downtime: update kept the id" "\"$(kget "$res" -o jsonpath='{.status.downtimeId}')\"" . "\"${did}\""
    expect "downtime: reason updated with the next version" "$BODY" "[.reason, .version > ${version:-0}]" '["o2e2e edited",true]'
  fi
fi

if ent_on "$feat_patterns" "regex pattern"; then
  pres="regexpattern.openobserve.ai/${K}-pattern"
  ares="streampatternassociation.openobserve.ai/${K}-association"
  pid=$(kget "$pres" -o jsonpath='{.status.patternId}')
  if [[ -z "$pid" ]]; then
    failc "pattern: not synced: $(kget "$pres" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    get "/api/${org}/re_patterns" >/dev/null || true
    expect "pattern: on the server" "$BODY" "[.patterns[] | select(.id == \"${pid}\") | [.name, .pattern]]" "[[\"${P}_pattern\",\"o2e2e[0-9]+\"]]"
    get "/api/${org}/streams/${P}_redact/schema?type=logs" >/dev/null || true
    expect "association: applied at search time to ${P}_redact.message" "$BODY" "[.pattern_associations[]? | select(.pattern_id == \"${pid}\") | [.field, .policy, .apply_at]]" '[["message","Redact","AtSearch"]]'
    kubectl -n "$ns" patch "$ares" --type=merge -p '{"spec":{"policy":"Hash"}}' >/dev/null 2>&1 || true
    wait_synced "$ares" || true
    get "/api/${org}/streams/${P}_redact/schema?type=logs" >/dev/null || true
    expect "association: edited in place" "$BODY" "[.pattern_associations[]? | select(.pattern_id == \"${pid}\") | .policy]" '["Hash"]'
    kubectl -n "$ns" patch "$pres" --type=merge -p '{"spec":{"pattern":"o2e2e[0-9]{2}"}}' >/dev/null 2>&1 || true
    wait_synced "$pres" || true
    get "/api/${org}/re_patterns" >/dev/null || true
    expect "pattern: expression updated, id kept" "$BODY" "[.patterns[] | select(.id == \"${pid}\") | .pattern]" '["o2e2e[0-9]{2}"]'
  fi
fi

if ent_on "$feat_oncall" "on-call team"; then
  tres="oncallteam.openobserve.ai/${K}-team"
  tid=$(kget "$tres" -o jsonpath='{.status.teamId}')
  if [[ -z "$tid" ]]; then
    failc "team: not synced: $(kget "$tres" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    get "/api/${org}/oncall/teams/${tid}" >/dev/null || true
    expect "team: on the server" "$BODY" '[.name, .timezone]' "[\"${P}_team\",\"UTC\"]"
    get "/api/${org}/oncall/teams/${tid}/members" >/dev/null || true
    # The member's email is the Config's own account: compared, never printed.
    if [[ "$(jq -r '[.[].user_email | ascii_downcase] | join(",")' <<<"$BODY")" == "$(tr '[:upper:]' '[:lower:]' <<<"$O2_E2E_USERNAME")" ]]; then
      pass "team: its only member is the Config's own account, read from the Config's Secret"
    else
      failc "team: members are not exactly the Config's own account ($(jq length <<<"$BODY") member(s))"
    fi
    get "/api/${org}/oncall/teams/${tid}/schedule" >/dev/null || true
    expect "team: schedule" "$BODY" '[.rotations[] | [.id, (.shift_rules[0].members | length), .shift_rules[0].shift_micros]]' '[["primary",1,604800000000]]'
    get "/api/${org}/oncall/teams/${tid}/policy" >/dev/null || true
    expect "team: email-only ladder paging the rotation" "$BODY" '[.rungs[] | [.priority, .channels, [.steps[].targets[].rotation_id]]]' '[[1,["email"],["primary"]]]'
    get "/api/${org}/oncall/teams/${tid}/channel" >/dev/null || true
    expect "team: no channel of its own" "$BODY" '.destinations' '[]'
    get "/api/${org}/oncall/ownership" >/dev/null || true
    expect "rule: claims service=${P}_svc for the team, and nothing else" "$BODY" "[.[] | select(.team_id == \"${tid}\") | .dimensions]" "[{\"service\":\"${P}_svc\"}]"
    kubectl -n "$ns" patch "$tres" --type=merge -p '{"spec":{"description":"o2e2e edited"}}' >/dev/null 2>&1 || true
    wait_synced "$tres" || true
    get "/api/${org}/oncall/teams/${tid}" >/dev/null || true
    expect "team: update kept the id" "\"$(kget "$tres" -o jsonpath='{.status.teamId}')\"" . "\"${tid}\""
    expect "team: description updated" "$BODY" .description '"o2e2e edited"'
  fi
fi

if ent_on "$feat_incidents" "incident integration"; then
  ires="incidentintegration.openobserve.ai/${K}-incident"
  iid=$(kget "$ires" -o jsonpath='{.status.integrationId}')
  if [[ -z "$iid" ]]; then
    failc "integration: not synced: $(kget "$ires" -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
  else
    printf '%s\t%s\n' "${P}_incident" "$iid" >> "${work}/incidents"
    ledger_add incident "$iid" "${P}_incident" || true
    call GET "/api/v2/${org}/incidents/integrations/${iid}/senders"
    expect "integration: on the server (senders route)" "\"${CODE}\"" . '"200"'
    tok=$(kubectl -n "$ns" get secret "${K}-incident-token" -o jsonpath='{.data.token}' 2>/dev/null | base64 -d 2>/dev/null || true)
    path=$(kubectl -n "$ns" get secret "${K}-incident-token" -o jsonpath='{.data.url}' 2>/dev/null | base64 -d 2>/dev/null || true)
    if [[ -n "$tok" && "$path" == "/api/v2/${org}/incidents/events/${tok}" ]]; then pass "integration: the token and its events path are in the owned Secret"; else failc "integration: the Secret has no matching token and path"; fi
    expect "integration: Secret owned by the resource" "\"$(kubectl -n "$ns" get secret "${K}-incident-token" -o jsonpath='{.metadata.ownerReferences[0].kind}' 2>/dev/null)\"" . '"IncidentIntegration"'
    if [[ -n "$tok" ]] && kubectl -n "$ns" get "$ires" -o json | grep -qF "$tok"; then failc "integration: the token appears in the resource"; else pass "integration: the token is not in the resource or its status"; fi
    kubectl -n "$ns" patch "$ires" --type=merge -p "{\"spec\":{\"rotateToken\":1,\"name\":\"${P}_incident2\"}}" >/dev/null 2>&1 || true
    printf '%s\t%s\n' "${P}_incident2" "$iid" >> "${work}/incidents"
    ledger_add incident "$iid" "${P}_incident2" || true
    wait_synced "$ires" || true
    tok2=$(kubectl -n "$ns" get secret "${K}-incident-token" -o jsonpath='{.data.token}' 2>/dev/null | base64 -d 2>/dev/null || true)
    if [[ -n "$tok2" && "$tok2" != "$tok" ]]; then pass "integration: rotateToken wrote a new token to the Secret"; else failc "integration: the token did not change"; fi
    expect "integration: update kept the id" "\"$(kget "$ires" -o jsonpath='{.status.integrationId}')\"" . "\"${iid}\""
  fi
fi
