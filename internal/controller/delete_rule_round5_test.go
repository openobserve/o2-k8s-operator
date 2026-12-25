package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// pastTheGrace lists namespace ns as being deleted and makes every object being deleted read as deleted longer ago
// than namespaceDeleteGrace.
var pastTheGrace = interceptor.Funcs{
	List: namespaceBeingDeleted.List,
	Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, obj, opts...); err != nil {
			return err
		}
		if ts := obj.GetDeletionTimestamp(); ts != nil {
			old := metav1.NewTime(time.Now().Add(-namespaceDeleteGrace - time.Minute))
			obj.SetDeletionTimestamp(&old)
		}
		return nil
	},
	Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		restoreDeletion(ctx, c, obj)
		return c.Update(ctx, obj, opts...)
	},
	SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		restoreDeletion(ctx, c, obj)
		return c.SubResource(sub).Update(ctx, obj, opts...)
	},
}

// restoreDeletion puts back the stored deletionTimestamp pastTheGrace aged, which the API server keeps immutable.
func restoreDeletion(ctx context.Context, c client.Reader, obj client.Object) {
	stored := obj.DeepCopyObject().(client.Object)
	if c.Get(ctx, client.ObjectKeyFromObject(obj), stored) == nil {
		obj.SetDeletionTimestamp(stored.GetDeletionTimestamp())
	}
}

// statusWrites counts the status writes made through the returned client.
func statusWrites(base client.Client) (client.Client, *int) {
	n := 0
	return interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			n++
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}}), &n
}

func TestAnInUseRefusalIsReleasedOnceTheNamespaceGraceHasPassed(t *testing.T) {
	// F27: the grace bounds the wait; without it an in-use object would hold its namespace for good.
	for _, kind := range deleteKinds()[:6] {
		t.Run(kind.name, func(t *testing.T) {
			events := recordFinalizerEvents(t)
			base, _, obj, _ := deleteFixture(t, kind, http.StatusConflict)
			k8s := interceptor.NewClient(base.(client.WithWatch), pastTheGrace)
			_, err := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if finalizerKept(t, base, obj) {
				t.Fatalf("an in-use refusal past the grace releases the finalizer: %v", err)
			}
			if e := <-events.Events; !strings.Contains(e, o2operator.ReasonLeftInOpenObserve) {
				t.Fatalf("a Warning names what is left: %s", e)
			}
		})
	}
}

func TestASharedPathInUseRefusalIsRetriedWithinTheGrace(t *testing.T) {
	// F24: a 409 on the shared path is retried inside the namespace grace, not after the 5-minute refusal schedule.
	_, _, obj, r := deleteFixture(t, deleteKinds()[6], http.StatusConflict)
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if err != nil || res.RequeueAfter == 0 || res.RequeueAfter > inUseRetry {
		t.Fatalf("a shared-path 409 is retried within %v: %v %+v", inUseRetry, err, res)
	}
}

func TestARepeatedInUseRefusalIsWrittenOnce(t *testing.T) {
	// R14: the same in-use refusal again sends no status write.
	for _, kind := range deleteKinds()[:6] {
		t.Run(kind.name, func(t *testing.T) {
			base, _, obj, _ := deleteFixture(t, kind, http.StatusConflict)
			k8s, writes := statusWrites(base)
			r := kind.reconciler(k8s)
			for i := 0; i < 2; i++ {
				_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			}
			if *writes != 1 {
				t.Fatalf("two identical 409s wrote the status %d times, want 1", *writes)
			}
		})
	}
}

func TestPipelineDeleteOfA503QuotingA404KeepsTheFinalizer(t *testing.T) {
	// R06: only a 404 status says the pipeline is gone.
	kind := deleteKinds()[4]
	obj := kind.obj()
	handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE " + kind.deletePath: reply(http.StatusServiceUnavailable, `upstream route missing (status 404)`)}
	for k, h := range kind.reads {
		handlers[k] = h
	}
	k8s, _ := driftFixture(t, handlers, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	_, _ = kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if !finalizerKept(t, k8s, obj) {
		t.Fatal("a 503 keeps the finalizer whatever its text says")
	}
}

func TestFolderDeleteUsesTheRecordedOrganization(t *testing.T) {
	// R02: the folder is deleted where it was written, not in the organization the Config or spec names now.
	f := deletingFolder()
	f.Spec.Org, f.Status.Organization = "two", "default"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(twoOrgs),
		"GET /api/default/dashboards": answer(`{"dashboards":[]}`), "GET /api/two/dashboards": answer(`{"dashboards":[]}`),
		"DELETE /api/v2/default/folders/dashboards/F1": answer(`{}`), "DELETE /api/v2/two/folders/dashboards/F1": answer(`{}`)}, f)
	_, _ = reconcileFolder(t, k8s)
	if o2.count("DELETE", "/api/v2/default/folders/dashboards/F1") != 1 || o2.count("DELETE", "/api/v2/two/folders/dashboards/F1") != 0 {
		t.Fatalf("the delete goes to the recorded organization: %+v", o2.calls)
	}
}

