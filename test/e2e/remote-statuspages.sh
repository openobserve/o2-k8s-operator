# Sourced by remote.sh, and by remote-statuspages-test.sh and remote-cleanup-test.sh with a mock call, get and failc.

# status_pages_probe sets feat_status_pages to on, off (a bare 404: no routes) or error; an outage returns 1, never off.
status_pages_probe() {
  local try
  for try in 1 2 3; do
    call GET "/api/${org}/status_pages"
    case "$CODE" in
      2*) feat_status_pages=on; return 0 ;;
      404) feat_status_pages="off (HTTP 404: synthetics are switched off, or the server is older than v1.1.0)"; return 0 ;;
      000 | 5*) echo "GET /api/${org}/status_pages answered ${CODE} (try ${try}), retrying" >&2 ;;
      *) break ;;
    esac
    sleep $((try * ${E2E_RETRY_SECONDS:-3}))
  done
  feat_status_pages="error (HTTP ${CODE})"
  return 1
}

# domain_verdict EDITION REASON prints pass, skip, claimed or fail for a StatusPageDomain's Ready reason.
domain_verdict() {
  case "$1/$2" in
    opensource/EnterpriseRequired) echo pass ;;
    opensource/*) echo fail ;;
    */FeatureDisabled) echo skip ;;
    */AwaitingDNS) echo claimed ;;
    *) echo fail ;;
  esac
}

# status_page_rows prints "id<TAB>name" for each page of the complete page list in BODY; anything but one JSON document, a
# missing array, a page without an id or name, or a total larger than the array fails, as the operator's client does.
status_page_rows() {
  jq -r -s 'if length != 1 then error("not one JSON document") else .[0] end
    | if (.pages | type) != "array" then error("no pages array")
    elif .total != null and ((.total | type) != "number" or .total > (.pages | length)) then error("\(.pages | length) of \(.total) pages")
    else .pages[] | if (.id | type) == "string" and .id != "" and (.name | type) == "string" and .name != "" then [.id, .name] | @tsv
      else error("a page without its id or name") end end' <<<"$BODY"
}

# status_page_claims PAGE prints "status_page_domains<TAB>PAGE/hostname" for each live claim of the claim list in BODY;
# anything but one JSON array, or a claim without its id or hostname, fails.
status_page_claims() {
  jq -r -s --arg p "$1" 'if length != 1 or (.[0] | type) != "array" then error("not one claim list") else .[0][] end
    | if (.id | type) != "string" or .id == "" or (.domain | type) != "string" or .domain == "" then error("a claim without its id or hostname")
      elif .released_at == null then "status_page_domains\t\($p)/\(.domain)" else empty end' <<<"$BODY"
}

# domains_switched_off BODY reports the 400 of a server whose custom domains are off, which then holds no live claim.
domains_switched_off() {
  [[ "$1" == *"not enabled on this installation"* || "$1" == *"being set up for this region"* || "$1" == *"need an active subscription"* ]]
}

# status_page_snapshot OUT appends every status page and every live domain claim to OUT; an unreadable or incomplete list fails.
status_page_snapshot() {
  local out="$1" rows="${work}/snapshot-pages" id name
  if ! get "/api/${org}/status_pages" || ! status_page_rows > "$rows" 2>/dev/null; then
    echo "status pages: the page list could not be read in full (HTTP ${CODE})" >&2
    return 1
  fi
  awk -F'\t' '{ print "status_pages\t" $2 }' "$rows" >> "$out"
  # A claim is listed under its page, so a page of this run marks its claims as this run's too.
  [[ "${build_type:-}" != opensource ]] || return 0
  while IFS=$'\t' read -r id name; do
    # A server-supplied ID goes into a request path only when it cannot change the request target.
    if ! ledger_segment "$id"; then
      echo "status page: an ID in the page list is not a plain identifier" >&2
      return 1
    fi
    if get "/api/${org}/status_pages/${id}/domains"; then
      status_page_claims "$name" >> "$out" 2>/dev/null || { echo "status page ${id}: no complete claim list" >&2; return 1; }
    elif [[ "$CODE" != 400 ]] || ! domains_switched_off "$BODY"; then
      return 1
    fi
  done < "$rows"
}
