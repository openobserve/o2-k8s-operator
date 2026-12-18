#!/usr/bin/env bash
# Renders charts/o2-k8s-operator across a matrix of values, validates every object against the
# Kubernetes schemas with kubeconform, and asserts the chart's invariants with yq.
# Needs helm, mikefarah yq v4 and kubeconform (KUBECONFORM overrides the binary).
# Usage: scripts/chart-test.sh
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
chart="${root}/charts/o2-k8s-operator"
kubeconform="${KUBECONFORM:-kubeconform}"
for tool in helm yq "$kubeconform"; do
  command -v "$tool" >/dev/null 2>&1 || { echo "chart-test: $tool is required but not on PATH" >&2; exit 2; }
done
k8s_versions=(1.28.0 1.33.0)
work="$(mktemp -d)"
kc_cache="${work}/kubeconform"
mkdir -p "$kc_cache"
trap 'rm -rf "$work"' EXIT

failures=0
pass() { printf '  ok   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; failures=$((failures + 1)); }
check() {
  local desc="$1" out; shift
  if out="$("$@" 2>&1)"; then pass "$desc"; else fail "$desc"; printf '%s\n' "$out" | tail -5 | sed 's/^/       /' >&2; fi
}
# q FILE EXPR evaluates a yq expression across every document of FILE.
q() { yq ea "$2" "$1"; }
eq() { [[ "$1" == "$2" ]] || { echo "got [$1] want [$2]" >&2; return 1; }; }

cluster_kinds='["CustomResourceDefinition","ClusterRole","ClusterRoleBinding","ValidatingWebhookConfiguration"]'

render() {
  local name="$1" ns="$2"; shift 2
  local out="${work}/${name}.yaml"
  helm template "rel" "$chart" --namespace "$ns" "$@" > "$out"
  echo "$out"
}

validate() {
  local file="$1" v
  for v in "${k8s_versions[@]}"; do
    # The published Kubernetes schemas have no CustomResourceDefinition; the e2e suite applies the CRDs for real.
    "$kubeconform" -strict -summary -cache "$kc_cache" -skip CustomResourceDefinition -kubernetes-version "$v" \
      -schema-location default \
      -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
      "$file"
  done
}

# Assertions every rendering must satisfy.
common() {
  local f="$1" ns="$2"
  check "kubeconform (${k8s_versions[*]})" validate "$f"
  check "every namespaced object is in ${ns}" eq \
    "$(q "$f" "[select(.kind as \$k | ${cluster_kinds} | contains([\$k]) | not) | select(.metadata.namespace != \"${ns}\")] | length")" 0
  check "no hardcoded o2operator namespace" eq "$(grep -c 'o2operator' "$f" || true)" 0
  check "main ClusterRole has no secrets rule" eq \
    "$(q "$f" '[select(.kind == "ClusterRole" and (.metadata.name | test("-secrets$") | not)) | .rules[] | select(.resources[] == "secrets")] | length')" 0
  check "ServiceAccount subjects are in ${ns}" eq \
    "$(q "$f" "[select(.kind == \"ClusterRoleBinding\" or .kind == \"RoleBinding\") | .subjects[] | select(.namespace != \"${ns}\")] | length")" 0
  check "ConfigMap checksum on the pod template" eq \
    "$(q "$f" 'select(.kind == "Deployment") | .spec.template.metadata.annotations["checksum/config"] | test("^[a-f0-9]{64}$")')" true
}

# Rules of a role, normalised so comments and key order do not matter.
rules() { yq ea -o=json -I0 "select(.kind == \"$2\" and .metadata.name == \"$3\") | .rules" "$1"; }

echo "==> helm lint --strict"
check "helm lint --strict" helm lint --strict "$chart"
check "helm lint --strict (certManager, webhook off)" helm lint --strict "$chart" \
  --set webhook.certManager.enabled=true --set webhook.enabled=false

echo "==> values schema rejects bad input"
check "unknown top-level key" bash -c "! helm template rel '$chart' --set notAValue=1"
check "allowedEndpoints must be a list" bash -c "! helm template rel '$chart' --set config.allowedEndpoints=https://a.example.com"
check "image.pullPolicy enum" bash -c "! helm template rel '$chart' --set image.pullPolicy=Sometimes"

echo "==> defaults"
f="$(render defaults o2-system)"
common "$f" o2-system
check "8 CRDs" eq "$(q "$f" '[select(.kind == "CustomResourceDefinition")] | length')" 8
check "CRDs annotated resource-policy: keep" eq \
  "$(q "$f" '[select(.kind == "CustomResourceDefinition") | select(.metadata.annotations["helm.sh/resource-policy"] == "keep")] | length')" 8
check "image defaults to appVersion" eq \
  "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0].image')" \
  "ghcr.io/openobserve/o2-k8s-operator:$(yq '.appVersion' "${chart}/Chart.yaml")"
check "2 replicas with leader election" eq \
  "$(q "$f" 'select(.kind == "Deployment") | [.spec.replicas, (.spec.template.spec.containers[0].args[] | select(. == "--leader-elect=true"))] | join(" ")')" "2 --leader-elect=true"
check "webhooks enabled" eq "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0].args[] | select(. == "--enable-webhooks=true")')" "--enable-webhooks=true"
check "7 webhooks, Fail, 10s" eq \
  "$(q "$f" 'select(.kind == "ValidatingWebhookConfiguration") | [.webhooks[] | select(.failurePolicy == "Fail" and .timeoutSeconds == 10)] | length')" 7
svc="$(q "$f" 'select(.kind == "Service" and (.metadata.name | test("-webhook$"))) | .metadata.name')"
check "webhook clientConfig points at the webhook Service in o2-system" eq \
  "$(q "$f" "select(.kind == \"ValidatingWebhookConfiguration\") | [.webhooks[].clientConfig.service | select(.name == \"${svc}\" and .namespace == \"o2-system\")] | length")" 7
check "webhook paths match manifests/04-webhook.yaml" eq \
  "$(q "$f" 'select(.kind == "ValidatingWebhookConfiguration") | [.webhooks[] | .name + " " + .clientConfig.service.path + " " + (.rules[0].resources | join(","))] | sort | join(";")')" \
  "$(yq ea '[.webhooks[] | .name + " " + .clientConfig.service.path + " " + (.rules[0].resources | join(","))] | sort | join(";")' "${root}/manifests/04-webhook.yaml")"
ca="$(q "$f" 'select(.kind == "Secret") | .data["ca.crt"]')"
check "generated Secret holds ca.crt, tls.crt and tls.key" eq \
  "$(q "$f" 'select(.kind == "Secret") | .data | (has("ca.crt") and has("tls.crt") and has("tls.key"))')" true
check "every caBundle is the generated CA" eq \
  "$(q "$f" "select(.kind == \"ValidatingWebhookConfiguration\") | [.webhooks[] | select(.clientConfig.caBundle == \"${ca}\")] | length")" 7
check "serving certificate is signed by the CA and names the Service" bash -c "
  yq ea 'select(.kind == \"Secret\") | .data[\"ca.crt\"]' '$f' | base64 -d > '${work}/ca.pem'
  yq ea 'select(.kind == \"Secret\") | .data[\"tls.crt\"]' '$f' | base64 -d > '${work}/tls.pem'
  openssl verify -CAfile '${work}/ca.pem' '${work}/tls.pem' &&
  openssl x509 -in '${work}/tls.pem' -noout -ext subjectAltName | grep -q 'DNS:${svc}.o2-system.svc'"
check "no cert-manager objects" eq "$(q "$f" '[select(.apiVersion == "cert-manager.io/v1")] | length')" 0
check "secrets ClusterRole and binding" eq \
  "$(q "$f" '[select((.kind == "ClusterRole" or .kind == "ClusterRoleBinding") and (.metadata.name | test("-secrets$")))] | length')" 2
check "PodDisruptionBudget minAvailable 1" eq "$(q "$f" 'select(.kind == "PodDisruptionBudget") | .spec.minAvailable')" 1
check "allowlist empty by default" eq "$(q "$f" 'select(.kind == "ConfigMap") | .data.O2_ALLOWED_ENDPOINTS')" ""
check "ConfigMap sets every endpoint policy key" eq \
  "$(q "$f" 'select(.kind == "ConfigMap") | .data | (has("O2_ALLOW_ANY_ENDPOINT") and has("O2_ALLOW_INSECURE_ENDPOINTS") and has("O2_PROMRULE_CROSS_NAMESPACE_BINDINGS") and has("O2_MAX_RESPONSE_BYTES"))')" true
check "securityContext matches manifests/03-deployment.yaml" eq \
  "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0].securityContext' | yq -o=json -I0 'sort_keys(..)')" \
  "$(yq 'select(.kind == "Deployment") | .spec.template.spec.containers[0].securityContext' "${root}/manifests/03-deployment.yaml" | yq -o=json -I0 'sort_keys(..)')"
check "probe paths match manifests/03-deployment.yaml" eq \
  "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0] | [.livenessProbe.httpGet.path, .readinessProbe.httpGet.path, .startupProbe.httpGet.path, .startupProbe.failureThreshold] | join(",")')" \
  "$(yq 'select(.kind == "Deployment") | .spec.template.spec.containers[0] | [.livenessProbe.httpGet.path, .readinessProbe.httpGet.path, .startupProbe.httpGet.path, .startupProbe.failureThreshold] | join(",")' "${root}/manifests/03-deployment.yaml")"

echo "==> RBAC matches manifests/02-rbac.yaml"
m="${root}/manifests/02-rbac.yaml"
check "main ClusterRole rules" eq "$(rules "$f" ClusterRole rel-o2-k8s-operator)" "$(rules "$m" ClusterRole openobserve-operator)"
check "secrets ClusterRole rules" eq "$(rules "$f" ClusterRole rel-o2-k8s-operator-secrets)" "$(rules "$m" ClusterRole openobserve-operator-secrets)"
check "leader-election Role rules" eq "$(rules "$f" Role rel-o2-k8s-operator-leader-election)" "$(rules "$m" Role openobserve-operator-leader-election)"

echo "==> config values reach the ConfigMap and roll the pods"
g="$(render configured o2-system \
  --set 'config.allowedEndpoints={https://a.example.com,http://b.example.svc:5080}' \
  --set config.allowInsecureEndpoints=true --set 'config.promruleCrossNamespaceBindings={monitoring}' \
  --set config.maxResponseBytes=1048576 --set config.clusterName=prod --set config.extraEnv.FOO=bar)"
common "$g" o2-system
check "O2_ALLOWED_ENDPOINTS joined with commas" eq \
  "$(q "$g" 'select(.kind == "ConfigMap") | .data.O2_ALLOWED_ENDPOINTS')" "https://a.example.com,http://b.example.svc:5080"
check "insecure, cross-namespace, max bytes, cluster name, extra env" eq \
  "$(q "$g" 'select(.kind == "ConfigMap") | .data | [.O2_ALLOW_INSECURE_ENDPOINTS, .O2_PROMRULE_CROSS_NAMESPACE_BINDINGS, .O2_MAX_RESPONSE_BYTES, .CLUSTER_NAME, .FOO] | join(" ")')" \
  "true monitoring 1048576 prod bar"
check "checksum changes with the config" bash -c "[[ \"\$(yq ea 'select(.kind == \"Deployment\") | .spec.template.metadata.annotations[\"checksum/config\"]' '$f')\" != \"\$(yq ea 'select(.kind == \"Deployment\") | .spec.template.metadata.annotations[\"checksum/config\"]' '$g')\" ]]"

echo "==> webhook.certManager.enabled=true"
f="$(render certmanager o2-system --set webhook.certManager.enabled=true)"
common "$f" o2-system
check "Issuer and Certificate" eq "$(q "$f" '[select(.apiVersion == "cert-manager.io/v1") | .kind] | sort | join(",")')" "Certificate,Issuer"
check "Certificate names the webhook Service" eq \
  "$(q "$f" 'select(.kind == "Certificate") | .spec.dnsNames[0]')" "rel-o2-k8s-operator-webhook.o2-system.svc"
check "inject-ca-from annotation" eq \
  "$(q "$f" 'select(.kind == "ValidatingWebhookConfiguration") | .metadata.annotations["cert-manager.io/inject-ca-from"]')" "o2-system/rel-o2-k8s-operator-webhook-cert"
check "no generated Secret or caBundle" eq \
  "$(q "$f" '[select(.kind == "Secret")] + [select(.kind == "ValidatingWebhookConfiguration") | .webhooks[] | select(has("clientConfig") and (.clientConfig | has("caBundle")))] | length')" 0
f="$(render issuer o2-system --set webhook.certManager.enabled=true --set webhook.certManager.issuerRef.kind=ClusterIssuer --set webhook.certManager.issuerRef.name=corp-ca)"
check "issuerRef replaces the self-signed Issuer" eq \
  "$(q "$f" '[select(.kind == "Issuer")] | length'),$(q "$f" 'select(.kind == "Certificate") | .spec.issuerRef.name')" "0,corp-ca"

echo "==> webhook.enabled=false"
f="$(render nowebhook o2-system --set webhook.enabled=false)"
common "$f" o2-system
check "--enable-webhooks=false" eq "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0].args[] | select(. == "--enable-webhooks=false")')" "--enable-webhooks=false"
check "no webhook configuration, Service, Secret or cert volume" eq \
  "$(q "$f" '[select(.kind == "ValidatingWebhookConfiguration" or .kind == "Secret" or (.kind == "Service" and (.metadata.name | test("-webhook$"))))] + [select(.kind == "Deployment") | .spec.template.spec.volumes[] | select(.name == "cert")] | length')" 0

echo "==> rbac.secretsClusterWide=false"
f="$(render nosecrets o2-system --set rbac.secretsClusterWide=false)"
common "$f" o2-system
check "nothing grants secrets" eq "$(q "$f" '[select(.rules) | .rules[] | select(.resources[] == "secrets")] | length')" 0
f="$(render secretns o2-system --set rbac.secretsClusterWide=false --set 'rbac.secretNamespaces={team-a,team-b}')"
check "kubeconform" validate "$f"
check "Role and RoleBinding per listed namespace" eq \
  "$(q "$f" '[select((.kind == "Role" or .kind == "RoleBinding") and (.metadata.name | test("-secrets$"))) | .kind + "/" + .metadata.namespace] | sort | join(",")')" \
  "Role/team-a,Role/team-b,RoleBinding/team-a,RoleBinding/team-b"

echo "==> custom image, namespace and scheduling"
f="$(render custom team-observability --set fullnameOverride=openobserve-operator \
  --set image.repository=registry.example.com/openobserve-operator --set image.tag=v9.9.9 --set image.pullPolicy=Always \
  --set 'imagePullSecrets[0].name=regcred' --set replicaCount=1 --set priorityClassName=system-cluster-critical \
  --set crds.install=false --set podAnnotations.team=obs)"
common "$f" team-observability
check "custom image and pull policy" eq \
  "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0] | .image + " " + .imagePullPolicy')" "registry.example.com/openobserve-operator:v9.9.9 Always"
check "fullnameOverride keeps the manifest names" eq "$(q "$f" 'select(.kind == "Deployment") | .metadata.name')" openobserve-operator
check "imagePullSecrets, priorityClassName, pod annotation" eq \
  "$(q "$f" 'select(.kind == "Deployment") | .spec.template | [.spec.imagePullSecrets[0].name, .spec.priorityClassName, .metadata.annotations.team, .metadata.annotations["prometheus.io/scrape"]] | join(" ")')" \
  "regcred system-cluster-critical obs true"
check "crds.install=false renders no CRDs" eq "$(q "$f" '[select(.kind == "CustomResourceDefinition")] | length')" 0
check "no PDB with one replica" eq "$(q "$f" '[select(.kind == "PodDisruptionBudget")] | length')" 0
f="$(render digest o2-system --set image.digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --set crds.keep=false)"
check "digest wins over tag" eq "$(q "$f" 'select(.kind == "Deployment") | .spec.template.spec.containers[0].image')" \
  "ghcr.io/openobserve/o2-k8s-operator@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
check "crds.keep=false drops the annotation" eq \
  "$(q "$f" '[select(.kind == "CustomResourceDefinition") | select(.metadata.annotations["helm.sh/resource-policy"])] | length')" 0

echo
if ((failures)); then
  echo "chart-test: ${failures} check(s) failed" >&2
  exit 1
fi
echo "chart-test: all checks passed"
