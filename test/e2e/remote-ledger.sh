# Sourced by remote.sh, and by remote-cleanup-test.sh and remote-statuspages-test.sh with a mock call, get, kubectl, failc and diffc.
# The run's cleanup ledger: every object the run made the server create, recorded by its ID only once the server confirmed
# it (an operator status ID, or a 2xx). Teardown deletes only objects in the ledger, by ID, each after checking that the
# object still carries a name recorded for it. A listing is read only to look up a recorded ID, never to choose a delete.
#
# A ledger line is "kind<TAB>id<TAB>org<TAB>name<TAB>extra"; extra is the folder ID, folder type, stream type, module, or
# for a domain claim its page ID. Organization-wide objects the server makes on its own, such as slo_slices, are never
# recorded, so they are never deleted.

# ledger_order is the delete order: users before what they use, children before their folders, claims before their page.
ledger_order="pattern rule team downtime anomaly incident composite slo alert status_page_domain status_page synthetic pipeline dashboard destination template function folder savedview stream"

# ledger_segment VALUE: whether VALUE may be put into a URL path or query as is: a plain identifier, never a dot segment.
ledger_segment() { [[ "$1" =~ ^[A-Za-z0-9_.~-]+$ && "$1" != . && "$1" != .. ]]; }

# ledger_init starts the run's empty ledger; until it exists nothing is recorded, and teardown deletes nothing.
ledger_init() { : > "${work}/ledger"; }

# ledger_owned KIND NAME: whether NAME is one this run may have created for KIND.
ledger_owned() {
  case "$1" in
    stream) is_ours "${2#trace_time_index_}" ;;
    status_page_domain) [[ "$2" == "${K}.o2e2e.invalid" ]] ;;
    *) is_ours "$2" ;;
  esac
}

# ledger_add KIND ID NAME [EXTRA] records an object the server confirmed it created; anything incomplete is refused.
ledger_add() {
  local kind="$1" id="$2" name="$3" extra="${4:-}" line
  if [[ ! -f "${work}/ledger" ]]; then
    echo "ledger: no ledger, so ${kind} ${id} is not recorded" >&2
    return 1
  fi
  if [[ " ${ledger_order} " != *" ${kind} "* || -z "$id" || "$id" == null || -z "$name" ]] || ! ledger_owned "$kind" "$name" ||
    ! ledger_segment "$id" || { [[ -n "$extra" ]] && ! ledger_segment "$extra"; } ||
    [[ "${id}${name}${extra}" == *$'\t'* || "${id}${name}${extra}" == *$'\n'* ]]; then
    echo "ledger: refused to record ${kind} '${id}' named '${name}'" >&2
    return 1
  fi
  line="$(printf '%s\t%s\t%s\t%s\t%s' "$kind" "$id" "$org" "$name" "$extra")"
  grep -qxF -- "$line" "${work}/ledger" || printf '%s\n' "$line" >> "${work}/ledger"
}

