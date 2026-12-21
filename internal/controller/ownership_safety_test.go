package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	discoveryfake "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// statusRace wraps k8s so its first n status writes fail: with failWith, or else by losing a race with a label edit.
func statusRace(k8s client.Client, n int, failWith error) client.Client {
	var seen atomic.Int32
	return interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if sub != "status" || int(seen.Add(1)) > n {
				return c.SubResource(sub).Update(ctx, obj, opts...)
			}
			if failWith != nil {
				return failWith
			}
			fresh := obj.DeepCopyObject().(client.Object)
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), fresh); err != nil {
				return err
			}
			fresh.SetLabels(map[string]string{"edited": fmt.Sprint(seen.Load())})
			if err := c.Update(ctx, fresh); err != nil {
				return err
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		},
	})
}

func methodCount(o2 *driftO2, method string) int {
	o2.mu.Lock()
	defer o2.mu.Unlock()
	n := 0
	for _, c := range o2.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func deleteAndReconcile(t *testing.T, k8s client.Client, obj client.Object, r interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}) error {
	t.Helper()
	if err := k8s.Get(context.Background(), client.ObjectKeyFromObject(obj), obj); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	return err
}

func setConfigReady(t *testing.T, k8s client.Client, status metav1.ConditionStatus) {
	t.Helper()
	cfg := &o2operator.OpenObserveConfig{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Status.Conditions[0].Status = status
	if err := k8s.Status().Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}

func dupPipeline(statusID string) *o2operator.OpenObservePipeline {
	return &o2operator.OpenObservePipeline{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", Generation: 2, Finalizers: []string{pipelineFinalizer}},
		Spec: o2operator.OpenObservePipelineSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "dup",
			Source: o2operator.PipelineSource{StreamName: "app", StreamType: "logs"}},
		Status: o2operator.OpenObservePipelineStatus{OpenObservePipelineID: statusID, Organization: "default", ObservedGeneration: 1},
	}
}

var dupPipelineHandlers = map[string]http.HandlerFunc{
	"GET /api/default/pipelines":       answer(`{"list":[{"pipeline_id":"P1","name":"dup","version":1},{"pipeline_id":"P2","name":"dup","version":1}]}`),
	"PUT /api/default/pipelines":       answer(`{}`),
	"POST /api/default/pipelines":      answer(`{}`),
	"DELETE /api/default/pipelines/P1": answer(`{}`),
	"DELETE /api/default/pipelines/P2": answer(`{}`),
}

func TestPipelineSyncKeepsItsStoredIDAmongSameNamePipelines(t *testing.T) {
	k8s, o2 := driftFixture(t, dupPipelineHandlers, dupPipeline("P2"))
	r := &PipelineReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "p", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	put := o2.find("PUT", "/api/default/pipelines")
	got := &o2operator.OpenObservePipeline{}
	_ = k8s.Get(context.Background(), key, got)
	if len(put) != 1 || put[0].Body["pipeline_id"] != "P2" || got.Status.OpenObservePipelineID != "P2" {
		t.Fatalf("the owned pipeline P2 must be the one updated: puts %+v, status %q", put, got.Status.OpenObservePipelineID)
	}
	_ = deleteAndReconcile(t, k8s, got, r)
	if o2.count("DELETE", "/api/default/pipelines/P1") != 0 || o2.count("DELETE", "/api/default/pipelines/P2") != 1 {
		t.Fatalf("deleting must remove P2 only: %+v", o2.calls)
	}
}

func TestPipelineWithoutIDRefusesAnAmbiguousName(t *testing.T) {
	k8s, o2 := driftFixture(t, dupPipelineHandlers, dupPipeline(""))
	r := &PipelineReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "p", Namespace: "ns"}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObservePipeline{}
	_ = k8s.Get(context.Background(), key, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "AmbiguousName" || got.Status.OpenObservePipelineID != "" {
		t.Fatalf("Ready = %+v, ID %q", ready, got.Status.OpenObservePipelineID)
	}
	if methodCount(o2, "PUT")+methodCount(o2, "POST") != 0 {
		t.Fatal("two pipelines share the name, so neither may be written")
	}
}

