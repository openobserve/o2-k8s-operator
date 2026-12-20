package controller

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var savedViewKey = types.NamespacedName{Name: "v1", Namespace: "ns"}

func newSavedView(adopt bool, viewID string) *o2operator.OpenObserveSavedView {
	return &o2operator.OpenObserveSavedView{
		ObjectMeta: metav1.ObjectMeta{Name: "v1", Namespace: "ns", Generation: 2, Finalizers: []string{savedViewFinalizer}},
		Spec: o2operator.OpenObserveSavedViewSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name: "Errors", ViewType: "logs", Data: runtime.RawExtension{Raw: []byte(`{"query":"level = 'error'"}`)}, Adopt: adopt},
		Status: o2operator.OpenObserveSavedViewStatus{ViewID: viewID, ObservedGeneration: 1},
	}
}

func reconcileSavedView(t *testing.T, k8s client.Client) (*o2operator.OpenObserveSavedView, error) {
	t.Helper()
	r := &SavedViewReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: savedViewKey})
	got := &o2operator.OpenObserveSavedView{}
	_ = k8s.Get(context.Background(), savedViewKey, got)
	return got, err
}

func TestSavedViewIsCreatedWithItsType(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/savedviews":  answer(`{"views":[{"view_id":"T1","view_name":"errors","view_type":"traces"}]}`),
		"POST /api/default/savedviews": answer(`{"org_id":"default","view_id":"V1","view_name":"Errors"}`),
	}, newSavedView(false, ""))
	got, err := reconcileSavedView(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.ViewID != "V1" || meta.FindStatusCondition(got.Status.Conditions, "Ready").Status != metav1.ConditionTrue {
		t.Fatalf("status = %+v", got.Status)
	}
	post := o2.find("POST", "/api/default/savedviews")
	if len(post) != 1 || post[0].Body["view_type"] != "logs" || post[0].Body["view_name"] != "Errors" ||
		post[0].Body["data"].(map[string]interface{})["query"] != "level = 'error'" {
		t.Fatalf("create calls = %+v", post)
	}
}

func TestSavedViewWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/savedviews": answer(`{"views":[{"view_id":"OLD","view_name":"ERRORS"}]}`),
	}, newSavedView(false, ""))
	got, err := reconcileSavedView(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SavedViewExists" || got.Status.ViewID != "" {
		t.Fatalf("want Ready=False SavedViewExists, got %+v", got.Status)
	}
	if o2.count("POST", "/api/default/savedviews") != 0 || o2.count("PUT", "/api/default/savedviews/OLD") != 0 {
		t.Fatal("an existing view must not be created again or changed without spec.adopt")
	}
}

func TestSavedViewAdoptUpdatesInPlace(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/savedviews":     answer(`{"views":[{"view_id":"OLD","view_name":"ERRORS","view_type":"logs"}]}`),
		"PUT /api/default/savedviews/OLD": answer(`{"view_id":"OLD"}`),
	}, newSavedView(true, ""))
	got, err := reconcileSavedView(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	put := o2.find("PUT", "/api/default/savedviews/OLD")
	if got.Status.ViewID != "OLD" || len(put) != 1 || put[0].Body["view_name"] != "Errors" {
		t.Fatalf("adopt must update the existing view, got %q %+v", got.Status.ViewID, put)
	}
	if _, sent := put[0].Body["view_type"]; sent {
		t.Fatal("an update must not send view_type, which the server keeps from the create")
	}
}

func TestSavedViewDeletedInTheUIIsCreatedAgain(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"PUT /api/default/savedviews/GONE": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"code":400,"message":"view GONE does not exist"}`, http.StatusBadRequest)
		},
		"POST /api/default/savedviews": answer(`{"view_id":"NEW"}`),
	}, newSavedView(false, "GONE"))
	got, err := reconcileSavedView(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.ViewID != "NEW" || o2.count("POST", "/api/default/savedviews") != 1 {
		t.Fatalf("want a new view, got %q", got.Status.ViewID)
	}
}

func TestSavedViewIsDeletedWithTheResource(t *testing.T) {
	v := newSavedView(false, "V1")
	now := metav1.Now()
	v.DeletionTimestamp = &now
	v.Status.Organization = "default"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"DELETE /api/default/savedviews/V1": answer(`{"org_id":"default","view_id":"V1"}`),
	}, v)
	if _, err := reconcileSavedView(t, k8s); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/default/savedviews/V1") != 1 {
		t.Fatal("the view must be deleted with the resource")
	}
}
