package webhook

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// newAlertServer fakes an org "default" with stream "app" and destination "d1", and no /config endpoint
func newAlertServer(t *testing.T) *openobserve.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/organizations", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"identifier":"default","name":"default"}]}`)
	})
	mux.HandleFunc("/api/default/streams", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"list":[{"name":"app","stream_type":"logs"}],"total":1}`)
	})
	mux.HandleFunc("/api/default/alerts/destinations", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"name":"d1","type":"http"}]`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return openobserve.NewClient(srv.URL, "user@example.com", "pass", "", true)
}

func newCustomAlert(conditions string) *v1.OpenObserveAlert {
	alert := &v1.OpenObserveAlert{Spec: v1.OpenObserveAlertSpec{
		Name:           "alert1",
		StreamName:     "app",
		StreamType:     "logs",
		Destinations:   []string{"d1"},
		QueryCondition: v1.QueryCondition{Type: "custom"},
		TriggerCondition: v1.TriggerCondition{
			Frequency: 2, FrequencyType: "minutes", Period: 5, Operator: ">=", Threshold: 1,
		},
	}}
	if conditions != "" {
		alert.Spec.QueryCondition.Conditions = &runtime.RawExtension{Raw: []byte(conditions)}
	}
	return alert
}

func validateAlert(t *testing.T, alert *v1.OpenObserveAlert) []string {
	t.Helper()
	var warnings []string
	return (&AlertValidator{}).performComprehensiveValidation(context.Background(), alert, nil, newAlertServer(t), "default", &warnings)
}

func TestAlertWebhookWorksWithoutEditionCheck(t *testing.T) {
	if errs := validateAlert(t, newCustomAlert(`{"and":[{"column":"level","operator":"=","value":"error"}]}`)); len(errs) != 0 {
		t.Fatalf("a valid alert on a server without /config must pass, got %v", errs)
	}
}

func TestAlertWebhookRejectsLegacyConditionShape(t *testing.T) {
	errs := validateAlert(t, newCustomAlert(`{"label":"or","items":[{"column":"level","operator":"=","value":"x"}]}`))
	if !strings.Contains(strings.Join(errs, "\n"), "old {label, items} shape") {
		t.Fatalf("expected the legacy conditions shape to be rejected, got %v", errs)
	}
	if errs := validateAlert(t, newCustomAlert(`{"version":2,"conditions":{"filterType":"group","logicalOperator":"AND","conditions":[]}}`)); len(errs) != 0 {
		t.Fatalf("v2 conditions must pass, got %v", errs)
	}
}

func TestAlertWebhookFrequencyTypes(t *testing.T) {
	cases := []struct {
		freqType, cron string
		wantErr        string
	}{
		{"minutes", "", ""},
		{"hours", "", ""},
		{"days", "", ""},
		{"cron", "0 */5 * * * *", ""},
		{"cron", "", "cron is required"},
		{"weeks", "", "invalid frequency type"},
	}
	for _, tc := range cases {
		alert := newCustomAlert("")
		alert.Spec.TriggerCondition.FrequencyType = tc.freqType
		alert.Spec.TriggerCondition.Cron = tc.cron
		got := strings.Join(validateAlert(t, alert), "\n")
		if tc.wantErr == "" && got != "" {
			t.Errorf("%s/%q: unexpected errors %s", tc.freqType, tc.cron, got)
		}
		if tc.wantErr != "" && !strings.Contains(got, tc.wantErr) {
			t.Errorf("%s/%q: expected %q, got %s", tc.freqType, tc.cron, tc.wantErr, got)
		}
	}
}

func TestAlertWarnings(t *testing.T) {
	alert := newCustomAlert("")
	alert.Spec.Deduplication = &v1.Deduplication{Enabled: true, FingerprintFields: []string{"host"}}
	alert.Spec.RowTemplateType = "json"
	alert.Spec.TriggerCondition.FrequencyType = "hours"
	got := strings.Join(alertWarnings(alert), "\n")
	for _, want := range []string{"spec.deduplication is deprecated", `"json" is deprecated`, "sent as 120 minutes"} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings missing %q:\n%s", want, got)
		}
	}

	cronIgnored := newCustomAlert("")
	cronIgnored.Spec.TriggerCondition.Cron = "0 * * * * *"
	if got := strings.Join(alertWarnings(cronIgnored), "\n"); !strings.Contains(got, "cron is ignored") {
		t.Errorf("expected a warning that cron is ignored with frequencyType minutes, got %q", got)
	}
	if got := alertWarnings(newCustomAlert("")); len(got) != 0 {
		t.Errorf("a current spec must not warn, got %v", got)
	}
}

func TestPipelineLegacyFrequencyAcceptedWithWarning(t *testing.T) {
	source := v1.PipelineSource{
		StreamType: "logs", SourceType: "scheduled",
		QueryCondition:   &v1.QueryCondition{Type: "sql", SQL: "select * from app"},
		TriggerCondition: &v1.TriggerCondition{Frequency: 1, FrequencyType: "days", Period: 1},
	}
	if errs := (&PipelineValidator{}).validateSource(source); len(errs) != 0 {
		t.Fatalf("legacy days must still validate so existing pipelines reconcile, got %v", errs)
	}
	warnings := TriggerScheduleWarnings("spec.source.triggerCondition", source.TriggerCondition)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "1440 minutes") {
		t.Fatalf("expected a deprecation warning, got %v", warnings)
	}

	source.TriggerCondition = &v1.TriggerCondition{Frequency: 1, FrequencyType: "cron", Period: 1}
	if errs := (&PipelineValidator{}).validateSource(source); !strings.Contains(strings.Join(errs, ";"), "cron is required") {
		t.Fatalf("cron without an expression must be rejected, got %v", errs)
	}
}

func TestPromQLConditionWarningSkipsRuleMode(t *testing.T) {
	alert := newCustomAlert("")
	alert.Spec.StreamType = "metrics"
	alert.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "up == 0"}
	if got := strings.Join(alertWarnings(alert), "\n"); !strings.Contains(got, "promqlCondition is not set") {
		t.Fatalf("a value-comparison PromQL alert without promqlCondition must warn, got %q", got)
	}
	ruleMode := true
	alert.Spec.QueryCondition.PromQLRuleMode = &ruleMode
	if got := alertWarnings(alert); len(got) != 0 {
		t.Fatalf("rule mode sends no value comparison, so it must not get threshold advice: %v", got)
	}
}
