package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var (
	promRuleManagedAlerts = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "o2_operator_promrule_alerts",
		Help: "OpenObserve alerts managed by a PrometheusRuleBinding.",
	}, []string{"namespace", "binding"})

	promRuleFailures = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "o2_operator_promrule_rule_failures",
		Help: "Alerting rules a PrometheusRuleBinding could not apply in its last sync.",
	}, []string{"namespace", "binding"})

	promRuleReady = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "o2_operator_promrule_ready",
		Help: "1 when a PrometheusRuleBinding's last sync applied every rule, else 0.",
	}, []string{"namespace", "binding"})

	promRuleSyncs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "o2_operator_promrule_sync_total",
		Help: "PrometheusRuleBinding syncs by result.",
	}, []string{"namespace", "binding", "result"})
)

func init() {
	metrics.Registry.MustRegister(promRuleManagedAlerts, promRuleFailures, promRuleReady, promRuleSyncs)
}

func recordBindingMetrics(b *o2operator.PrometheusRuleBinding, s *bindingSync, reconcileErr error) {
	ready := meta.IsStatusConditionTrue(b.Status.Conditions, "Ready")
	result := "success"
	switch {
	case reconcileErr != nil:
		result = "error"
	case !ready && (s == nil || len(s.failures) == 0):
		result = "not_ready"
	case len(s.failures) > 0:
		result = "partial"
	}
	promRuleSyncs.WithLabelValues(b.Namespace, b.Name, result).Inc()
	readyValue := 0.0
	if ready {
		readyValue = 1
	}
	promRuleReady.WithLabelValues(b.Namespace, b.Name).Set(readyValue)
	if s == nil {
		return
	}
	promRuleManagedAlerts.WithLabelValues(b.Namespace, b.Name).Set(float64(s.managed))
	promRuleFailures.WithLabelValues(b.Namespace, b.Name).Set(float64(len(s.failures)))
}

func forgetBindingMetrics(b *o2operator.PrometheusRuleBinding) {
	promRuleManagedAlerts.DeleteLabelValues(b.Namespace, b.Name)
	promRuleFailures.DeleteLabelValues(b.Namespace, b.Name)
	promRuleReady.DeleteLabelValues(b.Namespace, b.Name)
	for _, result := range []string{"success", "partial", "error", "not_ready"} {
		promRuleSyncs.DeleteLabelValues(b.Namespace, b.Name, result)
	}
}
