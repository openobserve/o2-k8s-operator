#!/usr/bin/env bash
# Checks that the Helm chart (github.com/openobserve/openobserve-helm-chart, charts/o2-k8s-operator) installs the
# operator the way manifests/ does: same RBAC rules, same webhooks, and every ConfigMap setting.
# Needs helm and mikefarah yq v4.
# Usage: scripts/chart-parity.sh [CHART_DIR]   (default ../openobserve-helm-chart/charts/o2-k8s-operator, or $CHART_DIR)
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
chart="${1:-${CHART_DIR:-${root}/../openobserve-helm-chart/charts/o2-k8s-operator}}"
if [[ ! -f "${chart}/Chart.yaml" ]]; then
  echo "chart-parity: no chart at ${chart}; clone github.com/openobserve/openobserve-helm-chart next to this repository or pass CHART_DIR" >&2
  exit 2
fi
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

helm template parity "$chart" --namespace parity > "${work}/chart.yaml"
m="${root}/manifests"
failures=0

# compare NAME MANIFEST_EXPR CHART_EXPR: normalised JSON of both sides must be equal.
compare() {
  local name="$1"
  yq ea -o=json -P "$2" "$3" > "${work}/want.json"
  yq ea -o=json -P "$4" "${work}/chart.yaml" > "${work}/got.json"
  if [[ ! -s "${work}/want.json" || ! -s "${work}/got.json" ]]; then
    echo "  FAIL ${name}: not found in $([[ -s "${work}/want.json" ]] && echo "the chart" || echo "manifests/")" >&2
    failures=$((failures + 1))
    return
  fi
  if diff -u --label "manifests ($name)" --label "chart ($name)" "${work}/want.json" "${work}/got.json"; then
    echo "  ok   ${name}"
  else
    echo "  FAIL ${name}" >&2
    failures=$((failures + 1))
  fi
}

rules='select(.kind == "%s" and .metadata.name == "%s") | .rules'
compare "main ClusterRole rules" "$(printf "$rules" ClusterRole openobserve-operator)" "${m}/02-rbac.yaml" \
  "$(printf "$rules" ClusterRole parity-o2-k8s-operator)"
compare "secrets ClusterRole rules" "$(printf "$rules" ClusterRole openobserve-operator-secrets)" "${m}/02-rbac.yaml" \
  "$(printf "$rules" ClusterRole parity-o2-k8s-operator-secrets)"
compare "secrets-write ClusterRole rules" "$(printf "$rules" ClusterRole openobserve-operator-secrets-write)" "${m}/02-rbac.yaml" \
  "$(printf "$rules" ClusterRole parity-o2-k8s-operator-secrets-write)"
# Secret writes are opt-in on both sides: nothing binds the role in a default render.
bound='[select((.kind == "ClusterRoleBinding" or .kind == "RoleBinding") and (.roleRef.name | test("secrets-write$")))] | length'
if [[ "$(yq ea "$bound" "${m}/02-rbac.yaml")" == 0 && "$(yq ea "$bound" "${work}/chart.yaml")" == 0 ]]; then
  echo "  ok   secrets-write unbound by default"
else
  echo "  FAIL secrets-write is bound in a default render" >&2
  failures=$((failures + 1))
fi
compare "leader-election Role rules" "$(printf "$rules" Role openobserve-operator-leader-election)" "${m}/02-rbac.yaml" \
  "$(printf "$rules" Role parity-o2-k8s-operator-leader-election)"

# Service name, namespace and caBundle differ by design; everything the API server enforces must not.
hooks='select(.kind == "ValidatingWebhookConfiguration") | [.webhooks[] | {"name": .name, "path": .clientConfig.service.path, "rules": .rules, "failurePolicy": .failurePolicy, "sideEffects": .sideEffects, "timeoutSeconds": .timeoutSeconds, "admissionReviewVersions": .admissionReviewVersions}] | sort_by(.name)'
compare "webhook names, paths and rules" "$hooks" "${m}/04-webhook.yaml" "$hooks"

# Comments in the manifests ConfigMap mark optional keys; every key there must be a chart setting.
keys='select(.kind == "ConfigMap") | .data | keys | sort'
yq ea -o=json -I0 "$keys" "${m}/02-configmap.yaml" > "${work}/want-keys.json"
yq ea -o=json -I0 "$keys" "${work}/chart.yaml" > "${work}/got-keys.json"
missing=$(yq -p=json -o=json -I0 "load(\"${work}/want-keys.json\") - ." "${work}/got-keys.json")
if [[ "$missing" == "[]" ]]; then
  echo "  ok   ConfigMap settings"
else
  echo "  FAIL ConfigMap settings: the chart has no ${missing}" >&2
  failures=$((failures + 1))
fi

if ((failures)); then
  cat >&2 <<EOF

chart-parity: the Helm chart at ${chart} no longer matches manifests/.
Update charts/o2-k8s-operator in github.com/openobserve/openobserve-helm-chart (templates, values.yaml,
values.schema.json and tests/) in a pull request there, then rerun this check against that branch:
  CHART_DIR=<helm-chart-checkout>/charts/o2-k8s-operator scripts/chart-parity.sh
EOF
  exit 1
fi
echo "chart-parity: the chart matches manifests/"
