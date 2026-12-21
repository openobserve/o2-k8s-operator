package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// twoOrgs lists the organizations default and two
const twoOrgs = `{"data":[{"identifier":"default","name":"default"},{"identifier":"two","name":"two"}]}`

// pointConfigAt moves the fixture's Config to another server, keeping it Ready for its generation.
func pointConfigAt(t *testing.T, k8s client.Client, url string) {
	t.Helper()
	cfg := &o2operator.OpenObserveConfig{}
	key := types.NamespacedName{Namespace: "ns", Name: "o2"}
	if err := k8s.Get(context.Background(), key, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Spec.Endpoint = url
	if err := k8s.Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Get(context.Background(), key, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Status.Conditions[0].ObservedGeneration = cfg.Generation
	if err := k8s.Status().Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}

// orgAlias points the binding harness's Config at organization org, served by the fake's default organization.
func orgAlias(t *testing.T, h *harness, org string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			fmt.Fprintf(w, `{"data":[{"identifier":"default","name":"default"},{"identifier":%q,"name":%q}]}`, org, org)
			return
		}
		r.URL.Path = strings.Replace(r.URL.Path, "/"+org+"/", "/default/", 1)
		h.o2.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := &o2operator.OpenObserveConfig{}
	if err := h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "o2"}, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Spec.Endpoint, cfg.Spec.Organization = srv.URL, org
	if err := h.k8s.Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}

func reconcileKey(t *testing.T, r interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}, key types.NamespacedName) error {
	t.Helper()
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	return err
}

func TestStreamDeleteAfterAnEndpointChangeNeverReachesTheNewServer(t *testing.T) {
	var created atomic.Bool
	s := newStream(false)
	s.Spec.DeletionPolicy = "Delete"
	k8s, a := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath: func(w http.ResponseWriter, r *http.Request) {
			if !created.Load() {
				http.Error(w, `{"message":"stream not found"}`, http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `{"name":"app_logs","settings":{"data_retention":14,"full_text_search_keys":["message"]}}`)
		},
		"POST /api/default/streams/app_logs": func(w http.ResponseWriter, r *http.Request) {
			created.Store(true)
			fmt.Fprint(w, `{"code":200}`)
		},
		"DELETE /api/default/streams/app_logs": answer(`{"code":200}`),
	}, s)
	if got, err := reconcileStream(t, k8s); err != nil || got.Status.EffectiveName != "app_logs" {
		t.Fatalf("the stream must be created on server A: %v %+v", err, got.Status)
	}
	b, urlB := driftServer(t, map[string]http.HandlerFunc{
		"GET /api/organizations":               answer(orgsBody),
		"GET " + streamSchemaPath:              answer(`{"name":"app_logs","settings":{"data_retention":30}}`),
		"DELETE /api/default/streams/app_logs": answer(`{"code":200}`),
	})
	pointConfigAt(t, k8s, urlB)
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveStream{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "ns"}},
		&StreamReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if b.count("DELETE", "/api/default/streams/app_logs") != 0 {
		t.Fatal("a stream created on server A must never be deleted on server B")
	}
	if a.count("DELETE", "/api/default/streams/app_logs") != 0 {
		t.Fatal("server A is no longer the Config's endpoint, so nothing is sent there")
	}
}

func TestRejectedAlertAdoptionDoesNotGrantDeletion(t *testing.T) {
	alert := syncedAlert("")
	alert.Status = o2operator.OpenObserveAlertStatus{}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                answer(orgsBody),
		"GET /api/v2/default/alerts":            answer(`{"list":[{"alert_id":"foreign","name":"a1","folder_id":"default"}]}`),
		"PUT /api/v2/default/alerts/foreign":    reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/v2/default/alerts/foreign": answer(`{}`),
	}, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if err := reconcileKey(t, r, client.ObjectKeyFromObject(alert)); err == nil {
		t.Fatal("the rejected adoption must fail the reconcile")
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r)
	if o2.count("DELETE", "/api/v2/default/alerts/foreign") != 0 {
		t.Fatal("an alert whose adoption was rejected must not be deleted")
	}
}

func TestRejectedFunctionAdoptionDoesNotGrantDeletion(t *testing.T) {
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "f1", Namespace: "ns", Generation: 1, Finalizers: []string{functionFinalizer}},
		Spec:       o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Function: ".a = 1"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":           answer(orgsBody),
		"GET /api/default/functions":       answer(`{"list":[{"name":"fn","function":".theirs = 1"}]}`),
		"GET /api/default/functions/fn":    answer(`{"list":[]}`),
		"PUT /api/default/functions/fn":    reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/default/functions/fn": answer(`{}`),
	}, fn)
	r := &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if err := reconcileKey(t, r, client.ObjectKeyFromObject(fn)); err == nil {
		t.Fatal("the rejected adoption must fail the reconcile")
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveFunction{ObjectMeta: metav1.ObjectMeta{Name: "f1", Namespace: "ns"}}, r)
	if o2.count("DELETE", "/api/default/functions/fn") != 0 {
		t.Fatal("a function whose adoption was rejected must not be deleted")
	}
}