# ledger_harvest records the server IDs the operator wrote into the status of this run's custom resources; a status ID
# is set only after OpenObserve accepted the create. Only a resource of the run's Config whose recorded organization and
# server, where it records them, are the run's counts. It is safe to run often: lines are recorded once. A kind that
# cannot be read is a failure, since its objects are then reported if left, never deleted.
ledger_harvest() {
  local kind prog rows json k id name extra
  if [[ ! -f "${work}/ledger" ]]; then
    failc "ledger: no ledger, so the resources' server IDs are not recorded"
    return 0
  fi
  while IFS='|' read -r kind prog; do
    if ! json="$(kubectl -n "$ns" get "$kind" -o json 2>"${work}/harvest-err")" ||
      ! rows="$(jq -r --arg cfg "${K}-config" --arg org "$org" --arg ep "$(tr '[:upper:]' '[:lower:]' <<<"${endpoint%/}")" \
        ".items[] | select(.spec.configRef.name == \$cfg and (.status.organization // \$org) == \$org
          and ((.status.endpoint // \$ep) | ascii_downcase | rtrimstr(\"/\")) == \$ep) | ${prog}
          | select(.[1] != null and .[1] != \"\" and .[2] != null and .[2] != \"\") | map(. // \"\" | tostring) | join(\"\\u001f\")" <<<"$json" 2>/dev/null)"; then
      failc "ledger: could not read the ${kind} resources, so their server IDs are not recorded: $(head -c 160 "${work}/harvest-err" 2>/dev/null)"
      continue
    fi
    # A unit separator keeps an empty field in place, where a tab run would close up and shift the fields after it.
    while IFS=$'\x1f' read -r k id name extra; do
      [[ -n "$k" ]] && ledger_add "$k" "$id" "$name" "$extra" || true
    done <<<"$rows"
  done <<'KINDS'
alerts|(["alert", .status.openobserveId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "alerts"])
compositealerts.openobserve.ai|(["composite", .status.alertId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "alerts"])
slos.openobserve.ai|(["slo", .status.sloId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "alerts"])
synthetics.openobserve.ai|(["synthetic", .status.syntheticId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "synthetics"])
statuspages.openobserve.ai|["status_page", .status.statusPageId, .spec.name, ""]
statuspagedomains.openobserve.ai|["status_page_domain", .status.domainId, .spec.domain, .status.statusPageId]
pipelines|["pipeline", .status.openobservePipelineId, .spec.name, ""]
dashboards|(["dashboard", .status.dashboardId, .spec.title, .status.folderId]), (["folder", .status.folderId, .spec.folderName, "dashboards"])
destinations|select((.status.observedGeneration // 0) > 0) | ["destination", .spec.name, .spec.name, (if .spec.type == "http" and (.spec.destinationTypeName // "") != "" then "pipeline" else "" end)]
alerttemplates|select((.status.observedGeneration // 0) > 0) | ["template", .spec.name, .spec.name, ""]
functions|select((.status.openobserveFunctionId // "") != "") | ["function", .spec.name, .spec.name, ""]
folders.openobserve.ai|["folder", .status.folderId, .spec.name, .spec.type]
savedviews.openobserve.ai|["savedview", .status.viewId, .spec.name, ""]
streams.openobserve.ai|["stream", .status.effectiveName, .status.effectiveName, (.spec.streamType // "logs")]
anomalyalerts.openobserve.ai|(["anomaly", .status.anomalyId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "alerts"])
downtimes.openobserve.ai|(["downtime", .status.downtimeId, .spec.name, ""]), (["folder", .status.folderId, .spec.folderName, "downtimes"])
regexpatterns.openobserve.ai|["pattern", .status.patternId, .spec.name, ""]
oncallteams.openobserve.ai|["team", .status.teamId, .spec.name, ""]
oncallownershiprules.openobserve.ai|["rule", .status.ruleId, (.spec.dimensions // {} | [.[]] | sort | join(",")), ""]
incidentintegrations.openobserve.ai|["incident", .status.integrationId, .spec.name, ""]
KINDS
  return 0
}

# ledger_ingested KIND STREAM records the streams the server confirmed a write into, with their server bookkeeping.
ledger_ingested() {
  local kind="$1" stream="$2" t
  ledger_add stream "$stream" "$stream" "$kind" || return 0
  ledger_add stream "$stream" "$stream" file_list || true
  if [[ "$kind" == traces ]]; then
    for t in metadata file_list; do
      ledger_add stream "trace_time_index_${stream}" "trace_time_index_${stream}" "$t" || true
    done
  fi
}

# ledger_listed PATH ARRAY ROW ID prints "id<TAB>name<TAB>extra" for the one entry of the complete list ARRAY of the
# reply to PATH whose id is the string ID, nothing when none is; one JSON document holding that list is required, a
# name must be a non-empty string, and two entries with that id fail.
ledger_listed() {
  get "$1" >/dev/null 2>&1 || return 1
  jq -r -s --arg id "$4" "if length != 1 then error(\"not one JSON document\") else .[0] end | ($2) as \$list
    | if (\$list | type) != \"array\" then error(\"no list\") else [\$list[] | $3 | map(. // \"\" | tostring) | select(.[0] == \$id)] end
    | if length > 1 then error(\"the id is listed twice\") elif length == 1 and .[0][1] == \"\" then error(\"no name\") else .[] | @tsv end" <<<"$BODY" 2>/dev/null
}

# ledger_lookup KIND ID EXTRA sets LOOK_NAME and LOOK_EXTRA for the object ID now on the server; it returns 0 when found,
# 3 when a complete answer shows it gone, and 1 when that cannot be told.
LOOK_NAME=""
LOOK_EXTRA=""
LEDGER_NAME=""
ledger_lookup() {
  local kind="$1" id="$2" extra="$3" line
  LOOK_NAME="" LOOK_EXTRA=""
  ledger_segment "$id" || return 1
  [[ -z "$extra" ]] || ledger_segment "$extra" || return 1
  case "$kind" in
    incident)
      # The only read that names an integration is the list, which makes the server create the organization's default
      # integration; with no read that confirms its name, a left integration is reported for manual cleanup, never deleted.
      call GET "/api/v2/${org}/incidents/integrations/${id}/senders"
      [[ "$CODE" == 404 ]] && return 3
      return 1 ;;
    status_page | synthetic)
      if [[ "$kind" == status_page ]]; then call GET "/api/${org}/status_pages/${id}"; else call GET "/api/${org}/synthetics/${id}"; fi
      # A 404 says the object is gone only when the complete list of its kind leaves it out too.
      if [[ "$CODE" == 404 ]]; then
        ledger_gone_from_list "$kind" "$id" && return 3
        return 1
      fi
      [[ "$CODE" == 2* ]] || return 1
      line="$(jq -r -s --arg id "$id" 'if length != 1 then error("not one object") else .[0] end
        | if (.id | tostring) != $id or (.name | type) != "string" or .name == "" then error("not the object asked for") else . end
        | [(.id | tostring), .name, (.folder_id // "" | tostring)] | @tsv' <<<"$BODY" 2>/dev/null)" || return 1
      ;;
    status_page_domain)
      # A claim is read only through its page's list; the page gone takes the claim with it.
      call GET "/api/${org}/status_pages/${extra}/domains"
      if [[ "$CODE" == 404 ]]; then
        ledger_gone_from_list status_page "$extra" && return 3
        return 1
      fi
      [[ "$CODE" == 2* ]] || return 1
      line="$(jq -r -s --arg id "$id" 'if length != 1 or (.[0] | type) != "array" then error("not one claim list") else .[0] end
        | [.[] | select((.id | tostring) == $id)] | if length > 1 then error("listed twice") else . end
        | .[] | if (.domain | type) != "string" or .domain == "" then error("no hostname") else . end
        | select(.released_at == null) | [(.id | tostring), .domain, ""] | @tsv' <<<"$BODY" 2>/dev/null)" || return 1
      ;;
    composite | alert) line="$(ledger_listed "/api/v2/${org}/alerts" .list '[.alert_id, .name, .folder_id]' "$id")" || return 1 ;;
    slo) line="$(ledger_listed "/api/${org}/slos" .list '[.id, .name, .folder_id]' "$id")" || return 1 ;;
    pipeline) line="$(ledger_listed "/api/${org}/pipelines" .list '[.pipeline_id, .name]' "$id")" || return 1 ;;
    dashboard) line="$(ledger_listed "/api/${org}/dashboards?folder=${extra}" .dashboards '[(.dashboard_id // .v8.dashboardId), (.title // .v8.title // .v7.title)]' "$id")" || return 1 ;;
    destination) line="$(ledger_listed "/api/${org}/alerts/destinations${extra:+?module=${extra}}" . '[.name, .name]' "$id")" || return 1 ;;
    template) line="$(ledger_listed "/api/${org}/alerts/templates" . '[.name, .name]' "$id")" || return 1 ;;
    function) line="$(ledger_listed "/api/${org}/functions" .list '[.name, .name]' "$id")" || return 1 ;;
    folder) line="$(ledger_listed "/api/v2/${org}/folders/${extra}" .list '[.folderId, .name]' "$id")" || return 1 ;;
    savedview) line="$(ledger_listed "/api/${org}/savedviews" .views '[.view_id, .view_name]' "$id")" || return 1 ;;
    stream) line="$(ledger_listed "/api/${org}/streams?type=${extra}" .list '[.name, .name]' "$id")" || return 1 ;;
    pattern) line="$(ledger_listed "/api/${org}/re_patterns" .patterns '[.id, .name]' "$id")" || return 1 ;;
    rule) line="$(ledger_listed "/api/${org}/oncall/ownership" . '[.id, (.dimensions | [.[]] | sort | join(","))]' "$id")" || return 1 ;;
    team) line="$(ledger_listed "/api/${org}/oncall/teams" . '[.id, .name]' "$id")" || return 1 ;;
    downtime) line="$(ledger_listed "/api/v2/${org}/downtimes" .items '[.id, .name, .status]' "$id")" || return 1 ;;
    anomaly) line="$(ledger_listed "/api/${org}/anomaly_detection" . '[.anomaly_id, .name]' "$id")" || return 1 ;;
    *) return 1 ;;
  esac
  [[ -n "$line" ]] || return 3
  # cut keeps an empty field in place, where read with a tab IFS would close it up and shift the fields after it.
  [[ "$(cut -f1 <<<"$line")" == "$id" ]] || return 1
  LOOK_NAME="$(cut -f2 <<<"$line")"
  LOOK_EXTRA="$(cut -f3 <<<"$line")"
  [[ -n "$LOOK_NAME" ]] || return 1
  return 0
}