func TestStreamOrganizationChangeDoesNotTakeOverAnExistingStream(t *testing.T) {
	s := newStream(false)
	s.Generation, s.Spec.DeletionPolicy = 2, "Delete"
	s.Status = o2operator.OpenObserveStreamStatus{EffectiveName: "app_logs", Organization: "old", ObservedGeneration: 1}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath:                    answer(`{"name":"app_logs","settings":{"data_retention":365}}`),
		"PUT /api/default/streams/app_logs/settings": answer(`{"code":200}`),
		"DELETE /api/default/streams/app_logs":       answer(`{"code":200}`),
	}, s)
	got, _ := reconcileStream(t, k8s)
	if r := streamReady(t, got); r.Reason != "StreamExists" || got.Status.Organization != "old" {
		t.Fatalf("want StreamExists with the old organization kept, got %+v %q", r, got.Status.Organization)
	}
	if o2.count("PUT", "/api/default/streams/app_logs/settings") != 0 {
		t.Fatal("a stream in another organization is not this resource's stream without spec.adopt")
	}
	_ = deleteAndReconcile(t, k8s, got, &StreamReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if o2.count("DELETE", "/api/default/streams/app_logs") != 0 {
		t.Fatal("deletion must never reach a stream the resource did not own")
	}
}

func TestStreamCreatedDuringAStatusRaceStaysOwned(t *testing.T) {
	var created atomic.Bool
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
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
		"PUT /api/default/streams/app_logs/settings": answer(`{"code":200}`),
	}, newStream(false))
	racy := statusRace(k8s, 1, nil)
	if _, err := (&StreamReconciler{Client: racy, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: streamKey}); err != nil {
		t.Fatal(err)
	}
	got, err := reconcileStream(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := streamReady(t, got); r.Status != metav1.ConditionTrue || got.Status.EffectiveName != "app_logs" {
		t.Fatalf("the stream the operator created must stay its own: %+v %q", r, got.Status.EffectiveName)
	}
	if o2.count("POST", "/api/default/streams/app_logs") != 1 {
		t.Fatal("the stream is created once")
	}
}

func TestRecoveredStreamClearsItsConfigErrorWithResyncOff(t *testing.T) {
	s := newStream(false)
	s.Status = o2operator.OpenObserveStreamStatus{EffectiveName: "app_logs", Organization: "default", ObservedGeneration: 1,
		Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ConfigError", Message: "not ready",
			LastTransitionTime: metav1.Now()}}}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath: answer(`{"name":"app_logs","settings":{"data_retention":14,"full_text_search_keys":["message"]}}`),
	}, s)
	r := &StreamReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: streamKey}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveStream{}
	_ = k8s.Get(context.Background(), streamKey, got)
	if ready := streamReady(t, got); ready.Status != metav1.ConditionTrue {
		t.Fatalf("a recovered Config must clear the stream's failure, got %+v", ready)
	}
}

func TestRejectedTemplateUpdateDoesNotGrantDeletion(t *testing.T) {
	tpl := &o2operator.OpenObserveAlertTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns", Generation: 1, Finalizers: []string{alertTemplateFinalizer}},
		Spec: o2operator.OpenObserveAlertTemplateSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name: "existing", Title: "t", Body: "{}", Type: "http"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/templates/existing":    answer(`{"name":"existing","body":"theirs","type":"http"}`),
		"PUT /api/default/alerts/templates/existing":    reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/default/alerts/templates/existing": answer(`{}`),
	}, tpl)
	r := &AlertTemplateReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tpl)}); err == nil {
		t.Fatal("the rejected update must fail the reconcile")
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlertTemplate{ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns"}}, r)
	if o2.count("DELETE", "/api/default/alerts/templates/existing") != 0 {
		t.Fatal("a template this resource never wrote must not be deleted")
	}
}

func TestRejectedDestinationUpdateDoesNotGrantDeletion(t *testing.T) {
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "existing",
			Type: "http", URL: "https://example.com/hook", Template: "tmpl"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/existing":    answer(`{"name":"existing","type":"http","url":"https://theirs.example.com"}`),
		"PUT /api/default/alerts/destinations/existing":    reply(http.StatusBadRequest, `{"message":"invalid"}`),
		"DELETE /api/default/alerts/destinations/existing": answer(`{}`),
	}, dest)
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dest)}); err == nil {
		t.Fatal("the rejected update must fail the reconcile")
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns"}}, r)
	if o2.count("DELETE", "/api/default/alerts/destinations/existing") != 0 {
		t.Fatal("a destination this resource never wrote must not be deleted")
	}
}

