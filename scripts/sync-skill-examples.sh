#!/usr/bin/env bash
# Copies examples/ files into skills/openobserve-k8s-operator/examples/, in apply order, so the skill ships the
# same manifests the e2e suite applies against a live OpenObserve (all but configs/ and prometheusrules/), and the
# generated condition reasons table into its references/.
# Usage: scripts/sync-skill-examples.sh
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
dst="${root}/skills/openobserve-k8s-operator/examples"

# source under examples/  ->  destination under the skill's examples/
files=(
  "configs/service-account-example.yaml          complete-stack/01-config.yaml"
  "folders/alerts-folder.yaml                    complete-stack/01-folder.yaml"
  "alerttemplates/http-alert-template.yaml       complete-stack/02-alert-template.yaml"
  "destinations/http-alert-destination.yaml      complete-stack/03-alert-destination.yaml"
  "destinations/pipeline-openobserve-destination.yaml complete-stack/03-pipeline-destination.yaml"
  "functions/basic-function.yaml                 complete-stack/04-function.yaml"
  "alerts/scheduled-sql-logs-alert.yaml          complete-stack/05-alert-sql.yaml"
  "alerts/scheduled-promql-alert.yaml            complete-stack/05-alert-promql.yaml"
  "alerts/real-time-logs-alert.yaml              complete-stack/05-alert-realtime.yaml"
  "alerts/scheduled-sql-alert-notification-settings.yaml complete-stack/05-alert-notification-settings.yaml"
  "alerts/scheduled-promql-rule-mode-alert.yaml  complete-stack/05-alert-promql-rule-mode.yaml"
  "pipelines/real-time-pipeline2.yaml            complete-stack/06-pipeline-realtime.yaml"
  "pipelines/sql-query-pipeline1.yaml            complete-stack/06-pipeline-scheduled-sql.yaml"
  "dashboards/dashboardWithVariables.yaml        complete-stack/07-dashboard.yaml"
  "streams/managed-logs-stream.yaml              complete-stack/08-stream.yaml"
  "savedviews/error-logs-view.yaml               complete-stack/09-saved-view.yaml"
  "compositealerts/errors-and-latency.yaml       complete-stack/10-composite-alert.yaml"
  "slos/checkout-availability.yaml               complete-stack/11-slo-and-slo-alert.yaml"
  "synthetics/http-check.yaml                    complete-stack/12-synthetic.yaml"
  "statuspages/draft-page.yaml                   complete-stack/13-status-page.yaml"
  "orgsettings/org-settings.yaml                 org-kinds/01-org-settings.yaml"
  "alertcalibration/alert-calibration.yaml       org-kinds/02-alert-calibration.yaml"
  "fleetsettings/fleet-settings.yaml             org-kinds/03-fleet-settings.yaml"
  "oncallrouting/oncall-routing.yaml             org-kinds/04-oncall-routing.yaml"
  "fleet/fleet-config.yaml                       org-kinds/05-fleet-config.yaml"
  "fleet/fleet.yaml                              org-kinds/06-fleet.yaml"
  "fleet/fleet-token.yaml                        org-kinds/07-fleet-token.yaml"
  "anomalyalerts/request-volume.yaml             enterprise/01-anomaly-alert.yaml"
  "downtimes/weekly-maintenance.yaml             enterprise/02-downtime.yaml"
  "regexpatterns/redact-card-numbers.yaml        enterprise/03-regex-pattern-and-association.yaml"
  "oncallteams/platform-team.yaml                enterprise/04-oncall-team-and-ownership-rule.yaml"
  "incidentintegrations/grafana.yaml             enterprise/05-incident-integration.yaml"
  "statuspagedomains/custom-domain.yaml          enterprise/06-status-page-domain.yaml"
  "ingestiontokens/otel-collector.yaml          identity/01-ingestion-token.yaml"
  "serviceaccounts/ci-bot.yaml                  identity/02-service-account.yaml"
  "roles/stream-readers.yaml                    identity/03-role.yaml"
  "groups/sre.yaml                              identity/04-group.yaml"
  "functions/function-test-failure-example.yaml  rejected/function-test-failure.yaml"
  "prometheusrules/prometheusrule-example.yaml   prometheus-rules/prometheusrule.yaml"
  "prometheusrules/prometheusrule-binding.yaml   prometheus-rules/binding.yaml"
)

rm -rf "${dst:?}/complete-stack" "${dst}/rejected" "${dst}/prometheus-rules" "${dst}/enterprise" "${dst}/org-kinds" "${dst}/identity"
for entry in "${files[@]}"; do
  read -r src out <<<"$entry"
  mkdir -p "$(dirname "${dst}/${out}")"
  cp "${root}/examples/${src}" "${dst}/${out}"
done

# The reasons table is generated from api/v1 by crddocs; the skill ships the same page.
cp "${root}/docs/guides/condition-reasons.md" "${root}/skills/openobserve-k8s-operator/references/condition-reasons.md"