# ledger_gone_from_list KIND ID: whether the complete list of status pages or synthetics answers without ID.
ledger_gone_from_list() {
  local kind="$1" id="$2"
  if [[ "$kind" == status_page ]]; then
    get "/api/${org}/status_pages" >/dev/null 2>&1 || return 1
    status_page_rows > "${work}/gone-rows" 2>/dev/null || return 1
    ! cut -f1 "${work}/gone-rows" | grep -qxF -- "$id"
  else
    synthetic_list "${work}/gone-rows" 2>/dev/null && ((syn_listed)) || return 1
    ! cut -f2 "${work}/gone-rows" | grep -qxF -- "$id"
  fi
}

# ledger_path KIND ID EXTRA is the DELETE path of a recorded object; EXTRA is its current folder, or the recorded extra.
ledger_path() {
  local kind="$1" id="$2" extra="$3"
  case "$kind" in
    composite | alert) echo "/api/v2/${org}/alerts/${id}?folder=${extra}" ;;
    slo) echo "/api/${org}/slos/${id}?folder=${extra}" ;;
    status_page) echo "/api/${org}/status_pages/${id}" ;;
    status_page_domain) echo "/api/${org}/status_pages/domains/${id}" ;;
    synthetic) echo "/api/${org}/synthetics/${id}?folder=${extra}" ;;
    pipeline) echo "/api/${org}/pipelines/${id}" ;;
    dashboard) echo "/api/${org}/dashboards/${id}?folder=${extra}" ;;
    destination) echo "/api/${org}/alerts/destinations/${id}" ;;
    template) echo "/api/${org}/alerts/templates/${id}" ;;
    function) echo "/api/${org}/functions/${id}" ;;
    folder) echo "/api/v2/${org}/folders/${extra}/${id}" ;;
    savedview) echo "/api/${org}/savedviews/${id}" ;;
    stream) echo "/api/${org}/streams/${id}?type=${extra}" ;;
    pattern) echo "/api/${org}/re_patterns/${id}" ;;
    rule) echo "/api/${org}/oncall/ownership/${id}" ;;
    team) echo "/api/${org}/oncall/teams/${id}" ;;
    downtime) echo "/api/v2/${org}/downtimes/${id}" ;;
    anomaly) echo "/api/${org}/anomaly_detection/${id}" ;;
    incident) echo "/api/v2/${org}/incidents/integrations/${id}" ;;
  esac
}