func TestIngestionTokenDeleteWaitsForAnUnreadyConfig(t *testing.T) {
	it := newIngestionToken()
	it.Status.Organization = "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/default/ingestion-tokens":        answer(`{"data":[{"name":"ship","token":"o2oi_X","enabled":true}]}`),
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}, it)
	setConfigReady(t, k8s, metav1.ConditionFalse)
	rec := record.NewFakeRecorder(10)
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: rec}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIngestionToken{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}}, r)
	got := &o2operator.OpenObserveIngestionToken{}
	if err := k8s.Get(context.Background(), entKey, got); err != nil || len(got.Finalizers) != 1 {
		t.Fatalf("the token was not disabled, so the finalizer must stay: %v", err)
	}
	if len(rec.Events) != 0 || o2.count("PATCH", "/api/default/ingestion-tokens/ship") != 0 {
		t.Fatalf("nothing was disabled, so nothing may say so: %d events", len(rec.Events))
	}
	setConfigReady(t, k8s, metav1.ConditionTrue)
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey}); err != nil {
		t.Fatal(err)
	}
	if o2.count("PATCH", "/api/default/ingestion-tokens/ship") != 1 || !strings.Contains(<-rec.Events, "TokenDisabled") {
		t.Fatal("once the Config is ready again the token is disabled")
	}
	if err := k8s.Get(context.Background(), entKey, got); !apierrors.IsNotFound(err) {
		t.Fatalf("the finalizer goes after the disable: %v", err)
	}
}

func TestIngestionTokenDeletedWithItsConfigGoneSaysItWasNotDisabled(t *testing.T) {
	it := newIngestionToken()
	it.Status.Organization = "default"
	k8s, o2 := identityFixture(t, true, nil, it)
	if err := k8s.Delete(context.Background(), &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	rec := record.NewFakeRecorder(10)
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIngestionToken{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}},
		&IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: rec})
	if err := k8s.Get(context.Background(), entKey, &o2operator.OpenObserveIngestionToken{}); !apierrors.IsNotFound(err) {
		t.Fatalf("with the Config gone the token cannot be disabled, so the resource goes: %v", err)
	}
	if ev := <-rec.Events; !strings.HasPrefix(ev, "Warning TokenNotDisabled") || o2.total() != 0 {
		t.Fatalf("event = %q, want a warning that the token is still enabled", ev)
	}
}

func TestIncidentIntegrationDeleteWaitsForAnUnreadyConfig(t *testing.T) {
	ii, owned := syncedIntegration(map[string][]byte{"token": []byte("o2iat_one")})
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"DELETE /api/v2/default/incidents/integrations/I1": answer(`{}`),
	}, ii, owned)
	setConfigReady(t, k8s, metav1.ConditionFalse)
	r := &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIncidentIntegration{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}}, r)
	got := &o2operator.OpenObserveIncidentIntegration{}
	if err := k8s.Get(context.Background(), entKey, got); err != nil || len(got.Finalizers) != 1 {
		t.Fatalf("the integration and its token were not deleted, so the finalizer must stay: %v", err)
	}
	if methodCount(o2, "DELETE") != 0 {
		t.Fatal("nothing can be deleted while the Config is not ready")
	}
	setConfigReady(t, k8s, metav1.ConditionTrue)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if o2.count("DELETE", "/api/v2/default/incidents/integrations/I1") != 1 {
		t.Fatal("once the Config is ready again the integration is deleted")
	}
	if err := k8s.Get(context.Background(), entKey, got); !apierrors.IsNotFound(err) {
		t.Fatalf("the finalizer goes after the delete: %v", err)
	}
}