func TestANonEmptyFolderFollowsTheNamespaceGrace(t *testing.T) {
	// R03: confirmed contents are an in-use refusal, so a namespace being deleted waits the grace and then goes.
	handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"GET /api/default/dashboards": answer(`{"dashboards":[{"dashboard_id":"D1","title":"x"}]}`)}
	base, _ := driftFixture(t, handlers, deletingFolder())
	got, _ := reconcileFolder(t, interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted))
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); len(got.Finalizers) != 1 || ready == nil || ready.Reason != "FolderNotEmpty" {
		t.Fatalf("inside the grace a non-empty folder keeps its finalizer: %+v", ready)
	}
	events := recordFinalizerEvents(t)
	base, o2 := driftFixture(t, handlers, deletingFolder())
	r := &FolderReconciler{Client: interceptor.NewClient(base.(client.WithWatch), pastTheGrace), Scheme: base.Scheme()}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: folderKey})
	if finalizerKept(t, base, deletingFolder()) || o2.count("DELETE", "/api/v2/default/folders/dashboards/F1") != 0 {
		t.Fatal("past the grace the finalizer goes and the non-empty folder is left, not deleted")
	}
	if e := <-events.Events; !strings.Contains(e, o2operator.ReasonLeftInOpenObserve) {
		t.Fatalf("a Warning names the folder left: %s", e)
	}
}

func TestARegexPatternInUseWaitsTheNamespaceGrace(t *testing.T) {
	// R11: the server's "associated with" refusal is an in-use refusal on the shared path too.
	p := newRegexPattern()
	now := metav1.Now()
	p.DeletionTimestamp = &now
	p.Status = o2operator.OpenObserveRegexPatternStatus{PatternID: "P1", Organization: "default"}
	base, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"DELETE /api/default/re_patterns/P1": reply(400, `{"code":400,"message":"Cannot delete pattern, associated with [\"default/logs/app:message\"]"}`)}, p)
	k8s := interceptor.NewClient(base.(client.WithWatch), namespaceBeingDeleted)
	got := &o2operator.OpenObserveRegexPattern{}
	if ready := reconcileOnce(t, k8s, &RegexPatternReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "PatternInUse" {
		t.Fatalf("inside the grace the pattern keeps its finalizer as PatternInUse: %+v", ready)
	}
}

func TestSavedViewStreamAndFolderRefusalsFollowTheRefusalSchedule(t *testing.T) {
	// R12: a refusal is shown and retried every deleteRefusedRetry with no error, as on every other path.
	view := newSavedView(false, "V1")
	now := metav1.Now()
	view.DeletionTimestamp, view.Status.Organization = &now, "default"
	folder := deletingFolder()
	for name, tc := range map[string]struct {
		obj      client.Object
		handlers map[string]http.HandlerFunc
		r        func(client.Client) interface {
			Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
		}
	}{
		"saved view": {view, map[string]http.HandlerFunc{"DELETE /api/default/savedviews/V1": reply(http.StatusForbidden, `denied`)},
			func(c client.Client) interface {
				Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
			} {
				return &SavedViewReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"stream": {deletingStream("Delete"), map[string]http.HandlerFunc{"GET " + streamSchemaPath: answer(`{"name":"app_logs","settings":{}}`),
			"DELETE /api/default/streams/app_logs": reply(http.StatusForbidden, `denied`)},
			func(c client.Client) interface {
				Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
			} {
				return &StreamReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"folder count": {folder, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody), "GET /api/default/dashboards": reply(http.StatusForbidden, `denied`)},
			func(c client.Client) interface {
				Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
			} {
				return &FolderReconciler{Client: c, Scheme: c.Scheme()}
			}},
	} {
		k8s, _ := driftFixture(t, tc.handlers, tc.obj)
		res, err := tc.r(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tc.obj)})
		if err != nil || res.RequeueAfter != deleteRefusedRetry || !finalizerKept(t, k8s, tc.obj) {
			t.Errorf("%s: a 403 keeps the finalizer and is retried after %v with no error: %v %+v", name, deleteRefusedRetry, err, res)
		}
	}
}

