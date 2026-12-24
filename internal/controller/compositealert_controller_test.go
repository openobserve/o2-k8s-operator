package controller

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var compositeKey = types.NamespacedName{Name: "c1", Namespace: "ns"}

func newComposite(adopt bool) *o2operator.OpenObserveCompositeAlert {
	return &o2operator.OpenObserveCompositeAlert{
		ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: "ns", Generation: 1, Finalizers: []string{compositeAlertFinalizer}},
		Spec: o2operator.OpenObserveCompositeAlertSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "checkout", Expression: "{errors} && !{deploy}",
			Children: []o2operator.CompositeAlertChild{{Name: "errors", AlertRef: "a1"}, {Name: "deploy", AlertID: "K2"}},
			Silence:  10, Destinations: []string{"d1"}, Adopt: adopt, Enabled: true,
		},
	}
}

func reconcileComposite(t *testing.T, k8s client.Client) (*o2operator.OpenObserveCompositeAlert, error) {
	t.Helper()
	r := &CompositeAlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: compositeKey})
	got := &o2operator.OpenObserveCompositeAlert{}
	_ = k8s.Get(context.Background(), compositeKey, got)
	return got, err
}

func validAnswer() http.HandlerFunc {
	return answer(`{"valid":true,"children":[],"warnings":[{"code":"child_disabled","alert_id":"K1"}]}`)
}

func TestCompositeResolvesChildrenAndIsCreatedAfterValidation(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/v2/default/alerts/composites/validate": validAnswer(),
		"GET /api/v2/default/alerts":                      answer(`{"list":[]}`),
		"POST /api/v2/default/alerts":                     answer(`{"code":200,"id":"C1","name":"checkout"}`),
		"GET /api/v2/default/alerts/C1": answer(`{"id":"C1","alert_type":"composite","folderId":"default","name":"checkout",
			"composite_condition":{"expression":"({K1} && (!{K2}))"},"children":[{"alert_id":"K1","name":"errors_alert"}]}`),
	}, newComposite(false), syncedAlertNamed("a1", "K1"))
	got, err := reconcileComposite(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	validate := o2.find("POST", "/api/v2/default/alerts/composites/validate")
	if len(validate) != 1 || validate[0].Body["composite_condition"].(map[string]interface{})["expression"] != "({K1} && (!{K2}))" {
		t.Fatalf("validate calls = %+v", validate)
	}
	post := o2.find("POST", "/api/v2/default/alerts")
	if len(post) != 1 || post[0].Query != "folder=default" || post[0].Body["alert_type"] != "composite" || post[0].Body["enabled"] != true ||
		post[0].Body["trigger_condition"].(map[string]interface{})["silence"] != 10.0 {
		t.Fatalf("create calls = %+v", post)
	}
	cond := post[0].Body["composite_condition"].(map[string]interface{})
	if cond["expression"] != "({K1} && (!{K2}))" || cond["warning_counts_as_firing"] != true || cond["stale_child_policy"] != "use_last_state" {
		t.Fatalf("composite_condition = %v", cond)
	}
	for _, k := range []string{"period", "frequency", "operator", "threshold"} {
		if _, sent := post[0].Body["trigger_condition"].(map[string]interface{})[k]; sent {
			t.Fatalf("trigger_condition.%s must not be sent: the server refuses it on a composite", k)
		}
	}
	if got.Status.AlertID != "C1" || got.Status.Expression != "({K1} && (!{K2}))" || len(got.Status.Children) != 2 ||
		got.Status.Children[0].AlertID != "K1" || got.Status.Children[0].AlertName != "errors_alert" {
		t.Fatalf("status = %+v", got.Status)
	}
	if v := meta.FindStatusCondition(got.Status.Conditions, "Validated"); v == nil || v.Message == "" {
		t.Fatalf("want a Validated condition carrying the warnings, got %+v", got.Status.Conditions)
	}
	if s := meta.FindStatusCondition(got.Status.Conditions, "Synced"); s == nil || s.Status != metav1.ConditionTrue {
		t.Fatalf("want Synced=True, got %+v", got.Status.Conditions)
	}
}