func TestIncidentIntegrationDeletedWithItsConfigGoneSaysItWasNotDeleted(t *testing.T) {
	ii, owned := syncedIntegration(map[string][]byte{"token": []byte("o2iat_one")})
	k8s, o2 := driftFixture(t, nil, ii, owned)
	if err := k8s.Delete(context.Background(), &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	rec := record.NewFakeRecorder(10)
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIncidentIntegration{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}},
		&IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: rec})
	if err := k8s.Get(context.Background(), entKey, &o2operator.OpenObserveIncidentIntegration{}); !apierrors.IsNotFound(err) {
		t.Fatalf("with the Config gone the integration cannot be deleted, so the resource goes: %v", err)
	}
	if len(rec.Events) != 1 || o2.total() != 0 {
		t.Fatalf("want one warning that the integration and its token remain, got %d events", len(rec.Events))
	}
	if ev := <-rec.Events; !strings.HasPrefix(ev, "Warning IntegrationNotDeleted") {
		t.Fatalf("event = %q", ev)
	}
}

func fleetTokenIssuer(t *testing.T) (client.Client, *driftO2) {
	t.Helper()
	var n atomic.Int32
	return orgFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/fleet/tokens": func(w http.ResponseWriter, r *http.Request) {
			i := n.Add(1)
			fmt.Fprintf(w, `{"id":"K%d","name":"edge","prefix":"o2ft_%d","token":"o2ft_secret_%d","fleet":{"id":"F1"}}`, i, i, i)
		},
		"GET /api/default/fleet/tokens":            answer(`{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_1","revoked":false,"fleet":{"id":"F1"}}]}`),
		"POST /api/default/fleet/tokens/K1/revoke": answer(`{}`),
	}, true, fleetTokenObject())
}