func TestBindingDeletionFollowsTheNamespaceGrace(t *testing.T) {
	// R13: the binding's cleanup uses the same finalizer rule as every other kind.
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	config := &o2operator.OpenObserveConfig{}
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "o2"}, config)
	config.Status.Conditions[0].Status = metav1.ConditionFalse
	if err := h.k8s.Status().Update(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	b := &o2operator.PrometheusRuleBinding{}
	_ = h.k8s.Get(context.Background(), h.binding, b)
	_ = h.k8s.Delete(context.Background(), b)
	aged := pastTheGrace
	aged.List = func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if nl, ok := list.(*corev1.NamespaceList); ok {
			now := metav1.Now()
			nl.Items = []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "observability", DeletionTimestamp: &now}}}
			return nil
		}
		return c.List(ctx, list, opts...)
	}
	h.r.Client = interceptor.NewClient(h.k8s.(client.WithWatch), aged)
	_, _ = h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding})
	if err := h.k8s.Get(context.Background(), h.binding, b); err == nil && len(b.Finalizers) != 0 {
		t.Fatal("a binding whose cleanup cannot run past the namespace grace releases its finalizer")
	}
}

func TestDeleteWithAnUnresolvedOrganizationSendsNothingToTheName(t *testing.T) {
	// R15: a guessed organization would find the pipeline by its recorded ID, so no request may reach it.
	kind := deleteKinds()[4]
	obj := kind.obj().(*o2operator.OpenObservePipeline)
	obj.Status.Organization, obj.Spec.Org = "", "Team A"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": reply(http.StatusServiceUnavailable, "busy"),
		"GET /api/Team A/pipelines":       answer(`{"list":[{"pipeline_id":"P1","name":"p1"}]}`),
		"DELETE /api/Team A/pipelines/P1": answer(`{}`)}, obj)
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	res, err := kind.reconciler(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if res.RequeueAfter != deleteTemporaryRetry || !finalizerKept(t, k8s, obj) || o2.count("GET", "/api/Team A/pipelines") != 0 ||
		o2.count("DELETE", "/api/Team A/pipelines/P1") != 0 {
		t.Fatalf("a failed organization lookup sends nothing to the organization's name: %v %+v", err, o2.calls)
	}
}

func TestQuietRetryWindowIsNotRestartedByAFailedReport(t *testing.T) {
	// R08: once the window has passed, a failure is reported until the checks recover, even if that report was lost.
	page := settledPasswordPage("", time.Now())
	page.UID = "U1"
	start := time.Now()
	now := start
	r := &StatusPageReconciler{now: func() time.Time { return now }}
	busy := netTimeout{}
	if !r.quietRetry(context.Background(), page, busy) {
		t.Fatal("the first transient failure is retried quietly")
	}
	now = start.Add(statusPageQuietWindow)
	if r.quietRetry(context.Background(), page, busy) {
		t.Fatal("a failure at the end of the window is reported")
	}
	now = now.Add(time.Second)
	if r.quietRetry(context.Background(), page, busy) {
		t.Fatal("a failure after the window is still reported; the window does not start again")
	}
}

// netTimeout is a transport timeout, the transient failure a quiet retry waits out.
type netTimeout struct{}

func (netTimeout) Error() string { return "i/o timeout" }

func (netTimeout) Timeout() bool { return true }

func TestARepeatedSharedPathRefusalIsWrittenOnce(t *testing.T) {
	// R14: the shared path writes the same refusal once too.
	base, _, obj, _ := deleteFixture(t, deleteKinds()[6], http.StatusForbidden)
	k8s, writes := statusWrites(base)
	r := deleteKinds()[6].reconciler(k8s)
	for i := 0; i < 2; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	}
	if *writes != 1 {
		t.Fatalf("two identical 403s wrote the status %d times, want 1", *writes)
	}
}
