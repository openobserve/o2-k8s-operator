package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestAlertReportsSettingsTheServerDropped(t *testing.T) {
	alert := syncedAlert("")
	dests := []string{"d1"}
	alert.Spec.WarningDestinations = &dests
	stored := `{"id":"A1","name":"a1","query_condition":{"type":"sql"},"trigger_condition":{}}`
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":        answer(orgsBody),
		"GET /api/v2/default/alerts":    answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/default/alerts/A1": answer(stored),
		"PUT /api/v2/default/alerts/A1": answer(`{}`),
	}, alert)
	recorder := record.NewFakeRecorder(5)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: recorder}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	dropped := meta.FindStatusCondition(got.Status.Conditions, "FieldsDropped")
	if dropped == nil || dropped.Status != metav1.ConditionTrue || !strings.Contains(dropped.Message, "spec.warningDestinations") {
		t.Fatalf("want FieldsDropped=True naming spec.warningDestinations, got %+v", dropped)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("a dropped setting must not fail the sync, got %+v", ready)
	}
	select {
	case e := <-recorder.Events:
		if !strings.HasPrefix(e, "Warning FieldsDropped") {
			t.Fatalf("event = %q", e)
		}
	default:
		t.Fatal("no Warning event was recorded")
	}
}
