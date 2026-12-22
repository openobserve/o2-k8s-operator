# Sourced by remote.sh, and by remote-cleanup-test.sh with a mock call and get: the read-only inventory of the server, used
# to check for collisions before the run and to report differences and leftovers after it, never to choose a delete.

# snapshot FILE: every object name per type, as "type<TAB>name" lines, sorted; fails if any listing failed, or did not
# parse as the list it should be.
snapshot() {
  local out="$1" t fid fname err=0
  : > "$out"
  sget() { get "$1" || { err=1; return 1; }; }
  sget "/api/v2/${org}/alerts" && { inv_jq '.list[] | "alerts\t\(.name)"' >> "$out" || err=1; }
  sget "/api/v2/${org}/folders/alerts" && { inv_jq '.list[] | "folders_alerts\t\(.name)"' >> "$out" || err=1; }
  sget "/api/v2/${org}/folders/dashboards" && { inv_jq '.list[] | "folders_dashboards\t\(.name)"' >> "$out" || err=1; }
  inv_jq '.list[] | "\(.folderId)\t\(.name)"' > "${work}/dash-folders" || { err=1; : > "${work}/dash-folders"; }
  while IFS=$'\t' read -r fid fname; do
    sget "/api/${org}/dashboards?folder=${fid}" && { inv_jq '.dashboards[] | "dashboards\t\(.title // .v8.title // .v7.title)\t\($f)"' --arg f "$fname" >> "$out" || err=1; }
  done < "${work}/dash-folders"
  sget "/api/${org}/functions" && { inv_jq '.list[] | "functions\t\(.name)"' >> "$out" || err=1; }
  sget "/api/${org}/alerts/templates" && { inv_jq '.[] | "templates\t\(.name)"' >> "$out" || err=1; }
  sget "/api/${org}/alerts/destinations" && { inv_jq '.[] | "destinations_alert\t\(.name)"' >> "$out" || err=1; }
  sget "/api/${org}/alerts/destinations?module=pipeline" && { inv_jq '.[] | "destinations_pipeline\t\(.name)"' >> "$out" || err=1; }
  sget "/api/${org}/pipelines" && { inv_jq '.list[] | "pipelines\t\(.name)"' >> "$out" || err=1; }
  # file_list holds the server's per-stream bookkeeping; a run's streams leave one entry each.
  # A short list would hide a stream of this prefix, and the run would then write into it as if it had made it.
  for t in logs metrics traces metadata file_list; do
    sget "/api/${org}/streams?type=${t}" && { inv_jq 'if (.list | type) != "array" or ((.total // (.list | length)) != (.list | length))
      or any(.list[]; (.name | type) != "string" or .name == "") then error("not a complete stream list")
      else .list[] | "streams_\($t)\t\(.name)" end' --arg t "$t" >> "$out" || err=1; }
  done
  sget "/api/${org}/savedviews" && { inv_jq '.views[] | "savedviews\t\(.view_name)"' >> "$out" || err=1; }
  sget "/api/${org}/slos" && { inv_jq '.list[] | "slos\t\(.name)"' >> "$out" || err=1; }
  # Synthetics may be switched off (their routes then answer 404); the folders API serves the type either way.
  sget "/api/v2/${org}/folders/synthetics" && { inv_jq '.list[] | "folders_synthetics\t\(.name)"' >> "$out" || err=1; }
  # Incident integrations are not listed: the list makes the server create the organization's default integration.
  [[ "${feat_anomaly:-}" == on ]] && sget "/api/${org}/anomaly_detection" && { inv_jq '.[] | "anomalies\t\(.name)"' >> "$out" || err=1; }
  if [[ "${feat_downtimes:-}" == on ]]; then
    sget "/api/v2/${org}/downtimes" && { inv_jq '.items[] | "downtimes\t\(.name)"' >> "$out" || err=1; }
    sget "/api/v2/${org}/folders/downtimes" && { inv_jq '.list[] | "folders_downtimes\t\(.name)"' >> "$out" || err=1; }
  fi
  [[ "${feat_patterns:-}" == on ]] && sget "/api/${org}/re_patterns" && { inv_jq '.patterns[] | "regex_patterns\t\(.name)"' >> "$out" || err=1; }
  if [[ "${feat_oncall:-}" == on ]]; then
    sget "/api/${org}/oncall/teams" && { inv_jq '.[] | "oncall_teams\t\(.name)"' >> "$out" || err=1; }
    # A rule has no name; its sorted dimension values stand in for one, and this run's rule claims service=<P>_svc.
    sget "/api/${org}/oncall/ownership" && { inv_jq '.[] | "ownership_rules\t\(.dimensions | [.[]] | sort | join(","))"' >> "$out" || err=1; }
  fi
  synthetic_list "${work}/syn" || err=1
  awk -F'\t' '{ print "synthetics\t" $1 }' "${work}/syn" >> "$out"
  if [[ "${feat_status_pages:-}" == on ]]; then
    status_page_snapshot "$out" || err=1
  fi
  LC_ALL=C sort -o "$out" "$out"
  return "$err"
}

# inv_jq PROG [ARGS...] runs jq -r PROG over BODY, which must be exactly one JSON document.
inv_jq() {
  local prog="$1"
  shift
  jq -r -s "$@" "if length != 1 then error(\"not one JSON document\") else .[0] end | ${prog}" <<<"$BODY"
}

# synthetic_list FILE: every synthetic check as "name<TAB>id<TAB>folder" lines, page by page; nothing when synthetics are
# off, and then syn_listed stays 0. A page that repeats a check already listed, or more than 200 pages, fails: a server
# that ignores the page number would otherwise be read forever.
syn_listed=0
synthetic_list() {
  local page=0 n
  syn_listed=0
  : > "$1"
  while :; do
    call GET "/api/${org}/synthetics?page=${page}&page_size=500"
    [[ "$CODE" == 404 && "$BODY" != *'"code"'* ]] && return 0
    [[ "$CODE" == 2* ]] || { echo "GET synthetics page ${page} answered ${CODE}" >&2; return 1; }
    inv_jq 'if (.checks | type) != "array" then error("no checks array") else .checks[] | "\(.name)\t\(.id)\t\(.folder_id)" end' > "${1}.page" || return 1
    if [[ -s "$1" ]] && cut -f2 "${1}.page" | grep -qxFf <(cut -f2 "$1"); then
      echo "GET synthetics page ${page} repeats a check of an earlier page" >&2
      return 1
    fi
    cat "${1}.page" >> "$1"
    rm -f "${1}.page"
    n=$(inv_jq '.checks | length') || return 1
    ((n < 500)) && { syn_listed=1; return 0; }
    page=$((page + 1))
    ((page < 200)) || { echo "GET synthetics: more than 200 pages" >&2; return 1; }
  done
}

# not_ours FILE: the snapshot lines of objects this run did not create.
# The server names a traces stream's time index trace_time_index_<stream>, so that metadata stream is the run's too.
not_ours() { awk -F'\t' -v p="$P" 'index($2, p) != 1 && index($2, "trace_time_index_" p) != 1' "$1"; }
ours() { awk -F'\t' -v p="$P" 'index($2, p) == 1 || index($2, "trace_time_index_" p) == 1' "$1"; }
counts() { cut -f1 "$1" | sort | uniq -c | awk '{printf "%s=%s ", $2, $1}'; }

# preflight_snapshot OUT takes the preflight inventory and writes OUT only when it is complete and holds nothing of this
# run; it returns 1 for an incomplete inventory and 2 for a collision. Teardown deletes only from the run's ledger.
preflight_snapshot() {
  local out="$1" partial="${1}.partial"
  rm -f "$out" "$partial" "${partial}.ours"
  if ! snapshot "$partial"; then
    rm -f "$partial"
    echo "preflight: the inventory could not be taken in full" >&2
    return 1
  fi
  # The matches are written out in full first: a reader that stops early would break the pipe and hide a collision.
  if ! ours "$partial" > "${partial}.ours"; then
    rm -f "$partial" "${partial}.ours"
    echo "preflight: the inventory could not be checked for this run's prefix" >&2
    return 1
  fi
  if [[ -s "${partial}.ours" ]]; then
    sed 's/^/  collision: /' "${partial}.ours" >&2
    rm -f "$partial" "${partial}.ours"
    return 2
  fi
  rm -f "${partial}.ours"
  mv "$partial" "$out"
}