func TestFleetTokenStatusRaceKeepsTheIssuedToken(t *testing.T) {
	k8s, o2 := fleetTokenIssuer(t)
	racy := statusRace(k8s, 1, nil)
	_, _ = (&FleetTokenReconciler{Client: racy, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	got := &o2operator.OpenObserveFleetToken{}
	_ = k8s.Get(context.Background(), entKey, got)
	if got.Status.TokenID != "K1" {
		t.Fatalf("the issued token must be recorded despite the race, status %+v", got.Status)
	}
	_ = deleteAndReconcile(t, k8s, got, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if o2.count("POST", "/api/default/fleet/tokens/K1/revoke") != 1 {
		t.Fatal("deleting the FleetToken revokes the token it issued")
	}
}

func TestFleetTokenLostStatusIsRecoveredFromItsSecret(t *testing.T) {
	k8s, o2 := fleetTokenIssuer(t)
	down := statusRace(k8s, 100, apierrors.NewServiceUnavailable("etcd"))
	_, _ = (&FleetTokenReconciler{Client: down, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	got := &o2operator.OpenObserveFleetToken{}
	ready, _ := orgReady(t, k8s, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, got)
	if got.Status.TokenID != "K1" || ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("the token in the owned Secret must be taken back: Ready %+v, status %+v", ready, got.Status)
	}
	if o2.count("POST", "/api/default/fleet/tokens") != 1 {
		t.Fatal("a token already issued must not be issued again")
	}
}

func TestFleetTokenDeletedWithLostStatusRevokesTheSecretsToken(t *testing.T) {
	k8s, o2 := fleetTokenIssuer(t)
	down := statusRace(k8s, 100, apierrors.NewServiceUnavailable("etcd"))
	_, _ = (&FleetTokenReconciler{Client: down, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveFleetToken{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}}, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if o2.count("POST", "/api/default/fleet/tokens/K1/revoke") != 1 {
		t.Fatal("the token the owned Secret holds must be revoked on delete")
	}
}

// orgSwitch serves two organizations in front of the binding harness's fake, failing DELETEs when failDeletes is set.
func orgSwitch(t *testing.T, h *harness, org string, failDeletes bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/organizations":
			fmt.Fprint(w, `{"data":[{"identifier":"default","name":"default"},{"identifier":"other","name":"other"}]}`)
		case failDeletes && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			h.o2.ServeHTTP(w, r)
		}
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

func TestBindingOrgChangeKeepsAlertsUntilRulesCanBeRead(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	orgSwitch(t, h, "other", false)
	h.r.Discovery.(*discoveryfake.FakeDiscovery).Resources = nil
	b := h.reconcile()
	ready := meta.FindStatusCondition(b.Status.Conditions, "Ready")
	if len(h.alerts()) != 1 || b.Status.Organization != "default" || ready == nil || ready.Reason != "PrometheusRuleCRDMissing" {
		t.Fatalf("nothing may change before the rules are read: %d alerts, org %q, Ready %+v", len(h.alerts()), b.Status.Organization, ready)
	}
}

func TestBindingReportsAlertsItCouldNotPrune(t *testing.T) {
	gone := map[string]interface{}{"alert": "Gone", "expr": "zo_node_up == 0"}
	h := newHarness(t, promRule("r", syncLabels, nodeDown(), gone))
	h.reconcile()
	if len(h.alerts()) != 2 {
		t.Fatalf("want 2 alerts, got %d", len(h.alerts()))
	}
	rule := promRule("r", syncLabels, nodeDown())
	stored := promRule("r", syncLabels)
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, stored)
	stored.Object["spec"] = rule.Object["spec"]
	if err := h.k8s.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	orgSwitch(t, h, "default", true)
	b := h.reconcile()
	ready := meta.FindStatusCondition(b.Status.Conditions, "Ready")
	if len(h.alerts()) != 2 || ready == nil || ready.Status == metav1.ConditionTrue || b.Status.FailedRules == 0 {
		t.Fatalf("a failed prune must be reported: %d alerts, Ready %+v, failed %d", len(h.alerts()), ready, b.Status.FailedRules)
	}
}

func TestServiceAccountDeleteNeverRemovesTheConfigsOwnAccount(t *testing.T) {
	sa := newServiceAccount()
	sa.Spec.Email, sa.Status.Organization = "U", "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"DELETE /api/default/service_accounts/u": answer(`{}`),
	}, sa)
	r := &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}}, r)
	got := &o2operator.OpenObserveServiceAccount{}
	if err := k8s.Get(context.Background(), entKey, got); err != nil || len(got.Finalizers) != 1 {
		t.Fatalf("the finalizer must stay: %v", err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "SelfReference" {
		t.Fatalf("Ready = %+v", ready)
	}
	if methodCount(o2, "DELETE") != 0 {
		t.Fatal("the operator must never delete the account it signs in with")
	}
}

func TestFailedFunctionTestBlocksPublishingOnRetry(t *testing.T) {
	fn := &o2operator.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns", Generation: 1, Finalizers: []string{functionFinalizer}},
		Spec: o2operator.OpenObserveFunctionSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "fn", Function: ".a = 1",
			Test: &o2operator.FunctionTest{Enabled: true, Events: []runtime.RawExtension{{Raw: []byte(`{"a":0}`)}}}},
		Status: o2operator.OpenObserveFunctionStatus{Organization: "default"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/functions/test": reply(http.StatusBadRequest, `{"message":"compile error"}`),
		"GET /api/default/functions":       answer(`{"list":[]}`),
		"POST /api/default/functions":      answer(`{}`),
	}, fn)
	r := &FunctionReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "fn", Namespace: "ns"}
	for i := 0; i < 2; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	}
	got := &o2operator.OpenObserveFunction{}
	_ = k8s.Get(context.Background(), key, got)
	if o2.count("POST", "/api/default/functions") != 0 || meta.IsStatusConditionTrue(got.Status.Conditions, "Ready") {
		t.Fatalf("a function whose test failed must not be published: conditions %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/default/functions/test") != 2 {
		t.Fatal("a failed test is run again on the next attempt")
	}
}

func TestAlertDeleteDoesNotWaitForItsDestinations(t *testing.T) {
	a := syncedAlert("")
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations": answer(`[]`),
		"DELETE /api/v2/default/alerts/A1":     answer(`{}`),
	}, a)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	if err := deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/v2/default/alerts/A1") != 1 {
		t.Fatal("the alert is deleted by its stored ID even when its destination is gone")
	}
	if err := k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, &o2operator.OpenObserveAlert{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the finalizer must be removed: %v", err)
	}
}
