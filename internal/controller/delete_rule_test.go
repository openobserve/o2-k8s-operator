package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// deleteKind is one kind the finalizer rule covers: a synced object, the route its delete sends, and the routes it reads first.
type deleteKind struct {
	name       string
	obj        func() client.Object
	deletePath string
	reads      map[string]http.HandlerFunc
	reconciler func(client.Client) reconcile.Reconciler
}

// deleteKinds are the kinds with their own delete paths, and one kind of the shared remoteDelete path.
func deleteKinds() []deleteKind {
	return []deleteKind{
		{name: "alert", deletePath: "/api/v2/default/alerts/A1",
			reads: map[string]http.HandlerFunc{"GET /api/v2/default/alerts": answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`)},
			obj:   func() client.Object { return syncedAlert("") },
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &AlertReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "alerttemplate", deletePath: "/api/default/alerts/templates/t1",
			obj: func() client.Object {
				return &o2operator.OpenObserveAlertTemplate{
					ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns", Generation: 1, Finalizers: []string{alertTemplateFinalizer}},
					Spec: o2operator.OpenObserveAlertTemplateSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "t1", Title: "t",
						Body: "{}", Type: "http"},
					Status: o2operator.OpenObserveAlertTemplateStatus{Organization: "default", ObservedGeneration: 1}}
			},
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &AlertTemplateReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "function", deletePath: "/api/default/functions/fn",
			obj: func() client.Object {
				return &o2operator.OpenObserveFunction{
					ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns", Generation: 1, Finalizers: []string{functionFinalizer}},
					Spec:       o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Function: "."},
					Status:     o2operator.OpenObserveFunctionStatus{OpenObserveFunctionID: "fn", Organization: "default", ObservedGeneration: 1}}
			},
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &FunctionReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "dashboard", deletePath: "/api/default/dashboards/D1",
			reads: map[string]http.HandlerFunc{
				"GET /api/default/dashboards": answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"T"}]}`)},
			obj: func() client.Object { return syncedDashboard("") },
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &DashboardReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "pipeline", deletePath: "/api/default/pipelines/P1",
			reads: map[string]http.HandlerFunc{"GET /api/default/pipelines": answer(`{"list":[{"pipeline_id":"P1","name":"p1"}]}`)},
			obj: func() client.Object {
				return &o2operator.OpenObservePipeline{
					ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns", Generation: 1, Finalizers: []string{pipelineFinalizer}},
					Spec:       o2operator.OpenObservePipelineSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "p1"},
					Status:     o2operator.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default", ObservedGeneration: 1}}
			},
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &PipelineReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "destination", deletePath: "/api/default/alerts/destinations/d1",
			obj: func() client.Object {
				return &o2operator.OpenObserveDestination{
					ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
					Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "d1", Type: "http",
						URL: "https://example.com/hook", Template: "tmpl"},
					Status: o2operator.OpenObserveDestinationStatus{Organization: "default", ObservedGeneration: 1}}
			},
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &DestinationReconciler{Client: c, Scheme: c.Scheme()}
			}},
		{name: "anomalyalert (shared path)", deletePath: "/api/default/anomaly_detection/AN1",
			reads: map[string]http.HandlerFunc{"GET /api/default/anomaly_detection": reply(http.StatusServiceUnavailable, `busy`)},
			obj: func() client.Object {
				a := newAnomaly()
				a.Status = o2operator.OpenObserveAnomalyAlertStatus{AnomalyID: "AN1", Organization: "default"}
				return a
			},
			reconciler: func(c client.Client) reconcile.Reconciler {
				return &AnomalyAlertReconciler{Client: c, Scheme: c.Scheme()}
			}},
	}
}

// readyOfObject is the Ready condition of any kind deleteKinds covers.
func readyOfObject(obj client.Object) *metav1.Condition {
	var conds []metav1.Condition
	switch o := obj.(type) {
	case *o2operator.OpenObserveAlert:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveAlertTemplate:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveFunction:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveDashboard:
		conds = o.Status.Conditions
	case *o2operator.OpenObservePipeline:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveDestination:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveAnomalyAlert:
		conds = o.Status.Conditions
	}
	return meta.FindStatusCondition(conds, "Ready")
}