# ledger_delete KIND ID EXTRA NAMES deletes one recorded object if it is still there under one of the names recorded for it
# (NAMES, one per line).
ledger_delete() {
  local kind="$1" id="$2" extra="$3" names="$4" rc=0 where
  LEDGER_NAME="$(head -1 <<<"$names")"
  ledger_lookup "$kind" "$id" "$extra" || rc=$?
  case "$rc" in
    3) echo "already gone: ${kind} ${id}"; return 0 ;;
    0) ;;
    *) failc "teardown: could not tell whether ${kind} ${id} ($(head -1 <<<"$names")) is still on the server, so it is not deleted"; return 0 ;;
  esac
  if ! grep -qxF -- "$LOOK_NAME" <<<"$names" || ! ledger_owned "$kind" "$LOOK_NAME"; then
    failc "teardown: REFUSED to delete ${kind} ${id}: it is named '${LOOK_NAME}' now, which is not a name this run recorded for it"
    return 0
  fi
  if [[ "$kind" == status_page ]] && ! ledger_claims_ours "$id"; then
    return 0
  fi
  if [[ "$kind" == folder ]] && grep -qxF -- "$id" "${work}/keep-folders" 2>/dev/null; then
    echo "kept folder ${LOOK_NAME}: an SLO of this run could not be deleted from it" >&2
    return 0
  fi
  case "$kind" in
    composite | alert | slo | synthetic) where="${LOOK_EXTRA:-$extra}" ;;
    *) where="$extra" ;;
  esac
  if [[ -n "$where" ]] && ! ledger_segment "$where"; then
    failc "teardown: REFUSED to delete ${kind} ${id}: its folder ID is not a plain identifier"
    return 0
  fi
  if [[ "$kind" == downtime && ("$LOOK_EXTRA" == active || "$LOOK_EXTRA" == scheduled) ]]; then
    call POST "/api/v2/${org}/downtimes/${id}/cancel"
  fi
  call DELETE "$(ledger_path "$kind" "$id" "$where")"
  if [[ "$CODE" == 2* || "$CODE" == 404 ]]; then
    echo "deleted ${kind} ${LOOK_NAME} (${CODE})"
    # A stream is deleted asynchronously, so teardown excuses it in the closing snapshot, and only it.
    if [[ "$kind" == stream ]]; then printf 'streams_%s\t%s\n' "$where" "$id" >> "${work}/deleted-streams"; fi
  else
    failc "teardown: delete ${kind} ${LOOK_NAME} answered ${CODE}"
    [[ "$kind" != slo ]] || echo "$where" >> "${work}/keep-folders"
  fi
}

