package controller

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// quoted404 is a 503 whose body quotes a 404, as a proxy in front of OpenObserve may answer.
const quoted404 = `upstream route missing (status 404)`

func TestADeleteAnswered503QuotingA404KeepsTheFinalizer(t *testing.T) {
	// R01: only a 404 status says the object is gone, on every kind.
	for _, kind := range []deleteKind{deleteKinds()[1], deleteKinds()[5], deleteKinds()[6]} {
		t.Run(kind.name, func(t *testing.T) {
			obj := kind.obj()
			handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
				"DELETE " + kind.deletePath: reply(http.StatusServiceUnavailable, quoted404)}
			for k, h := range kind.reads {
				handlers[k] = h
			}
			if kind.name == "anomalyalert (shared path)" {
				handlers["GET /api/default/anomaly_detection"] = reply(http.StatusServiceUnavailable, quoted404)
			}
			k8s, _ := driftFixture(t, handlers, obj)
			if err := k8s.Delete(context.Background(), obj); err != nil {
				t.Fatal(err)
			}
			_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if !finalizerKept(t, k8s, obj) {
				t.Fatal("a 503 keeps the finalizer whatever its text quotes")
			}
		})
	}
}

func TestADestinationLookupAnswered503QuotingA404CreatesNothing(t *testing.T) {
	// R01: a failed lookup is not absence, so nothing is created.
	h := (&destinationServer{}).handlers()
	h["GET /api/default/alerts/destinations/d1"] = reply(http.StatusServiceUnavailable, quoted404)
	k8s, o2 := driftFixture(t, h, plainDestination())
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || o2.count("POST", "/api/default/alerts/destinations") != 0 || readyOf(got.Status.Conditions).Reason != "CheckFailed" {
		t.Fatalf("a 503 lookup is retried and creates nothing: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestAFunctionWhoseDependencyLookupIsCutShortIsNotDeleted(t *testing.T) {
	// R02: a dependency list that never arrived may list a live pipeline, so the delete waits for a complete answer.
	kind := deleteKinds()[2]
	obj := kind.obj()
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"GET /api/default/functions/fn": cutShort(http.StatusOK), "DELETE " + kind.deletePath: answer(`{}`)}, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if !finalizerKept(t, k8s, obj) || o2.count("DELETE", kind.deletePath) != 0 {
		t.Fatal("a cut-short dependency lookup keeps the finalizer and sends no delete")
	}
}

func TestABindingWhoseCleanupIsRefusedReportsIt(t *testing.T) {
	// R04, F30: a refused cleanup is DeleteRefused on Ready and retried on the refusal schedule.
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	b := &o2operator.PrometheusRuleBinding{}
	_ = h.k8s.Get(context.Background(), h.binding, b)
	_ = h.k8s.Delete(context.Background(), b)
	h.o2.refuseAlertList = true
	res, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding})
	_ = h.k8s.Get(context.Background(), h.binding, b)
	ready := meta.FindStatusCondition(b.Status.Conditions, "Ready")
	if err != nil || res.RequeueAfter != deleteRefusedRetry || ready == nil || ready.Reason != "DeleteRefused" || len(b.Finalizers) == 0 {
		t.Fatalf("a refused cleanup keeps the finalizer, shows DeleteRefused and waits %v: %v %+v %+v", deleteRefusedRetry, err, res, ready)
	}
}

func TestAFunctionAssociatedWithStreamsWaitsTheNamespaceGrace(t *testing.T) {
	// R07: the server's "associated with streams" refusal is an in-use refusal.
	kind := deleteKinds()[2]
	obj := kind.obj()
	base, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: reply(http.StatusBadRequest, `function is associated with streams: app`)}, obj)
	if err := base.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	res, _ := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if !finalizerKept(t, base, obj) || res.RequeueAfter != inUseRetry {
		t.Fatalf("inside the grace the function keeps its finalizer and is retried after %v: %+v", inUseRetry, res)
	}
}