// deleteFixture is kind's synced object on a fake server whose delete route answers status, with the object deleted.
func deleteFixture(t *testing.T, kind deleteKind, status int) (client.Client, *driftO2, client.Object, reconcile.Reconciler) {
	t.Helper()
	handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody), "DELETE " + kind.deletePath: reply(status, `{"message":"no"}`)}
	for k, h := range kind.reads {
		handlers[k] = h
	}
	obj := kind.obj()
	k8s, o2 := driftFixture(t, handlers, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	return k8s, o2, obj, kind.reconciler(k8s)
}

// finalizerKept reports whether obj still exists, which the fake client allows only while a finalizer holds it.
func finalizerKept(t *testing.T, k8s client.Client, obj client.Object) bool {
	t.Helper()
	err := k8s.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestEveryKindKeepsItsFinalizerOnATemporaryDeleteError(t *testing.T) {
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			k8s, o2, obj, r := deleteFixture(t, kind, http.StatusServiceUnavailable)
			// Earlier releases gave up after three attempts; the rule never does.
			for i := 0; i < 4; i++ {
				res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
				if err == nil && res.RequeueAfter == 0 {
					t.Fatalf("attempt %d: a kept finalizer must be retried: %+v", i+1, res)
				}
			}
			if !finalizerKept(t, k8s, obj) {
				t.Fatal("a 503 must keep the finalizer")
			}
			if ready := readyOfObject(obj); ready == nil || ready.Reason != "DeleteFailed" {
				t.Fatalf("Ready = %+v, want DeleteFailed", ready)
			}
			if o2.count("DELETE", kind.deletePath) != 4 {
				t.Fatalf("every attempt sends the delete again, got %d", o2.count("DELETE", kind.deletePath))
			}
		})
	}
}

func TestEveryKindKeepsItsFinalizerOnARefusedDelete(t *testing.T) {
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			k8s, _, obj, r := deleteFixture(t, kind, http.StatusForbidden)
			res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) {
				t.Fatal("a 403 must keep the finalizer; only a person releases it")
			}
			ready := readyOfObject(obj)
			if ready == nil || ready.Reason != "DeleteRefused" || ready.Status != metav1.ConditionFalse {
				t.Fatalf("Ready = %+v, want DeleteRefused", ready)
			}
			if res.RequeueAfter == 0 && kind.name != "anomalyalert (shared path)" {
				t.Fatalf("a refusal is tried again later: %+v", res)
			}
		})
	}
}

func TestEveryKindReleasesItsFinalizerWhenTheObjectIsGone(t *testing.T) {
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			k8s, _, obj, r := deleteFixture(t, kind, http.StatusNotFound)
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)}); err != nil {
				t.Fatal(err)
			}
			if finalizerKept(t, k8s, obj) {
				t.Fatalf("a 404 means the object is gone, so the finalizer is released: %+v", readyOfObject(obj))
			}
		})
	}
}

// interceptedDelete is deleteFixture with reads of the cluster passed through funcs, and the reconciler built on them.
func interceptedDelete(t *testing.T, kind deleteKind, funcs interceptor.Funcs) (client.Client, *driftO2, client.Object, reconcile.Reconciler) {
	t.Helper()
	base, o2, obj, _ := deleteFixture(t, kind, http.StatusForbidden)
	k8s := interceptor.NewClient(base.(client.WithWatch), funcs)
	return k8s, o2, obj, kind.reconciler(k8s)
}

// recordFinalizerEvents captures the Warnings a released finalizer leaves for the rest of the test.
func recordFinalizerEvents(t *testing.T) *record.FakeRecorder {
	t.Helper()
	rec := record.NewFakeRecorder(10)
	SetFinalizerEvents(rec)
	t.Cleanup(func() { SetFinalizerEvents(nil) })
	return rec
}

