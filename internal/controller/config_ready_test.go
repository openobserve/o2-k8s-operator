package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// notReadyFixture returns a fake cluster holding a Config that never passed validation
// (for example one pointing at an open-source build) and a counter of calls to OpenObserve
func notReadyFixture(t *testing.T, objs ...client.Object) (client.Client, *int32) {
	return configFixture(t, metav1.ConditionFalse, objs...)
}

// configFixture is notReadyFixture with the Config's Ready status chosen by the caller
func configFixture(t *testing.T, ready metav1.ConditionStatus, objs ...client.Object) (client.Client, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = o2operator.AddToScheme(scheme)

	config := &o2operator.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: o2operator.OpenObserveConfigSpec{
			Endpoint:             srv.URL,
			Organization:         "default",
			CredentialsSecretRef: o2operator.SecretReference{Name: "creds"},
		},
		Status: o2operator.OpenObserveConfigStatus{Conditions: []metav1.Condition{{
			Type: "Ready", Status: ready, Reason: "ValidationFailed",
			Message: "o2operator requires OpenObserve Enterprise or Cloud",
		}}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data:       map[string][]byte{"username": []byte("u"), "password": []byte("p")},
	}
	objs = append(objs, config, secret)
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(objs...).Build()
	return k8s, &calls
}

func TestFunctionNotSyncedWhenConfigNotReady(t *testing.T) {
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns"},
		Spec: o2operator.OpenObserveFunctionSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name:      "fn",
			Function:  ".",
		},
	}
	k8s, calls := notReadyFixture(t, fn)
	r := &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "fn", Namespace: "ns"}})
	if err == nil || !strings.Contains(err.Error(), "is not ready") {
		t.Fatalf("expected not-ready error, got %v", err)
	}
	if n := atomic.LoadInt32(calls); n != 0 {
		t.Fatalf("expected no calls to OpenObserve, got %d", n)
	}
}

func TestDestinationNotSyncedWhenConfigNotReady(t *testing.T) {
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: "ns"},
		Spec: o2operator.OpenObserveDestinationSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name:      "dest",
			Type:      "http",
			URL:       "https://example.com/hook",
			Template:  "tmpl",
		},
	}
	k8s, calls := notReadyFixture(t, dest)
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "dest", Namespace: "ns"}})
	if err == nil || !strings.Contains(err.Error(), "is not ready") {
		t.Fatalf("expected not-ready error, got %v", err)
	}
	if n := atomic.LoadInt32(calls); n != 0 {
		t.Fatalf("expected no calls to OpenObserve, got %d", n)
	}
}

func TestFunctionReadyRecoversAfterConfigReady(t *testing.T) {
	// Already synced (ID set, generation observed), but left Ready=False by an
	// earlier reconcile that ran while the config was not ready
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns", Finalizers: []string{functionFinalizer}},
		Spec: o2operator.OpenObserveFunctionSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name:      "fn",
			Function:  ".",
		},
		Status: o2operator.OpenObserveFunctionStatus{
			OpenObserveFunctionID: "fn",
			Organization:          "default",
			Conditions: []metav1.Condition{{
				Type: "Ready", Status: metav1.ConditionFalse, Reason: "ConfigError",
				Message: "Failed to resolve OpenObserveConfig",
			}},
		},
	}
	k8s, _ := configFixture(t, metav1.ConditionTrue, fn)
	r := &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}

	key := types.NamespacedName{Name: "fn", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &o2operator.OpenObserveFunction{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("expected Ready=True after config recovered, got %+v", ready)
	}
}

func TestNeverSyncedResourcesDeleteWithoutCallingOpenObserve(t *testing.T) {
	now := metav1.Now()
	deleting := func(name, finalizer string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "ns", Finalizers: []string{finalizer}, DeletionTimestamp: &now}
	}
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: deleting("fn", functionFinalizer),
		Spec:       o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Function: "."},
	}
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: deleting("dest", destinationFinalizer),
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "dest",
			Type: "http", URL: "https://example.com/hook", Template: "tmpl"},
	}
	k8s, calls := configFixture(t, metav1.ConditionTrue, fn, dest)
	ctx := context.Background()

	if _, err := (&FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(ctx,
		ctrl.Request{NamespacedName: types.NamespacedName{Name: "fn", Namespace: "ns"}}); err != nil {
		t.Fatalf("function reconcile: %v", err)
	}
	if _, err := (&DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(ctx,
		ctrl.Request{NamespacedName: types.NamespacedName{Name: "dest", Namespace: "ns"}}); err != nil {
		t.Fatalf("destination reconcile: %v", err)
	}
	if n := atomic.LoadInt32(calls); n != 0 {
		t.Fatalf("expected no calls to OpenObserve for never-synced resources, got %d", n)
	}
	// With the finalizer removed the fake client completes the deletion
	if err := k8s.Get(ctx, types.NamespacedName{Name: "fn", Namespace: "ns"}, &o2operator.OpenObserveFunction{}); err == nil {
		t.Fatal("function still present: finalizer not removed")
	}
	if err := k8s.Get(ctx, types.NamespacedName{Name: "dest", Namespace: "ns"}, &o2operator.OpenObserveDestination{}); err == nil {
		t.Fatal("destination still present: finalizer not removed")
	}
}

func TestConfigReadyForAnEarlierGenerationDoesNotAuthorizeWrites(t *testing.T) {
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns"},
		Spec:       o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Function: "."},
	}
	k8s, calls := configFixture(t, metav1.ConditionTrue, fn)
	ctx := context.Background()
	cfgKey := types.NamespacedName{Name: "o2", Namespace: "ns"}
	config := &o2operator.OpenObserveConfig{}
	if err := k8s.Get(ctx, cfgKey, config); err != nil {
		t.Fatal(err)
	}
	// Validated a moment ago at generation 1; the spec has since moved to generation 2.
	config.Generation = 2
	config.Status.ObservedGeneration = 1
	config.Status.Conditions[0].ObservedGeneration = 1
	config.Status.LastValidationTime = &metav1.Time{Time: time.Now()}
	if err := k8s.Update(ctx, config); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Status().Update(ctx, config); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Get(ctx, cfgKey, config); err != nil || config.Generation != 2 {
		t.Fatalf("fixture: generation = %d, err = %v", config.Generation, err)
	}

	r := &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "fn", Namespace: "ns"}})
	if err == nil || !strings.Contains(err.Error(), "is not ready") || atomic.LoadInt32(calls) != 0 {
		t.Fatalf("a Ready condition from generation 1 must not authorize writes at generation 2: err = %v, calls = %d", err, atomic.LoadInt32(calls))
	}

	cr := &OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := cr.Reconcile(ctx, ctrl.Request{NamespacedName: cfgKey}); err != nil {
		t.Fatalf("config reconcile: %v", err)
	}
	if atomic.LoadInt32(calls) == 0 {
		t.Fatal("a changed Config must be validated at once, not after the cooldown")
	}
	_ = k8s.Get(ctx, cfgKey, config)
	if ready := meta.FindStatusCondition(config.Status.Conditions, "Ready"); ready == nil || ready.ObservedGeneration != 2 {
		t.Fatalf("Ready must describe generation 2 after validation, got %+v", ready)
	}
}