# ledger_claims_ours PAGE: whether every live domain claim on the run's page PAGE is one the ledger recorded, since
# deleting a page releases its claims; a claim list that cannot be read keeps the page.
ledger_claims_ours() {
  local page="$1" ids claim
  [[ "${build_type:-}" != opensource ]] || return 0
  call GET "/api/${org}/status_pages/${page}/domains"
  if [[ "$CODE" == 400 ]] && domains_switched_off "$BODY"; then
    return 0
  fi
  if [[ "$CODE" != 2* ]] || ! ids="$(jq -r -s 'if length != 1 or (.[0] | type) != "array" then error("not one claim list") else .[0][] end
    | select(.released_at == null) | .id | tostring' <<<"$BODY" 2>/dev/null)"; then
    failc "teardown: kept status page ${page}: its domain claims could not be read, and deleting it would release them"
    return 1
  fi
  while IFS= read -r claim; do
    [[ -n "$claim" ]] || continue
    if ! awk -F'\t' -v id="$claim" -v p="$page" '$1 "" == "status_page_domain" && $2 "" == id "" && $5 "" == p "" { found = 1 } END { exit !found }' "${work}/ledger"; then
      failc "teardown: kept status page ${page}: it holds domain claim ${claim}, which this run did not make, and deleting the page would release it"
      return 1
    fi
  done <<<"$ids"
}