func TestEveryKindWaitsForAConfigOrSecretThatMayRecover(t *testing.T) {
	forbidden := interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.Secret); ok && key.Name == "creds" {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "creds", errors.New("RBAC"))
		}
		return c.Get(ctx, key, obj, opts...)
	}}
	for _, kind := range deleteKinds() {
		t.Run(kind.name+"/Config not ready", func(t *testing.T) {
			k8s, o2, obj, r := deleteFixture(t, kind, http.StatusOK)
			setConfigReady(t, k8s, metav1.ConditionFalse)
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) || o2.count("DELETE", kind.deletePath) != 0 {
				t.Fatal("an unready Config keeps the finalizer and sends nothing")
			}
		})
		t.Run(kind.name+"/credentials Secret unreadable", func(t *testing.T) {
			k8s, o2, obj, r := interceptedDelete(t, kind, forbidden)
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) || o2.count("DELETE", kind.deletePath) != 0 {
				t.Fatal("a Secret that exists but cannot be read keeps the finalizer")
			}
		})
	}
}

func TestEveryKindReleasesItsFinalizerWhenItsSecretIsDeleted(t *testing.T) {
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			events := recordFinalizerEvents(t)
			k8s, o2, obj, r := deleteFixture(t, kind, http.StatusOK)
			if err := k8s.Delete(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}}); err != nil {
				t.Fatal(err)
			}
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if finalizerKept(t, k8s, obj) || o2.count("DELETE", kind.deletePath) != 0 {
				t.Fatal("a credentials Secret deleted for good releases the finalizer without a delete")
			}
			if e := <-events.Events; !strings.Contains(e, "Warning "+o2operator.ReasonLeftInOpenObserve) || !strings.Contains(e, "is left there") {
				t.Fatalf("a Warning names what is left in OpenObserve: %s", e)
			}
		})
	}
}

func TestEveryKindReleasesItsFinalizerWhileItsNamespaceIsDeleted(t *testing.T) {
	deleting := interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if nl, ok := list.(*corev1.NamespaceList); ok {
			now := metav1.Now()
			nl.Items = []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "ns", DeletionTimestamp: &now}}}
			return nil
		}
		return c.List(ctx, list, opts...)
	}}
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			events := recordFinalizerEvents(t)
			k8s, o2, obj, r := interceptedDelete(t, kind, deleting)
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if finalizerKept(t, k8s, obj) {
				t.Fatal("a refused delete in a namespace being deleted releases the finalizer, so the namespace can go")
			}
			if o2.count("DELETE", kind.deletePath) != 1 {
				t.Fatal("the delete is still tried first")
			}
			if e := <-events.Events; !strings.Contains(e, "namespace ns is being deleted") {
				t.Fatalf("the Warning says why the object is left: %s", e)
			}
		})
	}
}

func TestARepeatedDeleteFailureIsNotWrittenAgain(t *testing.T) {
	// F1: the same failure again leaves the status, so the write cannot re-queue the object ahead of its backoff.
	for _, kind := range deleteKinds()[:6] {
		t.Run(kind.name, func(t *testing.T) {
			k8s, _, obj, r := deleteFixture(t, kind, http.StatusForbidden)
			key := client.ObjectKeyFromObject(obj)
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
			_ = k8s.Get(context.Background(), key, obj)
			before := obj.GetResourceVersion()
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
			_ = k8s.Get(context.Background(), key, obj)
			if obj.GetResourceVersion() != before {
				t.Fatalf("an unchanged failure rewrote the status: %s -> %s", before, obj.GetResourceVersion())
			}
		})
	}
	old := &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1"}}
	now := metav1.Now()
	deleting := old.DeepCopy()
	deleting.DeletionTimestamp = &now
	again := deleting.DeepCopy()
	again.ResourceVersion = "2"
	if !deletingUpdates.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: deleting}) ||
		deletingUpdates.Update(event.UpdateEvent{ObjectOld: deleting, ObjectNew: again}) {
		t.Fatal("the update that starts a deletion is reconciled; later updates of the deleting object are not")
	}
}