func TestCompositeWaitsForAnUnsyncedChild(t *testing.T) {
	k8s, o2 := driftFixture(t, nil, newComposite(false), syncedAlertNamed("a1", ""))
	got, err := reconcileComposite(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "ChildNotReady" {
		t.Fatalf("want Ready=False ChildNotReady, got %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/v2/default/alerts") != 0 {
		t.Fatal("nothing may be written before every child has an ID")
	}
}

func TestCompositeRefusedByTheServerIsNotWritten(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/v2/default/alerts/composites/validate": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"code":"child_not_eligible","message":"real-time child"}`, http.StatusBadRequest)
		},
	}, newComposite(false), syncedAlertNamed("a1", "K1"))
	got, err := reconcileComposite(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "ValidationFailed" {
		t.Fatalf("want Ready=False ValidationFailed, got %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/v2/default/alerts") != 0 {
		t.Fatal("a refused composite must not be created")
	}
}

func TestCompositeWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/v2/default/alerts/composites/validate": validAnswer(),
		"GET /api/v2/default/alerts":                      answer(`{"list":[{"alert_id":"OLD","name":"checkout","folder_id":"default"}]}`),
	}, newComposite(false), syncedAlertNamed("a1", "K1"))
	got, err := reconcileComposite(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "CompositeAlertExists" || got.Status.AlertID != "" {
		t.Fatalf("want Ready=False CompositeAlertExists, got %+v", got.Status)
	}
	if o2.count("POST", "/api/v2/default/alerts") != 0 || o2.count("PUT", "/api/v2/default/alerts/OLD") != 0 {
		t.Fatal("an existing alert must not be changed without spec.adopt")
	}
}

func TestCompositeAdoptMovesAndUpdatesInPlace(t *testing.T) {
	ca := newComposite(true)
	ca.Spec.FolderID = "F2"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/v2/default/alerts/composites/validate": validAnswer(),
		"GET /api/v2/default/alerts":                      answer(`{"list":[{"alert_id":"OLD","name":"checkout","folder_id":"F2"}]}`),
		"GET /api/v2/default/alerts/OLD":                  answer(`{"id":"OLD","alert_type":"composite","folderId":"default","name":"checkout"}`),
		"PATCH /api/v2/default/alerts/move":               answer(`{}`),
		"PUT /api/v2/default/alerts/OLD":                  answer(`{}`),
	}, ca, syncedAlertNamed("a1", "K1"))
	got, err := reconcileComposite(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	move := o2.find("PATCH", "/api/v2/default/alerts/move")
	if len(move) != 1 || move[0].Query != "folder=default" || move[0].Body["dst_folder_id"] != "F2" {
		t.Fatalf("move calls = %+v", move)
	}
	put := o2.find("PUT", "/api/v2/default/alerts/OLD")
	if len(put) != 1 || put[0].Body["name"] != "checkout" || got.Status.AlertID != "OLD" {
		t.Fatalf("adopt must update the existing composite, got %+v", put)
	}
}

func TestCompositeIsDeletedWithTheResource(t *testing.T) {
	ca := newComposite(false)
	now := metav1.Now()
	ca.DeletionTimestamp = &now
	ca.Status = o2operator.OpenObserveCompositeAlertStatus{AlertID: "C1", Organization: "default", FolderID: "F1"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"DELETE /api/v2/default/alerts/C1": answer(`{}`)}, ca)
	if _, err := reconcileComposite(t, k8s); err != nil {
		t.Fatal(err)
	}
	if del := o2.find("DELETE", "/api/v2/default/alerts/C1"); len(del) != 1 || del[0].Query != "folder=F1" {
		t.Fatalf("delete calls = %+v", del)
	}
}

func TestChildAlertChangeRequeuesItsComposites(t *testing.T) {
	k8s, _ := driftFixture(t, nil, newComposite(false))
	r := &CompositeAlertReconciler{Client: k8s}
	reqs := r.compositesReferencing(context.Background(), syncedAlertNamed("a1", "K1"))
	if len(reqs) != 1 || reqs[0].NamespacedName != compositeKey {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs := r.compositesReferencing(context.Background(), syncedAlertNamed("other", "K9")); len(reqs) != 0 {
		t.Fatalf("an unrelated alert must not requeue the composite, got %+v", reqs)
	}
}

// syncedAlertNamed is an Alert resource named name whose OpenObserve ID is id ("" when not synced).
func syncedAlertNamed(name, id string) *o2operator.OpenObserveAlert {
	return &o2operator.OpenObserveAlert{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"},
		Spec:       o2operator.OpenObserveAlertSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: name},
		Status:     o2operator.OpenObserveAlertStatus{OpenObserveID: id, Organization: "default"},
	}
}

func TestAlertUsedByACompositeIsRetriedNotAbandoned(t *testing.T) {
	alert := syncedAlert("")
	alert.Spec.Destinations = nil
	now := metav1.Now()
	alert.DeletionTimestamp = &now
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts": answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"DELETE /api/v2/default/alerts/A1": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"code":"child_referenced","message":"referenced by composite alerts"}`, http.StatusConflict)
		},
	}, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}})
	if err != nil || res.RequeueAfter == 0 || o2.count("DELETE", "/api/v2/default/alerts/A1") != 1 {
		t.Fatalf("want a delayed retry while a composite uses the alert, got %+v %v", res, err)
	}
}