func TestRejectedPipelineAdoptionDoesNotGrantDeletion(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/pipelines":       answer(`{"list":[{"pipeline_id":"P1","name":"dup","version":1}]}`),
		"PUT /api/default/pipelines":       reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/default/pipelines/P1": answer(`{}`),
	}, dupPipeline(""))
	r := &PipelineReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "p", Namespace: "ns"}
	if err := reconcileKey(t, r, key); err == nil {
		t.Fatal("the rejected adoption must fail the reconcile")
	}
	got := &o2operator.OpenObservePipeline{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.OpenObservePipelineID != "" {
		t.Fatalf("a rejected adoption must not record the pipeline's ID, got %q", got.Status.OpenObservePipelineID)
	}
	_ = deleteAndReconcile(t, k8s, got, r)
	if o2.count("DELETE", "/api/default/pipelines/P1") != 0 {
		t.Fatal("a pipeline whose adoption was rejected must not be deleted")
	}
}

func TestDestinationOrgChangeNeverDeletesAnUnsyncedDestination(t *testing.T) {
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "existing",
			Type: "http", URL: "https://example.com/hook", Template: "tmpl"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                           answer(twoOrgs),
		"GET /api/default/alerts/destinations/existing":    answer(`{"name":"existing","type":"http","url":"https://theirs.example.com"}`),
		"PUT /api/default/alerts/destinations/existing":    reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/default/alerts/destinations/existing": answer(`{}`),
		"POST /api/two/alerts/destinations":                answer(`{}`),
	}, dest)
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := client.ObjectKeyFromObject(dest)
	if err := reconcileKey(t, r, key); err == nil {
		t.Fatal("the rejected update must fail the reconcile")
	}
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), key, got)
	got.Spec.Org = "two"
	got.Generation = 2
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_ = reconcileKey(t, r, key)
	if o2.count("DELETE", "/api/default/alerts/destinations/existing") != 0 {
		t.Fatal("moving organizations must not delete a destination this resource never wrote")
	}
}

func TestTemplateDeleteAfterAFailedOrgMoveRemovesOnlyTheSyncedOne(t *testing.T) {
	tpl := &o2operator.OpenObserveAlertTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns", Generation: 1, Finalizers: []string{alertTemplateFinalizer}},
		Spec: o2operator.OpenObserveAlertTemplateSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name: "existing", Title: "t", Body: "{}", Type: "http"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                        answer(twoOrgs),
		"GET /api/default/alerts/templates/existing":    answer(`{"name":"existing","body":"{}","type":"http"}`),
		"PUT /api/default/alerts/templates/existing":    answer(`{}`),
		"DELETE /api/default/alerts/templates/existing": answer(`{}`),
		"GET /api/two/alerts/templates/existing":        answer(`{"name":"existing","body":"theirs","type":"http"}`),
		"PUT /api/two/alerts/templates/existing":        reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/two/alerts/templates/existing":     answer(`{}`),
	}, tpl)
	r := &AlertTemplateReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := client.ObjectKeyFromObject(tpl)
	if err := reconcileKey(t, r, key); err != nil {
		t.Fatalf("the template must sync in default: %v", err)
	}
	got := &o2operator.OpenObserveAlertTemplate{}
	_ = k8s.Get(context.Background(), key, got)
	got.Spec.Org = "two"
	got.Generation = 2
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if err := reconcileKey(t, r, key); err == nil {
		t.Fatal("the rejected write in two must fail the reconcile")
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlertTemplate{ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns"}}, r)
	if o2.count("DELETE", "/api/two/alerts/templates/existing") != 0 {
		t.Fatal("a template whose write was rejected must not be deleted")
	}
	if o2.count("DELETE", "/api/default/alerts/templates/existing") != 1 {
		t.Fatal("the template last written successfully is the one deleted")
	}
}

func TestBindingOrgChangeWithNoRulesSelectedKeepsTheOldAlerts(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	if len(h.alerts()) != 1 {
		t.Fatalf("want 1 alert, got %d", len(h.alerts()))
	}
	orgAlias(t, h, "other")
	b := &o2operator.PrometheusRuleBinding{}
	if err := h.k8s.Get(context.Background(), h.binding, b); err != nil {
		t.Fatal(err)
	}
	b.Spec.RuleSelector = metav1.LabelSelector{MatchLabels: map[string]string{"openobserve.io/sync": "typo"}}
	if err := h.k8s.Update(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	b = h.reconcile()
	ready := meta.FindStatusCondition(b.Status.Conditions, "Ready")
	if len(h.alerts()) != 1 || b.Status.Organization != "default" || ready == nil || ready.Status == metav1.ConditionTrue {
		t.Fatalf("a selection of zero rules must keep the old organization's alerts: %d alerts, org %q, Ready %+v",
			len(h.alerts()), b.Status.Organization, ready)
	}
	b.Spec.RuleSelector = metav1.LabelSelector{MatchLabels: syncLabels}
	if err := h.k8s.Update(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	b = h.reconcile()
	if len(h.alerts()) != 1 || b.Status.Organization != "other" || !meta.IsStatusConditionTrue(b.Status.Conditions, "Ready") {
		t.Fatalf("a fixed selector must complete the move: %d alerts, org %q, %+v", len(h.alerts()), b.Status.Organization, b.Status.Conditions)
	}
}

func TestDestinationDeleteAfterAnEndpointChangeNeverReachesTheNewServer(t *testing.T) {
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "hook",
			Type: "http", URL: "https://example.com/hook", Template: "tmpl"},
	}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                answer(orgsBody),
		"POST /api/default/alerts/destinations": answer(`{}`),
	}, dest)
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if err := reconcileKey(t, r, client.ObjectKeyFromObject(dest)); err != nil {
		t.Fatalf("the destination must be created on server A: %v", err)
	}
	b, urlB := driftServer(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                       answer(orgsBody),
		"GET /api/default/alerts/destinations/hook":    answer(`{"name":"hook","type":"http","url":"https://theirs.example.com"}`),
		"DELETE /api/default/alerts/destinations/hook": answer(`{}`),
	})
	pointConfigAt(t, k8s, urlB)
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns"}}, r)
	if b.count("DELETE", "/api/default/alerts/destinations/hook") != 0 {
		t.Fatal("a destination written to server A must never be deleted on server B")
	}
}