func TestDeleteWithAnUnresolvedOrganizationKeepsTheFinalizer(t *testing.T) {
	// F6: guessing the identifier from the name could answer 404 for an object that is still there.
	for _, kind := range []deleteKind{deleteKinds()[0], deleteKinds()[4]} {
		t.Run(kind.name, func(t *testing.T) {
			obj := kind.obj()
			switch o := obj.(type) {
			case *o2operator.OpenObserveAlert:
				o.Status.Organization, o.Spec.Org = "", "Team A"
			case *o2operator.OpenObservePipeline:
				o.Status.Organization, o.Spec.Org = "", "Team A"
			}
			handlers := map[string]http.HandlerFunc{"GET /api/organizations": reply(http.StatusServiceUnavailable, "busy"),
				"DELETE /api/v2/Team A/alerts/A1": answer(`{}`)}
			k8s, o2 := driftFixture(t, handlers, obj)
			if err := k8s.Delete(context.Background(), obj); err != nil {
				t.Fatal(err)
			}
			res, err := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if res.RequeueAfter != deleteTemporaryRetry || !finalizerKept(t, k8s, obj) || len(o2.find("DELETE", "/api/v2/Team A/alerts/A1")) != 0 {
				t.Fatalf("a failed organization lookup keeps the finalizer and is retried: %v %+v", err, res)
			}
		})
	}
}

func TestTemporaryClassifiesByTypeAndStatus(t *testing.T) {
	gr := schema.GroupResource{Resource: "secrets"}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"503 reply", fmt.Errorf("wrapped: %w", &openobserve.APIError{Code: http.StatusServiceUnavailable}), true},
		{"429 reply", &openobserve.APIError{Code: http.StatusTooManyRequests}, true},
		{"403 reply", &openobserve.APIError{Code: http.StatusForbidden}, false},
		{"text that only mentions a 500", errors.New("API error (status 500): copied from somewhere"), false},
		{"reply cut short", &openobserve.ReplyReadError{Method: "POST", Path: "/x", Status: 200, Err: io.ErrUnexpectedEOF}, true},
		{"connection reset", fmt.Errorf("send: %w", syscall.ECONNRESET), true},
		{"deadline", context.DeadlineExceeded, true},
		{"redirect refused", fmt.Errorf("x: %w", openobserve.ErrRedirect), false},
		{"API server timeout", apierrors.NewTimeoutError("slow", 1), true},
		{"API server forbidden", apierrors.NewForbidden(gr, "creds", errors.New("RBAC")), false},
		{"Config not ready", fmt.Errorf("OpenObserveConfig 'o2' %w", errConfigNotReady), true},
		{"Config gone", &deleteRuleMarked{configref.ErrConfigNotFound}, false},
		{"Secret unreadable", &deleteRuleMarked{configref.ErrUnreadable}, true},
		{"host unreachable", fmt.Errorf("dial: %w", syscall.EHOSTUNREACH), true},
		{"DNS failure", &net.DNSError{Err: "no such host", Name: "o2"}, true},
		{"dial refused", &net.OpError{Op: "dial", Err: errors.New("connect")}, true},
	} {
		if got := temporary(tc.err); got != tc.want {
			t.Errorf("%s: temporary = %v, want %v", tc.name, got, tc.want)
		}
	}
	if !keepForDelete(errors.New("anything")) || keepForDelete(nil) || keepForDelete(&deleteRuleMarked{configref.ErrConfigNotFound}) ||
		keepForDelete(&deleteRuleMarked{configref.ErrSecretNotFound}) || !keepForDelete(&deleteRuleMarked{configref.ErrUnreadable}) {
		t.Fatal("only a Config or Secret that is gone lets a failed connection release the finalizer")
	}
	if res, err := deleteRetry(&openobserve.APIError{Code: http.StatusForbidden}); err != nil || res.RequeueAfter != deleteRefusedRetry {
		t.Fatalf("a refusal is retried every %v: %+v %v", deleteRefusedRetry, res, err)
	}
	if res, err := deleteRetry(&openobserve.APIError{Code: http.StatusBadGateway}); err != nil || res.RequeueAfter != deleteTemporaryRetry {
		t.Fatalf("a temporary error is retried every %v: %+v %v", deleteTemporaryRetry, res, err)
	}
}

