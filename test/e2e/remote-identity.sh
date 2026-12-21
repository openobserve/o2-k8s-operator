# Sourced by remote.sh: the identity kinds on a shared server, where the operator runs with them off (the default).
# Nothing here writes to the server: the webhook must refuse both kinds before anything is sent, and the token and
# account lists are read once, reduced in jq to a boolean, so no token value is ever printed.

off_msg="is an org-wide kind and is off in this operator"
for kind in IngestionToken OpenObserveServiceAccount; do
  if [[ "$kind" == IngestionToken ]]; then
    doc="apiVersion: openobserve.ai/v1alpha1
kind: IngestionToken
metadata: {name: ${K}-ingest}
spec: {configRef: {name: ${K}-config}, name: ${P}_ingest, enabled: false}"
  else
    doc="apiVersion: openobserve.ai/v1alpha1
kind: OpenObserveServiceAccount
metadata: {name: ${K}-sa}
spec: {configRef: {name: ${K}-config}, email: ${K}-sa@example.com}"
  fi
  # A webhook that cannot be reached is a test-cluster hiccup, not the refusal being tested; retry before judging.
  for _ in 1 2 3 4 5; do
    out=$(kubectl -n "$ns" apply -f - 2>&1 <<<"$doc") && applied=1 || applied=0
    [[ "$applied" == 0 && "$out" == *"failed calling webhook"* ]] || break
    sleep 5
  done
  if [[ "$applied" == 1 ]]; then
    failc "identity: ${kind} was accepted while the kind is off"
    kubectl -n "$ns" delete -f - --wait=false >/dev/null 2>&1 <<<"$doc" || true
  elif [[ "$out" == *"${kind} ${off_msg}"* ]]; then
    pass "identity: ${kind} refused by the webhook while off"
  else
    failc "identity: ${kind} refused, but not as a disabled kind: ${out:0:300}"
  fi
done

# list_has_run PATH JQ: true or false for whether the list holds an object of this run; never prints the body.
list_has_run() {
  call GET "$1"
  local verdict
  if [[ "$CODE" == 2* ]]; then
    verdict=$(jq -r --arg p "$P" --arg k "$K" "$2" <<<"$BODY" 2>/dev/null || echo unreadable)
  else
    verdict="HTTP ${CODE}"
  fi
  BODY=""
  echo "$verdict"
}
got=$(list_has_run "/api/${org}/ingestion-tokens" '[.data[]? | select(.name | startswith($p))] | length > 0')
case "$got" in
  false) pass "identity: no ingestion token of this run exists (read-only list)" ;;
  true) failc "identity: an ingestion token named ${P}* exists" ;;
  *) results+=("SKIP  identity: ingestion token list not readable by this account (${got})") ;;
esac
got=$(list_has_run "/api/${org}/service_accounts" '[.data[]? | select((.email // "") | ascii_downcase | startswith($k))] | length > 0')
case "$got" in
  false) pass "identity: no service account of this run exists (read-only list)" ;;
  true) failc "identity: a service account named ${K}* exists" ;;
  *) results+=("SKIP  identity: service account list not readable by this account (${got})") ;;
esac
