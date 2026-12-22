#!/usr/bin/env bash
# Checks every operator resource against the OpenObserve API.
# Usage: checks.sh [--deleted] PORT USER PASSWORD NAMESPACE
#   default:    each resource's name exists on the server
#   --deleted:  none of the names seen before deletion remain (reads the list saved by the default mode)
set -euo pipefail

mode=present
if [[ "${1:-}" == "--deleted" ]]; then mode=deleted; shift; fi
port="$1" user="$2" pass="$3" ns="$4"
state="${TMPDIR:-/tmp}/o2-e2e-names-${port}.txt"

api() { curl -sS -u "${user}:${pass}" "http://127.0.0.1:${port}$1"; }
server_names() { api "$1" | jq -r '.. | objects | (.name? // .title? // .view_name?) // empty | strings'; }

kinds="alerttemplates destinations functions alerts pipelines dashboards folders.openobserve.ai streams.openobserve.ai savedviews.openobserve.ai compositealerts.openobserve.ai slos.openobserve.ai synthetics.openobserve.ai statuspages.openobserve.ai"
endpoints() {
  case "$1" in
    alerttemplates) echo "/api/default/alerts/templates" ;;
    destinations) echo "/api/default/alerts/destinations /api/default/alerts/destinations?module=pipeline" ;;
    functions) echo "/api/default/functions" ;;
    alerts) echo "/api/v2/default/alerts" ;;
    pipelines) echo "/api/default/pipelines" ;;
    dashboards) echo "/api/default/dashboards" ;;
    folders.openobserve.ai) echo "/api/v2/default/folders/alerts /api/v2/default/folders/dashboards" ;;
    streams.openobserve.ai) echo "/api/default/streams?type=logs /api/default/streams?type=metrics /api/default/streams?type=traces" ;;
    savedviews.openobserve.ai) echo "/api/default/savedviews" ;;
    compositealerts.openobserve.ai) echo "/api/v2/default/alerts" ;;
    slos.openobserve.ai) echo "/api/default/slos" ;;
    synthetics.openobserve.ai) echo "/api/default/synthetics?page_size=1000" ;;
    statuspages.openobserve.ai) echo "/api/default/status_pages" ;;
  esac
}

rc=0
if [[ "$mode" == present ]]; then
  : > "$state"
  for kind in $kinds; do
    field=.spec.name
    [[ "$kind" == dashboards ]] && field=.spec.title
    have=$(for ep in $(endpoints "$kind"); do server_names "$ep"; done | sort -u)
    while read -r want; do
      [[ -z "$want" ]] && continue
      # Streams are deleted asynchronously, or kept by deletionPolicy Retain; settings.sh checks their deletion.
      [[ "$kind" == streams.openobserve.ai ]] || echo "${kind} ${want}" >> "$state"
      if grep -qxF "$want" <<<"$have"; then
        echo "ok      ${kind}/${want}"
      else
        echo "MISSING ${kind}/${want}"; rc=1
      fi
    done < <(kubectl -n "$ns" get "$kind" -o jsonpath="{range .items[*]}{${field}}{\"\n\"}{end}")
  done
else
  for kind in $kinds; do
    have=$(for ep in $(endpoints "$kind"); do server_names "$ep"; done | sort -u)
    while read -r k name; do
      [[ "$k" == "$kind" ]] || continue
      if grep -qxF "$name" <<<"$have"; then
        echo "LEFT    ${kind}/${name}"; rc=1
      fi
    done < "$state"
  done
fi
exit "$rc"
