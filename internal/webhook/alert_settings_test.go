package webhook

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func p[T any](v T) *T { return &v }

func scheduledAlert() *v1.OpenObserveAlert {
	return &v1.OpenObserveAlert{Spec: v1.OpenObserveAlertSpec{
		Name: "a1", StreamName: "s", StreamType: "logs",
		QueryCondition:   v1.QueryCondition{Type: "sql", SQL: "SELECT count(*) AS total FROM s"},
		TriggerCondition: v1.TriggerCondition{Frequency: 5, Period: 5, Operator: ">=", Threshold: 1},
		Destinations:     []string{"d"},
	}}
}

func TestAlertSettingsErrors(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(a *v1.OpenObserveAlert)
		unsynced bool
		want     string
	}{
		{"valid scheduled settings", func(a *v1.OpenObserveAlert) {
			s := &a.Spec
			s.PendingPeriodSec, s.NotifyOnRecovery, s.RecoveryDestinations = p(int64(60)), p(true), &[]string{"r"}
			s.KeepFiringFor, s.SuppressRepeats, s.RunbookURL = p(int64(600)), p(true), p("https://r.example.com/x")
		}, true, ""},
		{"runbook without scheme", func(a *v1.OpenObserveAlert) { a.Spec.RunbookURL = p("runbooks.example.com") }, false, "spec.runbookUrl"},
		{"runbook without host", func(a *v1.OpenObserveAlert) { a.Spec.RunbookURL = p("https:///x") }, false, "no host"},
		{"runbook cleared", func(a *v1.OpenObserveAlert) { a.Spec.RunbookURL = p("") }, false, ""},
		{"oncall team with spaces", func(a *v1.OpenObserveAlert) { a.Spec.OncallTeam = p(" t ") }, false, "spec.oncallTeam"},
		{"keep firing too long", func(a *v1.OpenObserveAlert) { a.Spec.KeepFiringFor = p(int64(86401)) }, false, "spec.keepFiringFor"},
		{"pending on real-time", func(a *v1.OpenObserveAlert) {
			a.Spec.IsRealTime = true
			a.Spec.PendingPeriodSec = p(int64(60))
		}, false, "spec.pendingPeriodSec"},
		{"recovery on real-time", func(a *v1.OpenObserveAlert) {
			a.Spec.IsRealTime = true
			a.Spec.NotifyOnRecovery = p(true)
		}, false, "spec.notifyOnRecovery"},
		{"suppress repeats on real-time", func(a *v1.OpenObserveAlert) {
			a.Spec.IsRealTime = true
			a.Spec.SuppressRepeats = p(true)
		}, false, "spec.suppressRepeats"},
		{"warning destinations on real-time", func(a *v1.OpenObserveAlert) {
			a.Spec.IsRealTime = true
			a.Spec.WarningDestinations = &[]string{"w"}
		}, false, "spec.warningDestinations"},
		{"warning destinations cleared on real-time", func(a *v1.OpenObserveAlert) {
			a.Spec.IsRealTime = true
			a.Spec.WarningDestinations = &[]string{}
		}, false, ""},
		{"recovery destinations with recovery off", func(a *v1.OpenObserveAlert) {
			a.Spec.NotifyOnRecovery = p(false)
			a.Spec.RecoveryDestinations = &[]string{"r"}
		}, false, "notifyOnRecovery is false"},
		{"recovery destinations unset recovery on a new alert", func(a *v1.OpenObserveAlert) {
			a.Spec.RecoveryDestinations = &[]string{"r"}
		}, true, "set notifyOnRecovery: true"},
		{"recovery destinations unset recovery on a synced alert keeps the server's", func(a *v1.OpenObserveAlert) {
			a.Spec.RecoveryDestinations = &[]string{"r"}
		}, false, ""},
		{"warning threshold on aggregation", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "custom", Aggregation: &v1.Aggregation{GroupBy: []string{"l"}, Function: "count"}}
			a.Spec.TriggerCondition.WarningThreshold = p(int64(1))
		}, false, "aggregation.warningValue"},
		{"custom multi-alert without group_by", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "custom", Aggregation: &v1.Aggregation{Function: "count", MultiAlert: p(true)}}
		}, false, "groupBy"},
		{"promql settings on sql", func(a *v1.OpenObserveAlert) { a.Spec.QueryCondition.PromQLWarningValue = p(1.0) }, false, "only applies to a promql alert"},
		{"rule mode on sql", func(a *v1.OpenObserveAlert) { a.Spec.QueryCondition.PromQLRuleMode = p(true) }, false, "needs type promql"},
		{"rule mode valid", func(a *v1.OpenObserveAlert) {
			a.Spec.StreamType = "metrics"
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up == 0", PromQLRuleMode: p(true)}
		}, false, ""},
		{"rule mode on logs", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up == 0", PromQLRuleMode: p(true)}
		}, false, "streamType is metrics"},
		{"rule mode with promqlCondition", func(a *v1.OpenObserveAlert) {
			a.Spec.StreamType = "metrics"
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up", PromQLRuleMode: p(true),
				PromQLCondition: &runtime.RawExtension{Raw: []byte(`{"column":"value","operator":"<","value":1}`)}}
		}, false, "refuses promqlCondition"},
		{"rule mode with another trigger", func(a *v1.OpenObserveAlert) {
			a.Spec.StreamType = "metrics"
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up", PromQLRuleMode: p(true)}
			a.Spec.TriggerCondition.Threshold = 3
		}, false, "not >= 3"},
		{"rule mode pending without multi-alert", func(a *v1.OpenObserveAlert) {
			a.Spec.StreamType = "metrics"
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up", PromQLRuleMode: p(true)}
			a.Spec.PendingPeriodSec = p(int64(60))
		}, false, "set promqlMultiAlert: true"},
		{"rule mode pending with incident", func(a *v1.OpenObserveAlert) {
			a.Spec.StreamType = "metrics"
			a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up", PromQLRuleMode: p(true), PromQLMultiAlert: p(true)}
			a.Spec.PendingPeriodSec, a.Spec.CreatesIncident = p(int64(60)), p(true)
		}, false, "spec.createsIncident"},
		{"slo without condition", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo"}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "required when queryCondition.type is slo"},
		{"slo condition on sql", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition.SloCondition = &v1.SloCondition{SloID: "x", Kind: "error_budget", Operator: ">", Critical: 50}
		}, false, "only applies when queryCondition.type is slo"},
		{"slo with a count gate", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", Kind: "error_budget", Operator: ">", Critical: 50}}
		}, false, "no count gate"},
		{"slo burn rate without windows", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", Kind: "burn_rate", Operator: ">", Critical: 14}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "needs both"},
		{"slo error budget with windows", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", Kind: "error_budget",
				Operator: ">", Critical: 50, LongWindowSecs: p(int64(3600))}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "only apply to burn_rate"},
		{"slo critical not positive", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", Kind: "error_budget", Operator: ">"}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "greater than zero"},
		{"slo valid", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", Kind: "burn_rate", Operator: ">",
				Critical: 14.4, LongWindowSecs: p(int64(3600)), ShortWindowSecs: p(int64(300))}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, ""},
		{"slo by reference", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloRef: "checkout", Kind: "error_budget", Operator: ">=", Critical: 50}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, ""},
		{"slo with both id and reference", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloID: "x", SloRef: "checkout", Kind: "error_budget", Operator: ">", Critical: 50}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "exactly one of sloId"},
		{"slo with neither id nor reference", func(a *v1.OpenObserveAlert) {
			a.Spec.QueryCondition = v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{Kind: "error_budget", Operator: ">", Critical: 50}}
			a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
		}, false, "exactly one of sloId"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := scheduledAlert()
			tc.mutate(a)
			errs := alertSettingsErrors(a, tc.unsynced)
			joined := strings.Join(errs, "\n")
			switch {
			case tc.want == "" && len(errs) > 0:
				t.Fatalf("want no error, got %v", errs)
			case tc.want != "" && !strings.Contains(joined, tc.want):
				t.Fatalf("want an error containing %q, got %v", tc.want, errs)
			}
		})
	}
}
