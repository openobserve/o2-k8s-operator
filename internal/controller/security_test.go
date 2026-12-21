package controller

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// crossNamespaceAlert is an alert in namespace "team" that uses the Config o2 in namespace "ns"
func crossNamespaceAlert() *o2operator.OpenObserveAlert {
	alert := syncedAlert("")
	alert.Namespace = "team"
	alert.Spec.ConfigRef = o2operator.ConfigReference{Name: "o2", Namespace: "ns"}
	alert.Status = o2operator.OpenObserveAlertStatus{}
	return alert
}

func TestCrossNamespaceConfigRefRefused(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, crossNamespaceAlert())
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "a1", Namespace: "team"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("expected the ungranted configRef to fail")
	}
	if len(o2.calls) != 0 {
		t.Fatalf("an ungranted configRef must not reach OpenObserve, got %+v", o2.calls)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), key, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "ConfigNotPermitted" {
		t.Fatalf("expected Ready=False ConfigNotPermitted, got %+v", ready)
	}
}

func TestCrossNamespaceConfigRefGranted(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":      answer(orgsBody),
		"GET /api/v2/default/alerts":  answer(`{"list":[]}`),
		"POST /api/v2/default/alerts": answer(`{"id":"NEW"}`),
	}
	k8s, o2 := driftFixture(t, handlers, crossNamespaceAlert())
	config := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "o2", Namespace: "ns"}, config)
	config.Spec.AllowedNamespaces = []string{"team"}
	if err := k8s.Update(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "team"}}); err != nil {
		t.Fatalf("a granted namespace must sync: %v", err)
	}
	if o2.count("POST", "/api/v2/default/alerts") != 1 {
		t.Fatal("expected the alert to be created")
	}
}

func TestDeletionWithUngrantedConfigRef(t *testing.T) {
	now := metav1.Now()

	synced := crossNamespaceAlert()
	synced.DeletionTimestamp = &now
	synced.Status.OpenObserveID = "A1"
	k8s, o2 := driftFixture(t, nil, synced)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "a1", Namespace: "team"}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if len(o2.calls) != 0 {
		t.Fatalf("no server delete without the grant, got %+v", o2.calls)
	}
	if err := k8s.Get(context.Background(), key, &o2operator.OpenObserveAlert{}); err != nil {
		t.Fatal("a synced alert must keep its finalizer until the grant returns")
	}

	never := crossNamespaceAlert()
	never.DeletionTimestamp = &now
	k8s, o2 = driftFixture(t, nil, never)
	r = &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(o2.calls) != 0 {
		t.Fatalf("never-synced alert must not call OpenObserve, got %+v", o2.calls)
	}
	if err := k8s.Get(context.Background(), key, &o2operator.OpenObserveAlert{}); err == nil {
		t.Fatal("a never-synced alert must lose its finalizer")
	}
}

func TestConfigControllerRefusesInsecureEndpointWithoutContact(t *testing.T) {
	t.Setenv("O2_ALLOW_INSECURE_ENDPOINTS", "false")
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)})
	r := &OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "o2", Namespace: "ns"}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if len(o2.calls) != 0 {
		t.Fatalf("a refused http endpoint must not receive credentials, got %+v", o2.calls)
	}
	got := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), key, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "EndpointRefused" {
		t.Fatalf("expected Ready=False EndpointRefused, got %+v", ready)
	}

	t.Setenv("O2_ALLOW_INSECURE_ENDPOINTS", "true")
	t.Setenv("O2_ALLOW_ANY_ENDPOINT", "false")
	t.Setenv("O2_ALLOWED_ENDPOINTS", "https://openobserve.example.com")
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if len(o2.calls) != 0 {
		t.Fatalf("an endpoint outside O2_ALLOWED_ENDPOINTS must not be contacted, got %+v", o2.calls)
	}

	t.Setenv("O2_ALLOWED_ENDPOINTS", "")
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if len(o2.calls) != 0 {
		t.Fatalf("with no allowlist nothing may be contacted, got %+v", o2.calls)
	}
	_ = k8s.Get(context.Background(), key, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "EndpointRefused" {
		t.Fatalf("an unset allowlist must give EndpointRefused, got %+v", ready)
	}
	t.Setenv("O2_ALLOWED_ENDPOINTS", "https://openobserve.example.com")
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if len(o2.calls) != 0 {
		t.Fatalf("an endpoint outside O2_ALLOWED_ENDPOINTS must not be contacted, got %+v", o2.calls)
	}
}