# ledger_sweep deletes every object in the ledger that is still on the server, in ledger_order; a missing, unreadable or
# malformed ledger deletes nothing and is a failure.
ledger_sweep() {
  local kind id names extras extra
  if [[ ! -f "${work}/ledger" || ! -r "${work}/ledger" ]]; then
    failc "teardown: the run's ledger is missing or unreadable, so nothing is deleted; leftovers are reported below"
    return 0
  fi
  if ! awk -F'\t' -v o="$org" 'NF != 5 || $2 == "" || $3 "" != o "" { bad = 1 } END { exit bad }' "${work}/ledger"; then
    failc "teardown: the run's ledger is malformed, so nothing is deleted; leftovers are reported below"
    return 0
  fi
  : > "${work}/keep-folders"
  : > "${work}/deleted-streams"
  # Associations of the run's own patterns on its own stream are removed first, so those patterns can be deleted; an
  # association of any other pattern is left as it is.
  if [[ "${feat_patterns:-}" == on ]] && grep -q $'^pattern\t' "${work}/ledger" && grep -q $'^stream\t'"${P}_redact"$'\t' "${work}/ledger"; then
    awk -F'\t' '$1 "" == "pattern" { print $2 }' "${work}/ledger" | jq -R . | jq -s -c . > "${work}/our-patterns"
    if get "/api/${org}/streams/${P}_redact/schema?type=logs" >/dev/null 2>&1 &&
      jq -c --slurpfile ours "${work}/our-patterns" 'if (.pattern_associations // [] | type) != "array" then error("no association list")
        else [.pattern_associations // [] | .[] | select((.pattern_id | type) == "string" and (.pattern_id as $p | $ours[0] | index($p)))] end' \
        <<<"$BODY" > "${work}/assoc" 2>/dev/null; then
      [[ "$(cat "${work}/assoc")" == "[]" ]] ||
        guarded_put "${P}_redact" "/api/${org}/streams/${P}_redact/settings?type=logs" "{\"pattern_associations\":{\"add\":[],\"remove\":$(cat "${work}/assoc")}}" || true
    else
      failc "teardown: the pattern associations of ${P}_redact could not be read, so none is removed"
    fi
  fi
  for kind in $ledger_order; do
    # One delete per recorded object, whatever names and extras it was recorded under; IDs are compared as strings.
    awk -F'\t' -v k="$kind" '$1 "" == k "" { print $2 }' "${work}/ledger" | awk '!seen[$0]++' > "${work}/ledger-ids"
    while IFS= read -r id; do
      names="$(awk -F'\t' -v k="$kind" -v id="$id" '$1 "" == k "" && $2 "" == id "" { print $4 }' "${work}/ledger")"
      extras="$(awk -F'\t' -v k="$kind" -v id="$id" '$1 "" == k "" && $2 "" == id "" { print $5 }' "${work}/ledger" | awk '!seen[$0]++')"
      while IFS= read -r extra; do
        ledger_delete "$kind" "$id" "$extra" "$names"
      done <<<"$extras"
    done < "${work}/ledger-ids"
  done
  return 0
}