func TestConfigrefMarksAGoneConfigApartFromAnUnreadableSecret(t *testing.T) {
	k8s, _ := driftFixture(t, nil)
	if err := k8s.Delete(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := connectOrg(context.Background(), k8s, o2operator.ConfigReference{Name: "o2"}, "ns", "")
	if !configref.IsSecretNotFound(err) || configref.IsUnreadable(err) || configref.IsConfigNotFound(err) || keepForDelete(err) {
		t.Fatalf("a missing credentials Secret is marked as gone, which releases a finalizer: %v", err)
	}
	_, _, _, err = connectOrg(context.Background(), k8s, o2operator.ConfigReference{Name: "absent"}, "ns", "")
	if !configref.IsConfigNotFound(err) || !apierrors.IsNotFound(err) {
		t.Fatalf("a missing Config is marked as gone and stays a NotFound: %v", err)
	}
}

// deleteRuleMarked is an error that matches mark, as configref's marked errors do.
type deleteRuleMarked struct{ mark error }

func (e *deleteRuleMarked) Error() string { return e.mark.Error() }

func (e *deleteRuleMarked) Is(target error) bool { return target == e.mark }

// namespaceBeingDeleted lists namespace ns as being deleted and passes every other read through.
var namespaceBeingDeleted = interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
	if nl, ok := list.(*corev1.NamespaceList); ok {
		now := metav1.Now()
		nl.Items = []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "ns", DeletionTimestamp: &now}}}
		return nil
	}
	return c.List(ctx, list, opts...)
}}

func TestEveryKindReleasesItsFinalizerWhenItsSecretIsDeletedAndTheConfigRevalidated(t *testing.T) {
	// R06: the Config controller marks the Config not ready once its Secret is gone; that must not hide the deleted Secret.
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			events := recordFinalizerEvents(t)
			k8s, o2, obj, r := deleteFixture(t, kind, http.StatusOK)
			if err := k8s.Delete(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}}); err != nil {
				t.Fatal(err)
			}
			setConfigReady(t, k8s, metav1.ConditionFalse)
			_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if finalizerKept(t, k8s, obj) || o2.count("DELETE", kind.deletePath) != 0 {
				t.Fatal("a credentials Secret deleted for good releases the finalizer, whatever the Config's Ready says")
			}
			if e := <-events.Events; !strings.Contains(e, "Warning "+o2operator.ReasonLeftInOpenObserve) {
				t.Fatalf("a Warning names what is left in OpenObserve: %s", e)
			}
		})
	}
}

func TestEveryKindRetriesADeleteRefusedWhileInUse(t *testing.T) {
	// R07, F11, F23: nothing else enqueues an object being deleted, so an in-use refusal reports *InUse and retries every inUseRetry.
	for _, kind := range deleteKinds()[:6] {
		t.Run(kind.name, func(t *testing.T) {
			k8s, _, obj, r := deleteFixture(t, kind, http.StatusConflict)
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) || err != nil || res.RequeueAfter != inUseRetry {
				t.Fatalf("a 409 keeps the finalizer and is tried again after %v: %v %+v %+v", inUseRetry, err, res, readyOfObject(obj))
			}
			if ready := readyOfObject(obj); ready == nil || !strings.HasSuffix(ready.Reason, "InUse") {
				t.Fatalf("Ready names the in-use refusal: %+v", ready)
			}
		})
		t.Run(kind.name+"/namespace being deleted", func(t *testing.T) {
			// F18: a dependent deleted with the same namespace usually releases the object soon after, so it waits the grace.
			base, _, obj, _ := deleteFixture(t, kind, http.StatusConflict)
			k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
			res, _ := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) || res.RequeueAfter != inUseRetry {
				t.Fatalf("an in-use refusal keeps the finalizer within %v of the deletion: %+v", namespaceDeleteGrace, res)
			}
		})
	}
}

