package openobserve

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestDroppedAlertFields(t *testing.T) {
	desired := map[string]interface{}{
		"name": "a", "description": "ignored: not an optional key",
		"warning_destinations": []interface{}{"d1"},
		"tags":                 []interface{}{"b", "a"},
		"runbook_url":          "",
		"priority":             float64(2),
		"query_condition": map[string]interface{}{
			"type": "sql", "promql_rule_mode": true,
			"aggregation": map[string]interface{}{"warning_value": float64(50)},
		},
		"trigger_condition": map[string]interface{}{"warning_threshold": float64(5), "notify_on_warning": true},
	}
	stored := map[string]interface{}{
		"name": "a", "description": "different but owned by the CRD",
		"tags":     []interface{}{"a", "b"},
		"priority": float64(3),
		"query_condition": map[string]interface{}{
			"type": "sql", "promql_rule_mode": true, "aggregation": map[string]interface{}{},
		},
		"trigger_condition": map[string]interface{}{"warning_threshold": float64(5)},
	}
	got := DroppedAlertFields(desired, stored)
	want := []string{"spec.priority", "spec.queryCondition.aggregation.warningValue",
		"spec.triggerCondition.notifyOnWarning", "spec.warningDestinations"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dropped = %v, want %v", got, want)
	}
	if got := DroppedAlertFields(desired, desired); len(got) != 0 {
		t.Fatalf("an alert stored as sent drops nothing, got %v", got)
	}
}

func TestAlertDroppedFieldsReadsTheAlertBack(t *testing.T) {
	c, calls := streamServer(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts/A1": reply(200, `{"id":"A1","name":"a1","is_real_time":true,"tags":["x"],
			"query_condition":{"type":"custom"},"trigger_condition":{}}`),
	})
	tags, recovery := []string{"x"}, []string{"d2"}
	alert := &o2operator.OpenObserveAlert{Spec: o2operator.OpenObserveAlertSpec{
		Name: "a1", StreamName: "app", StreamType: "logs", IsRealTime: true, Destinations: []string{"d1"},
		QueryCondition: o2operator.QueryCondition{Type: "custom"}, Tags: &tags,
		RecoveryDestinations: &recovery, CreatesIncident: streamTestPtr(true),
	}}
	got, err := c.AlertDroppedFields(context.Background(), "default", "A1", "default", alert)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"spec.createsIncident"}) {
		t.Fatalf("dropped = %v; recovery settings of a real-time alert are stripped on purpose and must not count", got)
	}
	if len(*calls) != 1 || (*calls)[0].Method != "GET" {
		t.Fatalf("only one read is expected, got %+v", *calls)
	}
}
