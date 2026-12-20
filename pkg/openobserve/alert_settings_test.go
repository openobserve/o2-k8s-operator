package openobserve

import (
	"encoding/json"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func settingPtr[T any](v T) *T { return &v }

// baseSQLAlert is a scheduled SQL alert with none of the optional settings.
func baseSQLAlert() *o2operator.OpenObserveAlert {
	return &o2operator.OpenObserveAlert{Spec: o2operator.OpenObserveAlertSpec{
		Name: "a1", StreamName: "logs1", StreamType: "logs", Enabled: false,
		QueryCondition:   o2operator.QueryCondition{Type: "sql", SQL: `SELECT count(*) AS total FROM "logs1"`},
		TriggerCondition: o2operator.TriggerCondition{Frequency: 5, Period: 5, Operator: ">=", Threshold: 1},
		Destinations:     []string{"d1"},
	}}
}

// payloadMap builds the alert payload and returns it as generic JSON.
func payloadMap(t *testing.T, alert *o2operator.OpenObserveAlert) map[string]interface{} {
	t.Helper()
	p, err := NewClient("http://unused", "u", "p", "", true).buildAlertPayload("default", alert)
	if err != nil {
		t.Fatal(err)
	}
	m, err := toJSONMap(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func sub(m map[string]interface{}, key string) map[string]interface{} {
	v, _ := m[key].(map[string]interface{})
	return v
}

func TestAlertOptionalSettingsAreSentOnlyWhenSet(t *testing.T) {
	unset := payloadMap(t, baseSQLAlert())
	for _, k := range alertOptionalKeys {
		if _, ok := unset[k]; ok {
			t.Errorf("unset %s must not be sent, or an update would overwrite the value set in the UI", k)
		}
	}
	for _, k := range alertQueryOptionalKeys {
		if _, ok := sub(unset, "query_condition")[k]; ok {
			t.Errorf("unset query_condition.%s must not be sent", k)
		}
	}
	for _, k := range alertTriggerOptionalKeys {
		if _, ok := sub(unset, "trigger_condition")[k]; ok {
			t.Errorf("unset trigger_condition.%s must not be sent", k)
		}
	}

	a := baseSQLAlert()
	s := &a.Spec
	s.Template, s.PendingPeriodSec, s.NotifyOnRecovery = settingPtr("tpl"), settingPtr(int64(120)), settingPtr(true)
	s.RecoveryDestinations, s.KeepFiringFor, s.SuppressRepeats = &[]string{"r1"}, settingPtr(int64(300)), settingPtr(true)
	s.WarningDestinations, s.RunbookURL, s.Priority = &[]string{"w1"}, settingPtr("https://runbooks.example.com/a1"), settingPtr(int64(2))
	s.Tags, s.CreatesIncident, s.Workflows, s.OncallTeam = &[]string{"prod"}, settingPtr(false), &[]string{}, settingPtr("")
	s.TriggerCondition.WarningThreshold, s.TriggerCondition.NotifyOnWarning = settingPtr(int64(1)), settingPtr(false)
	got := payloadMap(t, a)
	want := map[string]interface{}{
		"template": "tpl", "pending_period_sec": 120.0, "notify_on_recovery": true,
		"recovery_destinations": []interface{}{"r1"}, "keep_firing_for": 300.0, "suppress_repeats": true,
		"warning_destinations": []interface{}{"w1"}, "runbook_url": "https://runbooks.example.com/a1", "priority": 2.0,
		"tags": []interface{}{"prod"}, "creates_incident": false, "workflows": []interface{}{}, "oncall_team": "",
	}
	for k, v := range want {
		if !reflect.DeepEqual(got[k], v) {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	tc := sub(got, "trigger_condition")
	if tc["warning_threshold"] != 1.0 || tc["notify_on_warning"] != false {
		t.Errorf("trigger warning settings = %v", tc)
	}
}

func TestAlertQueryOptionalSettings(t *testing.T) {
	a := baseSQLAlert()
	a.Spec.StreamType = "metrics"
	a.Spec.QueryCondition = o2operator.QueryCondition{
		Type: "promql", PromQL: "up", PromQLCondition: &runtime.RawExtension{Raw: []byte(`{"column":"value","operator":"<","value":1}`)},
		PromQLWarningValue: settingPtr(2.5), PromQLMultiAlert: settingPtr(true),
	}
	qc := sub(payloadMap(t, a), "query_condition")
	if qc["promql_warning_value"] != 2.5 || qc["promql_multi_alert"] != true || qc["promql_condition"] == nil {
		t.Fatalf("promql settings = %v", qc)
	}

	a.Spec.QueryCondition.PromQLCondition = nil
	a.Spec.QueryCondition.PromQLWarningValue = nil
	a.Spec.QueryCondition.PromQLRuleMode = settingPtr(true)
	a.Spec.TriggerCondition.Operator, a.Spec.TriggerCondition.Threshold = "", 0
	m := payloadMap(t, a)
	qc, tc := sub(m, "query_condition"), sub(m, "trigger_condition")
	if _, ok := qc["promql_condition"]; ok || qc["promql_rule_mode"] != true {
		t.Fatalf("rule mode must send no value comparison: %v", qc)
	}
	if tc["operator"] != ">=" || tc["threshold"] != 1.0 {
		t.Fatalf("rule mode trigger = %v %v, want >= 1", tc["operator"], tc["threshold"])
	}

	c := baseSQLAlert()
	c.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom",
		Aggregation: &o2operator.Aggregation{GroupBy: []string{"level"}, Function: "count",
			Having: &o2operator.HavingCondition{Column: "_count", Operator: ">=", Value: 10}, WarningValue: settingPtr(5.0), MultiAlert: settingPtr(true)}}
	agg := sub(sub(payloadMap(t, c), "query_condition"), "aggregation")
	if agg["warning_value"] != 5.0 || agg["multi_alert"] != true {
		t.Fatalf("aggregation settings = %v", agg)
	}

	s := baseSQLAlert()
	s.Spec.TriggerCondition.Operator, s.Spec.TriggerCondition.Threshold = "", 0
	s.Spec.QueryCondition = o2operator.QueryCondition{Type: "slo", SloCondition: &o2operator.SloCondition{
		SloID: "slo1", Kind: "burn_rate", Operator: ">", Critical: 14.4, Warning: settingPtr(6.0),
		LongWindowSecs: settingPtr(int64(3600)), ShortWindowSecs: settingPtr(int64(300))}}
	m = payloadMap(t, s)
	want := map[string]interface{}{"slo_id": "slo1", "kind": "burn_rate", "operator": ">", "critical": 14.4,
		"warning": 6.0, "long_window_secs": 3600.0, "short_window_secs": 300.0}
	if got := sub(sub(m, "query_condition"), "slo_condition"); !reflect.DeepEqual(got, want) {
		t.Fatalf("slo_condition = %v, want %v", got, want)
	}
	// The server refuses an SLO alert whose trigger operator and threshold differ from its defaults.
	if tc := sub(m, "trigger_condition"); tc["operator"] != "=" || tc["threshold"] != 0.0 {
		t.Fatalf("slo trigger_condition = %v, want operator = and threshold 0", tc)
	}
}

// storedAlert is an alert as the server returns it after settings were made in the UI.
func storedAlert(t *testing.T) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	raw := `{"id":"x1","name":"a1","stream_name":"logs1","stream_type":"logs","is_real_time":false,"enabled":false,
	  "destinations":["d1"],"template":"ui_tpl","pending_period_sec":60,"notify_on_recovery":true,
	  "recovery_destinations":["ui_r"],"keep_firing_for":120,"suppress_repeats":true,"warning_destinations":["ui_w"],
	  "runbook_url":"https://ui.example.com","priority":1,"tags":["ui"],"creates_incident":true,"workflows":["wf"],
	  "oncall_team":"team1","incident_title_template":"ui title",
	  "query_condition":{"type":"custom","conditions":{"and":[]},"promql_warning_value":3,
	    "aggregation":{"group_by":["level"],"function":"count","having":{"column":"_count","operator":">=","value":10},
	      "warning_value":4,"multi_alert":true}},
	  "trigger_condition":{"period":5,"frequency":5,"operator":">=","threshold":1,"warning_threshold":2,"notify_on_warning":false}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func customAlert() *o2operator.OpenObserveAlert {
	a := baseSQLAlert()
	a.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom",
		Conditions: &runtime.RawExtension{Raw: []byte(`{"and":[]}`)},
		Aggregation: &o2operator.Aggregation{GroupBy: []string{"level"}, Function: "count",
			Having: &o2operator.HavingCondition{Column: "_count", Operator: ">=", Value: 10}}}
	return a
}

func mergeFor(t *testing.T, alert *o2operator.OpenObserveAlert) map[string]interface{} {
	t.Helper()
	return MergeAlertForUpdate(storedAlert(t), payloadMap(t, alert))
}

func TestUnsetSettingsMadeInTheUISurviveAnUpdate(t *testing.T) {
	// The same spec an operator from before these fields existed sends, so this is also the upgrade case.
	body := mergeFor(t, customAlert())
	stored := storedAlert(t)
	for _, k := range alertOptionalKeys {
		if !reflect.DeepEqual(body[k], stored[k]) {
			t.Errorf("%s = %#v after an update that leaves it unset, want the stored %#v", k, body[k], stored[k])
		}
	}
	if body["incident_title_template"] != "ui title" {
		t.Errorf("a field the CRD does not know must be kept, got %v", body["incident_title_template"])
	}
	qc, tc := sub(body, "query_condition"), sub(body, "trigger_condition")
	if qc["promql_warning_value"] != 3.0 {
		t.Errorf("query_condition.promql_warning_value = %v, want the stored 3", qc["promql_warning_value"])
	}
	if agg := sub(qc, "aggregation"); agg["warning_value"] != 4.0 || agg["multi_alert"] != true {
		t.Errorf("aggregation warning_value/multi_alert = %v, want the stored values", agg)
	}
	if tc["warning_threshold"] != 2.0 || tc["notify_on_warning"] != false {
		t.Errorf("trigger warning settings = %v, want the stored values", tc)
	}
	if _, ok := body["id"]; ok {
		t.Error("read-only id must not be sent back")
	}
}

func TestSetSettingsOverrideTheStoredValues(t *testing.T) {
	a := customAlert()
	s := &a.Spec
	s.Template, s.NotifyOnRecovery, s.Priority = settingPtr("crd_tpl"), settingPtr(false), settingPtr(int64(5))
	s.Tags, s.RecoveryDestinations, s.RunbookURL = &[]string{}, &[]string{}, settingPtr("")
	s.QueryCondition.Aggregation.WarningValue = settingPtr(7.0)
	s.TriggerCondition.NotifyOnWarning = settingPtr(true)
	body := mergeFor(t, a)
	checks := map[string]interface{}{"template": "crd_tpl", "notify_on_recovery": false, "priority": 5.0,
		"tags": []interface{}{}, "recovery_destinations": []interface{}{}, "runbook_url": ""}
	for k, v := range checks {
		if !reflect.DeepEqual(body[k], v) {
			t.Errorf("%s = %#v, want %#v from the spec", k, body[k], v)
		}
	}
	if agg := sub(sub(body, "query_condition"), "aggregation"); agg["warning_value"] != 7.0 || agg["multi_alert"] != true {
		t.Errorf("aggregation = %v, want the spec's warning_value and the stored multi_alert", agg)
	}
	if tc := sub(body, "trigger_condition"); tc["notify_on_warning"] != true || tc["warning_threshold"] != 2.0 {
		t.Errorf("trigger = %v", tc)
	}
}

func TestRealTimeUpdateDropsRecoverySettings(t *testing.T) {
	a := customAlert()
	a.Spec.IsRealTime = true
	a.Spec.QueryCondition.Aggregation = nil
	body := mergeFor(t, a)
	for _, k := range alertRecoveryKeys {
		if _, ok := body[k]; ok {
			t.Errorf("%s must be dropped for a real-time alert", k)
		}
	}
	if body["notify_on_recovery"] != false {
		t.Errorf("notify_on_recovery = %v, want false for a real-time alert", body["notify_on_recovery"])
	}
}

func TestRuleModeUpdateRemovesTheStoredValueComparison(t *testing.T) {
	stored := storedAlert(t)
	stored["stream_type"] = "metrics"
	stored["query_condition"] = map[string]interface{}{"type": "promql", "promql": "up",
		"promql_condition": map[string]interface{}{"column": "value", "operator": "<", "value": 1.0}}
	a := baseSQLAlert()
	a.Spec.StreamType = "metrics"
	a.Spec.QueryCondition = o2operator.QueryCondition{Type: "promql", PromQL: "up == 0", PromQLRuleMode: settingPtr(true)}
	body := MergeAlertForUpdate(stored, payloadMap(t, a))
	qc := sub(body, "query_condition")
	if _, ok := qc["promql_condition"]; ok || qc["promql_rule_mode"] != true {
		t.Fatalf("rule mode update = %v, want no promql_condition", qc)
	}
}