func TestAnInUseRefusalCountsAsPassingWithinTheNamespaceGrace(t *testing.T) {
	// F18: the release after the grace comes from the same rule as for temporary errors.
	conflict := &openobserve.APIError{Code: http.StatusConflict}
	if !inUse(conflict) || !inUse(errors.New("cannot delete destination: it is currently in use by alerts")) || inUse(&openobserve.APIError{Code: 403}) {
		t.Fatal("a typed 409 or the server's in-use text is an in-use refusal; a 403 is not")
	}
}

func TestLegacyAlertWhoseFolderCannotBeListedIsStillDeleted(t *testing.T) {
	// F20: a refused folder list must not stop a delete that a 404 could release.
	alert := syncedAlert("team")
	alert.Status.FolderID = ""
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"GET /api/v2/default/alerts":       reply(http.StatusForbidden, `{"message":"no"}`),
		"DELETE /api/v2/default/alerts/A1": reply(http.StatusNotFound, `{"message":"gone"}`)}, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r)
	if del := o2.find("DELETE", "/api/v2/default/alerts/A1"); len(del) != 1 || del[0].Query != "folder=default" || finalizerKept(t, k8s, alert) {
		t.Fatalf("the delete is sent to the default folder and its 404 releases the finalizer: %+v", del)
	}
}

func TestALeftObjectsEventCarriesNoReplyBody(t *testing.T) {
	// F21: some kinds put the reply before "(status N)", so the event is built from the typed status, not the text.
	events := recordFinalizerEvents(t)
	kind := deleteKinds()[5]
	obj := kind.obj()
	base, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: reply(http.StatusForbidden, `{"message":"REPLYBODY"}`)}, obj)
	if err := base.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if e := <-events.Events; strings.Contains(e, "REPLYBODY") || !strings.Contains(e, "status 403") {
		t.Fatalf("the Warning keeps the status and drops the reply: %s", e)
	}
	if got := eventCause(fmt.Errorf("x: %w", openobserve.ErrRedirect)).Error(); strings.Contains(got, "x:") {
		t.Fatalf("a redirect is reported without its target: %s", got)
	}
}

func TestFunctionDeleteOfA503ThatSaysNotFoundKeepsTheFinalizer(t *testing.T) {
	// R08: only a 404 status says the function is gone, never the reply's text.
	kind := deleteKinds()[2]
	obj := kind.obj()
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: reply(http.StatusServiceUnavailable, `upstream not found`)}, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if !finalizerKept(t, k8s, obj) {
		t.Fatal("a 503 keeps the finalizer whatever its text says")
	}
}

func TestFolderDeleteFailureFollowsTheFinalizerRule(t *testing.T) {
	// R09: a failed delete of an empty folder is a delete failure, not FolderNotEmpty, and a namespace being deleted releases it.
	handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody), "GET /api/default/dashboards": answer(`{"dashboards":[]}`),
		"DELETE /api/v2/default/folders/dashboards/F1": reply(http.StatusServiceUnavailable, `busy`)}
	k8s, _ := driftFixture(t, handlers, deletingFolder())
	got, _ := reconcileFolder(t, k8s)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "DeleteFailed" || len(got.Finalizers) != 1 {
		t.Fatalf("a 503 keeps the finalizer as DeleteFailed: %+v", ready)
	}
	events := recordFinalizerEvents(t)
	handlers["DELETE /api/v2/default/folders/dashboards/F1"] = reply(http.StatusForbidden, `no`)
	base, _ := driftFixture(t, handlers, deletingFolder())
	k8s = interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	if got, _ = reconcileFolder(t, k8s); len(got.Finalizers) != 0 {
		t.Fatal("a refused folder delete in a namespace being deleted releases the finalizer")
	}
	if e := <-events.Events; !strings.Contains(e, "Warning "+o2operator.ReasonLeftInOpenObserve) {
		t.Fatalf("a Warning names the folder left in OpenObserve: %s", e)
	}
}