func TestADestination503QuotingA409IsATemporaryFailure(t *testing.T) {
	// R07: a typed 503 is temporary, whatever its text quotes.
	kind := deleteKinds()[5]
	obj := kind.obj()
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: reply(http.StatusServiceUnavailable, `upstream said (status 409)`)}, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	res, _ := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	kept := finalizerKept(t, k8s, obj)
	if ready := readyOfObject(obj); !kept || res.RequeueAfter != deleteTemporaryRetry || ready == nil || ready.Reason != "DeleteFailed" {
		t.Fatalf("a 503 is DeleteFailed and retried after %v: %+v %+v", deleteTemporaryRetry, res, ready)
	}
}

func TestAFolderDeleteRefusalIsClassifiedBeforeTheNamespaceRule(t *testing.T) {
	// R08: a 400 "not empty" is in use and waits the grace; a 403 on an empty folder is a plain refusal.
	handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody), "GET /api/default/dashboards": answer(`{"dashboards":[]}`),
		"DELETE /api/v2/default/folders/dashboards/F1": reply(http.StatusBadRequest, `{"message":"Folder is not empty"}`)}
	base, _ := driftFixture(t, handlers, deletingFolder())
	got, _ := reconcileFolder(t, interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted))
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); len(got.Finalizers) != 1 || ready == nil || ready.Reason != "FolderNotEmpty" {
		t.Fatalf("a non-empty refusal keeps the finalizer inside the grace: %+v", ready)
	}
	handlers["DELETE /api/v2/default/folders/dashboards/F1"] = reply(http.StatusForbidden, `{"message":"Permission denied"}`)
	k8s, _ := driftFixture(t, handlers, deletingFolder())
	r := &FolderReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: folderKey})
	got = &o2operator.OpenObserveFolder{}
	_ = k8s.Get(context.Background(), folderKey, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "DeleteRefused" || res.RequeueAfter != deleteRefusedRetry {
		t.Fatalf("a 403 on an empty folder is DeleteRefused, retried after %v: %+v %+v", deleteRefusedRetry, ready, res)
	}
}

func TestAStatusPageSyntheticLookupAnswered503IsNotSyntheticsDisabled(t *testing.T) {
	// R09: only a real 404 from the synthetics route is the feature switched off.
	h, _ := pageHandlers(nil)
	h["GET /api/default/synthetics/K1"] = reply(http.StatusServiceUnavailable, quoted404)
	k8s, _ := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, _ := reconcileStatusPage(t, k8s)
	if c := readyOf(got.Status.Conditions); c.Reason == "SyntheticsDisabled" {
		t.Fatalf("a 503 is not SyntheticsDisabled: %+v", c)
	}
}

func TestRepeatedDeleteFailuresOfMoreKindsAreWrittenOnce(t *testing.T) {
	// R12: a StatusPage, Stream or Folder failing the same way again sends no status write.
	pageHandlers, page := deletingPage(t)
	pageHandlers["DELETE /api/default/status_pages/P1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"no"}`, http.StatusForbidden)
	}
	for name, tc := range map[string]struct {
		obj      client.Object
		handlers map[string]http.HandlerFunc
		r        func(client.Client) reconciler
	}{
		"status page": {page, pageHandlers, func(c client.Client) reconciler { return &StatusPageReconciler{Client: c, Scheme: c.Scheme()} }},
		"stream": {deletingStream("Delete"), map[string]http.HandlerFunc{"GET " + streamSchemaPath: answer(`{"name":"app_logs","settings":{}}`),
			"DELETE /api/default/streams/app_logs": reply(http.StatusForbidden, `denied`)},
			func(c client.Client) reconciler { return &StreamReconciler{Client: c, Scheme: c.Scheme()} }},
		"folder not empty": {deletingFolder(), map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
			"GET /api/default/dashboards": answer(`{"dashboards":[{"dashboard_id":"D1","title":"x"}]}`)},
			func(c client.Client) reconciler { return &FolderReconciler{Client: c, Scheme: c.Scheme()} }},
	} {
		base, _ := driftFixture(t, tc.handlers, tc.obj)
		k8s, writes := statusWrites(base)
		key := types.NamespacedName{Namespace: tc.obj.GetNamespace(), Name: tc.obj.GetName()}
		for i := 0; i < 2; i++ {
			_, _ = tc.r(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
		}
		if *writes != 1 {
			t.Errorf("%s: two identical failures wrote the status %d times, want 1", name, *writes)
		}
	}
}

// reconciler is what the tests of several kinds run.
type reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}