func TestFunctionDeleteRemovesTheOrganizationItWasWrittenTo(t *testing.T) {
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "f1", Namespace: "ns", Generation: 2, Finalizers: []string{functionFinalizer}},
		Spec: o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Org: "two",
			Function: ".a = 1"},
		Status: o2operator.OpenObserveFunctionStatus{OpenObserveFunctionID: "fn", Organization: "default", ObservedGeneration: 1},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":           answer(twoOrgs),
		"GET /api/default/functions/fn":    answer(`{"list":[]}`),
		"DELETE /api/default/functions/fn": answer(`{}`),
		"GET /api/two/functions/fn":        answer(`{"list":[]}`),
		"DELETE /api/two/functions/fn":     answer(`{}`),
	}, fn)
	_ = deleteAndReconcile(t, k8s, fn, &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if o2.count("DELETE", "/api/two/functions/fn") != 0 || o2.count("DELETE", "/api/default/functions/fn") != 1 {
		t.Fatalf("only the function in the organization it was written to may be deleted: %+v", o2.calls)
	}
}

func TestStreamFromAnEarlierReleaseRecordsItsServer(t *testing.T) {
	s := newStream(false)
	s.Status = o2operator.OpenObserveStreamStatus{EffectiveName: "app_logs", Organization: "default", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: metav1.Now().Time},
		Conditions:   []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Synced", LastTransitionTime: metav1.Now()}}}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":  answer(orgsBody),
		"GET " + streamSchemaPath: answer(`{"name":"app_logs","settings":{"data_retention":14,"full_text_search_keys":["message"]}}`),
	}, s)
	got, err := reconcileStream(t, k8s)
	cfg := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg)
	if err != nil || got.Status.Endpoint != serverOf(cfg) {
		t.Fatalf("a stream synced before endpoints were recorded must record its server: %v %+v", err, got.Status)
	}
}

func TestSameServer(t *testing.T) {
	cfg := &o2operator.OpenObserveConfig{Spec: o2operator.OpenObserveConfigSpec{Endpoint: "HTTPS://O2.example.com/"}}
	if got := serverOf(cfg); got != "https://o2.example.com" {
		t.Fatalf("serverOf = %q", got)
	}
	cases := []struct {
		recorded, server string
		want             bool
	}{
		{"", "https://a", true},
		{"https://a", "https://a", true},
		{"https://a", "https://b", false},
	}
	for _, c := range cases {
		if got := sameServer(c.recorded, c.server); got != c.want {
			t.Errorf("sameServer(%q, %q) = %v, want %v", c.recorded, c.server, got, c.want)
		}
	}
}