func TestSharedPathRefusalIsRetriedOnTheRefusalSchedule(t *testing.T) {
	// R15: a refusal is shown and tried again every deleteRefusedRetry, not handed to the error backoff.
	kind := deleteKinds()[6]
	_, _, obj, r := deleteFixture(t, kind, http.StatusForbidden)
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if err != nil || res.RequeueAfter != deleteRefusedRetry {
		t.Fatalf("a 403 on the shared path is retried after %v: %v %+v", deleteRefusedRetry, err, res)
	}
}

func TestStatusPageDeleteRefusalIsDeleteRefused(t *testing.T) {
	// R16: the reason comes from the error, so a 403 is DeleteRefused and not a temporary DeleteFailed.
	h, page := deletingPage(t)
	h["DELETE /api/default/status_pages/P1"] = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, `{"message":"no"}`, http.StatusForbidden) }
	k8s, _ := driftFixture(t, h, page)
	got, res, err := reconcileStatusPage(t, k8s)
	if c := readyOf(got.Status.Conditions); c.Reason != "DeleteRefused" || err != nil || res.RequeueAfter != deleteRefusedRetry {
		t.Fatalf("a refused page delete is DeleteRefused and retried after %v: %v %+v %+v", deleteRefusedRetry, err, res, c)
	}
}

func TestATemporaryFailureInANamespaceBeingDeletedIsRetriedFirst(t *testing.T) {
	// F13: one 503 during a namespace deletion must not leave the object in OpenObserve for good.
	for _, kind := range deleteKinds() {
		t.Run(kind.name, func(t *testing.T) {
			base, _, obj, _ := deleteFixture(t, kind, http.StatusServiceUnavailable)
			k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
			_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) {
				t.Fatal("a temporary failure keeps the finalizer for a while even in a namespace being deleted")
			}
		})
	}
	started := metav1.NewTime(time.Now().Add(-namespaceDeleteGrace - time.Second))
	late := &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &started}}
	if withinNamespaceGrace(late, time.Now()) || !withinNamespaceGrace(&o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{
		DeletionTimestamp: &metav1.Time{Time: time.Now()}}}, time.Now()) {
		t.Fatalf("temporary failures are retried for %v from the object's deletion", namespaceDeleteGrace)
	}
}

func TestStatusPageLeftInADeletedNamespaceNamesNoRedirectTarget(t *testing.T) {
	// F14: a refused redirect's Location may carry a token, and events are readable by anyone who can list them.
	events := recordFinalizerEvents(t)
	h, page := deletingPage(t)
	h["DELETE /api/default/status_pages/P1"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example.com/login?token=SECRET", http.StatusFound)
	}
	base, _ := driftFixture(t, h, page)
	k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	_, _, _ = reconcileStatusPage(t, k8s)
	if e := <-events.Events; strings.Contains(e, "SECRET") || strings.Contains(e, "elsewhere") || !strings.Contains(e, o2operator.ReasonLeftInOpenObserve) {
		t.Fatalf("the Warning says the page is left without the redirect target: %s", e)
	}
}

func TestAnObjectLeftInADeletedNamespaceNamesNoRedirectTarget(t *testing.T) {
	// F14: the Warning carries the cause without a reply or a redirect target, for every kind.
	events := recordFinalizerEvents(t)
	kind := deleteKinds()[5]
	obj := kind.obj()
	base, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.example.com/login?token=SECRET", http.StatusFound)
		}}, obj)
	if err := base.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if e := <-events.Events; strings.Contains(e, "SECRET") || strings.Contains(e, "elsewhere") || !strings.Contains(e, o2operator.ReasonLeftInOpenObserve) {
		t.Fatalf("the Warning names what is left without the redirect target: %s", e)
	}
}
