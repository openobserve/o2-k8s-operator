package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	discoveryfake "k8s.io/client-go/discovery/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// readOnlyO2 is a fake OpenObserve that answers GET from handlers, 404 otherwise, and records every other method as a violation.
type readOnlyO2 struct {
	mu     sync.Mutex
	writes []string
	reads  int
}

func (f *readOnlyO2) violations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

// readOnlyServer starts the fake; a handler keyed by "GET /path" answers that read.
func readOnlyServer(t *testing.T, handlers map[string]http.HandlerFunc) (*readOnlyO2, string) {
	t.Helper()
	f := &readOnlyO2{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			f.writes = append(f.writes, r.Method+" "+r.URL.Path)
			f.mu.Unlock()
			http.Error(w, "write refused by the test", http.StatusTeapot)
			return
		}
		f.reads++
		f.mu.Unlock()
		if h, ok := handlers[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		if os.Getenv("DRYRUN_TRACE") != "" {
			t.Logf("404 %s %s", r.Method, r.URL.String())
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// dryRunCluster is a fake cluster with a Ready Config, consenting to org and identity kinds, pointing at url.
func dryRunCluster(t *testing.T, url string, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = o2operator.AddToScheme(scheme)
	scheme.AddKnownTypeWithName(PrometheusRuleGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(PrometheusRuleGVK.GroupVersion().WithKind("PrometheusRuleList"), &unstructured.UnstructuredList{})
	config := &o2operator.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns", Generation: 1,
			Annotations: map[string]string{orgConsentAnnotation: "org,identity"}},
		Spec: o2operator.OpenObserveConfigSpec{Endpoint: url, Organization: "default", CredentialsSecretRef: o2operator.SecretReference{Name: "creds"}},
		Status: o2operator.OpenObserveConfigStatus{Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonValidated, ObservedGeneration: 1,
		}}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data:       map[string][]byte{"username": []byte("u@example.com"), "password": []byte("p")},
	}
	objs = append(objs, config, secret)
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(objs...).Build()
}

// dryRunCase is one kind's DryRun resource and its reconciler.
type dryRunCase struct {
	obj dryRunObject
	rec func(c client.Client) reconcile.Reconciler
}

func meta1(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: "ns", Generation: 1}
}

var cfgRef = o2operator.ConfigReference{Name: "o2"}

const dryRun = o2operator.ManagementPolicyDryRun

// dryRunCases builds one DryRun resource of every kind but Config, which writes nothing in any policy.
func dryRunCases() map[string]dryRunCase {
	rec := record.NewFakeRecorder(1000)
	disc := &discoveryfake.FakeDiscovery{Fake: &clienttesting.Fake{}}
	return map[string]dryRunCase{
		"Alert": {&o2operator.OpenObserveAlert{ObjectMeta: meta1("a"), Spec: o2operator.OpenObserveAlertSpec{ConfigRef: cfgRef, Name: "a",
			StreamName: "app", StreamType: "logs", FolderName: "team-a", Destinations: []string{"hook"}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &AlertReconciler{Client: c, Scheme: c.Scheme()} }},
		"AlertTemplate": {&o2operator.OpenObserveAlertTemplate{ObjectMeta: meta1("t"), Spec: o2operator.OpenObserveAlertTemplateSpec{ConfigRef: cfgRef,
			Name: "t", Type: "http", Body: "{}", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &AlertTemplateReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"Destination": {&o2operator.OpenObserveDestination{ObjectMeta: meta1("d"), Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: cfgRef,
			Name: "d", Type: "http", URL: "https://hooks.example.com/x", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &DestinationReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"Function": {&o2operator.OpenObserveFunction{ObjectMeta: meta1("f"), Spec: o2operator.OpenObserveFunctionSpec{ConfigRef: cfgRef,
			Name: "f", Function: ".a = 1", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &FunctionReconciler{Client: c, Scheme: c.Scheme()} }},
		"Folder": {&o2operator.OpenObserveFolder{ObjectMeta: meta1("fo"), Spec: o2operator.OpenObserveFolderSpec{ConfigRef: cfgRef,
			Name: "fo", Type: "dashboards", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &FolderReconciler{Client: c, Scheme: c.Scheme()} }},
		"Pipeline": {&o2operator.OpenObservePipeline{ObjectMeta: meta1("p"), Spec: o2operator.OpenObservePipelineSpec{ConfigRef: cfgRef,
			Name: "p", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &PipelineReconciler{Client: c, Scheme: c.Scheme()} }},
		"Dashboard": {&o2operator.OpenObserveDashboard{ObjectMeta: meta1("db"), Spec: o2operator.OpenObserveDashboardSpec{ConfigRef: cfgRef,
			Title: "db", FolderName: "team-a", Dashboard: runtime.RawExtension{Raw: []byte(`{"title":"db"}`)}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &DashboardReconciler{Client: c, Scheme: c.Scheme()} }},
		"Stream": {&o2operator.OpenObserveStream{ObjectMeta: meta1("s"), Spec: o2operator.OpenObserveStreamSpec{ConfigRef: cfgRef,
			Name: "s", StreamType: "logs", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &StreamReconciler{Client: c, Scheme: c.Scheme()} }},
		"SavedView": {&o2operator.OpenObserveSavedView{ObjectMeta: meta1("v"), Spec: o2operator.OpenObserveSavedViewSpec{ConfigRef: cfgRef,
			Name: "v", Data: runtime.RawExtension{Raw: []byte(`{}`)}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &SavedViewReconciler{Client: c, Scheme: c.Scheme()} }},
		"CompositeAlert": {&o2operator.OpenObserveCompositeAlert{ObjectMeta: meta1("ca"), Spec: o2operator.OpenObserveCompositeAlertSpec{ConfigRef: cfgRef,
			Name: "ca", Expression: "a", Children: []o2operator.CompositeAlertChild{{AlertRef: "a"}}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &CompositeAlertReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"SLO": {&o2operator.OpenObserveSLO{ObjectMeta: meta1("slo"), Spec: o2operator.OpenObserveSLOSpec{ConfigRef: cfgRef, Name: "slo", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &SLOReconciler{Client: c, Scheme: c.Scheme()} }},
		"Synthetic": {&o2operator.OpenObserveSynthetic{ObjectMeta: meta1("syn"), Spec: o2operator.OpenObserveSyntheticSpec{ConfigRef: cfgRef,
			Name: "syn", Type: "http", Target: "https://example.com", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &SyntheticReconciler{Client: c, Scheme: c.Scheme()} }},
		"StatusPage": {&o2operator.OpenObserveStatusPage{ObjectMeta: meta1("sp"), Spec: o2operator.OpenObserveStatusPageSpec{ConfigRef: cfgRef,
			Name: "sp", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &StatusPageReconciler{Client: c, Scheme: c.Scheme(), Recorder: rec}
			}},
		"StatusPageDomain": {&o2operator.OpenObserveStatusPageDomain{ObjectMeta: meta1("spd"), Spec: o2operator.OpenObserveStatusPageDomainSpec{ConfigRef: cfgRef,
			StatusPageID: "page1", Domain: "status.example.com", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &StatusPageDomainReconciler{Client: c, Scheme: c.Scheme(), Recorder: rec}
			}},
		"PrometheusRuleBinding": {&o2operator.PrometheusRuleBinding{ObjectMeta: meta1("prb"), Spec: o2operator.PrometheusRuleBindingSpec{ConfigRef: cfgRef,
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &PrometheusRuleBindingReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), Recorder: rec, Discovery: disc, ClusterID: "test"}
			}},
		"AnomalyAlert": {&o2operator.OpenObserveAnomalyAlert{ObjectMeta: meta1("an"), Spec: o2operator.OpenObserveAnomalyAlertSpec{ConfigRef: cfgRef,
			Name: "an", StreamName: "app", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &AnomalyAlertReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"Downtime": {&o2operator.OpenObserveDowntime{ObjectMeta: meta1("dt"), Spec: o2operator.OpenObserveDowntimeSpec{ConfigRef: cfgRef,
			Name: "dt", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &DowntimeReconciler{Client: c, Scheme: c.Scheme(), Recorder: rec}
			}},
		"RegexPattern": {&o2operator.OpenObserveRegexPattern{ObjectMeta: meta1("rp"), Spec: o2operator.OpenObserveRegexPatternSpec{ConfigRef: cfgRef,
			Name: "rp", Pattern: "x", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &RegexPatternReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"StreamPatternAssociation": {&o2operator.OpenObserveStreamPatternAssociation{ObjectMeta: meta1("spa"),
			Spec: o2operator.OpenObserveStreamPatternAssociationSpec{ConfigRef: cfgRef, StreamName: "app", Field: "msg", PatternID: "p1", Policy: "Redact",
				ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &StreamPatternAssociationReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"OncallTeam": {&o2operator.OpenObserveOncallTeam{ObjectMeta: meta1("ot"), Spec: o2operator.OpenObserveOncallTeamSpec{ConfigRef: cfgRef,
			Name: "ot", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &OncallTeamReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"OncallOwnershipRule": {&o2operator.OpenObserveOncallOwnershipRule{ObjectMeta: meta1("or"), Spec: o2operator.OpenObserveOncallOwnershipRuleSpec{
			ConfigRef: cfgRef, TeamID: "team1", Dimensions: map[string]string{"service": "api"}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &OncallOwnershipRuleReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"IncidentIntegration": {&o2operator.OpenObserveIncidentIntegration{ObjectMeta: meta1("ii"), Spec: o2operator.OpenObserveIncidentIntegrationSpec{
			ConfigRef: cfgRef, Name: "ii", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &IncidentIntegrationReconciler{Client: c, Scheme: c.Scheme(), Recorder: rec}
			}},
		"IngestionToken": {&o2operator.OpenObserveIngestionToken{ObjectMeta: meta1("it"), Spec: o2operator.OpenObserveIngestionTokenSpec{ConfigRef: cfgRef,
			Name: "it", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &IngestionTokenReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"OpenObserveServiceAccount": {&o2operator.OpenObserveServiceAccount{ObjectMeta: meta1("sa"), Spec: o2operator.OpenObserveServiceAccountSpec{
			ConfigRef: cfgRef, Email: "bot@example.com", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &ServiceAccountReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"OpenObserveRole": {&o2operator.OpenObserveRole{ObjectMeta: meta1("role"), Spec: o2operator.OpenObserveRoleSpec{ConfigRef: cfgRef, Name: "role",
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &RoleReconciler{Client: c, Scheme: c.Scheme()} }},
		"OpenObserveGroup": {&o2operator.OpenObserveGroup{ObjectMeta: meta1("grp"), Spec: o2operator.OpenObserveGroupSpec{ConfigRef: cfgRef, Name: "grp",
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &GroupReconciler{Client: c, Scheme: c.Scheme()} }},
		"FleetConfig": {&o2operator.OpenObserveFleetConfig{ObjectMeta: meta1("fc"), Spec: o2operator.OpenObserveFleetConfigSpec{ConfigRef: cfgRef,
			YAML: "receivers: {}\n", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &FleetConfigReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"Fleet": {&o2operator.OpenObserveFleet{ObjectMeta: meta1("fl"), Spec: o2operator.OpenObserveFleetSpec{ConfigRef: cfgRef, Name: "fl",
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return &FleetReconciler{Client: c, Scheme: c.Scheme()} }},
		"FleetToken": {&o2operator.OpenObserveFleetToken{ObjectMeta: meta1("ft"), Spec: o2operator.OpenObserveFleetTokenSpec{ConfigRef: cfgRef,
			FleetID: "fleet1", TokenSecretRef: o2operator.FleetTokenSecretRef{Name: "ft-token"}, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return &FleetTokenReconciler{Client: c, Scheme: c.Scheme()}
			}},
		"OrgSettings": {&o2operator.OpenObserveOrgSettings{ObjectMeta: meta1("os"), Spec: o2operator.OpenObserveOrgSettingsSpec{ConfigRef: cfgRef,
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return NewOrgSettingsReconciler(c, c.Scheme(), 0, false) }},
		"AlertCalibrationConfig": {&o2operator.OpenObserveAlertCalibrationConfig{ObjectMeta: meta1("ac"), Spec: o2operator.OpenObserveAlertCalibrationConfigSpec{
			ConfigRef: cfgRef, ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return NewAlertCalibrationConfigReconciler(c, c.Scheme(), 0, false)
			}},
		"FleetSettings": {&o2operator.OpenObserveFleetSettings{ObjectMeta: meta1("fs"), Spec: o2operator.OpenObserveFleetSettingsSpec{ConfigRef: cfgRef,
			ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler { return NewFleetSettingsReconciler(c, c.Scheme(), 0, false) }},
		"OncallRoutingConfig": {&o2operator.OpenObserveOncallRoutingConfig{ObjectMeta: meta1("orc"), Spec: o2operator.OpenObserveOncallRoutingConfigSpec{
			ConfigRef: cfgRef, DefaultTeamID: "team1", ManagementPolicy: dryRun}},
			func(c client.Client) reconcile.Reconciler {
				return NewOncallRoutingConfigReconciler(c, c.Scheme(), 0, false)
			}},
	}
}

// emptyServer answers the reads a plan needs first with an organization and empty lists; everything else is 404.
func emptyServer() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}
}

func TestDryRunWritesNothingForEveryKind(t *testing.T) {
	cases := dryRunCases()
	if len(cases) != 33 {
		t.Fatalf("%d kinds have a DryRun case; every kind but Config needs one", len(cases))
	}
	for kind, tc := range cases {
		t.Run(kind, func(t *testing.T) {
			o2, url := readOnlyServer(t, emptyServer())
			k8s := dryRunCluster(t, url, tc.obj)
			key := types.NamespacedName{Namespace: "ns", Name: tc.obj.GetName()}
			var versions []string
			for i := 0; i < 3; i++ {
				if _, err := tc.rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
					t.Fatalf("reconcile %d: %v", i, err)
				}
				seen := tc.obj.DeepCopyObject().(dryRunObject)
				_ = k8s.Get(context.Background(), key, seen)
				versions = append(versions, seen.GetResourceVersion())
			}
			// The second pass may add an org singleton's finalizer; the third must find nothing to write.
			if versions[1] != versions[2] {
				t.Errorf("an unchanged plan was written again: resourceVersion %v", versions)
			}
			if w := o2.violations(); len(w) > 0 {
				t.Fatalf("DryRun sent writes to OpenObserve: %v", w)
			}
			got := tc.obj.DeepCopyObject().(dryRunObject)
			if err := k8s.Get(context.Background(), key, got); err != nil {
				t.Fatal(err)
			}
			conds, planned := got.PlanStatus()
			ready := meta.FindStatusCondition(*conds, "Ready")
			if ready == nil || ready.Status != metav1.ConditionFalse || (ready.Reason != o2operator.ReasonDryRun && ready.Reason != o2operator.ReasonPlanFailed) {
				t.Fatalf("Ready = %+v, want False with DryRun or PlanFailed", ready)
			}
			if *planned == nil || (*planned).ObservedGeneration != 1 || (*planned).ComputedAt == nil {
				t.Fatalf("plannedChanges = %+v, want one for generation 1", *planned)
			}
			t.Logf("%s: action %s, %s", ready.Reason, (*planned).Action, ready.Message)
			if strings.Contains(ready.Message, "tried to write") {
				t.Fatalf("the plan tried to write: %s", ready.Message)
			}
			// An org singleton in DryRun behaves like Observe, which keeps its finalizer and releases it without a write.
			_, singleton := got.(orgSingleton)
			for _, f := range got.GetFinalizers() {
				if strings.HasPrefix(f, "openobserve.ai/") && !singleton {
					t.Errorf("DryRun added finalizer %s", f)
				}
			}
		})
	}
}

// dryRunConfig switches the fixture's Config to DryRun at generation 2, reconciles it and returns it.
func dryRunConfig(t *testing.T, k8s client.Client) *o2operator.OpenObserveConfig {
	t.Helper()
	key := types.NamespacedName{Namespace: "ns", Name: "o2"}
	config := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), key, config)
	config.Spec.ManagementPolicy, config.Generation = dryRun, 2
	if err := k8s.Update(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	if _, err := (&OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	_ = k8s.Get(context.Background(), key, config)
	return config
}

func TestDryRunConfigPlansNoChangeAndStaysUsable(t *testing.T) {
	o2, url := readOnlyServer(t, emptyServer())
	k8s := dryRunCluster(t, url)
	config := dryRunConfig(t, k8s)
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("a DryRun Config sent writes: %v", w)
	}
	if p := config.Status.PlannedChanges; p == nil || p.Action != o2operator.PlanActionNoChange || p.ObservedGeneration != 2 {
		t.Fatalf("plannedChanges = %+v, want NoChange for generation 2", p)
	}
	ready := meta.FindStatusCondition(config.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != o2operator.ReasonValidated || ready.ObservedGeneration != 2 {
		t.Fatalf("Ready = %+v, want True Validated for generation 2, as in Enforce", ready)
	}
	if _, err := resolveReadyConfig(context.Background(), k8s, cfgRef, "ns"); err != nil {
		t.Errorf("a resource cannot use the DryRun Config: %v", err)
	}
}

func TestDryRunConfigWithAFailedCheckPlansUnknown(t *testing.T) {
	o2, url := readOnlyServer(t, map[string]http.HandlerFunc{})
	k8s := dryRunCluster(t, url)
	config := dryRunConfig(t, k8s)
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("a DryRun Config sent writes: %v", w)
	}
	if p := config.Status.PlannedChanges; p == nil || p.Action != o2operator.PlanActionUnknown {
		t.Fatalf("plannedChanges = %+v, want Unknown when the connection check fails", p)
	}
	if ready := meta.FindStatusCondition(config.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionFalse {
		t.Fatalf("Ready = %+v, want False as Enforce reports a failed check", ready)
	}
}

// alertServer is a fake OpenObserve holding folder team-a and, when withAlert, alert a in it.
func alertServer(withFolder, withAlert bool) map[string]http.HandlerFunc {
	h := emptyServer()
	if withFolder {
		h["GET /api/v2/default/folders/alerts"] = answer(`{"list":[{"folderId":"f1","name":"team-a","description":""}]}`)
	}
	h["GET /api/default/alerts/destinations"] = answer(`[{"name":"hook","type":"http","url":"https://hooks.example.com"}]`)
	if withAlert {
		h["GET /api/v2/default/alerts"] = answer(`{"list":[{"alert_id":"id1","name":"a","folder_id":"f1","folder_name":"team-a"}]}`)
		h["GET /api/v2/default/alerts/id1"] = answer(`{"id":"id1","name":"a","stream_name":"app","stream_type":"logs","is_real_time":true,` +
			`"enabled":true,"destinations":["hook"],"query_condition":{"type":"custom","conditions":{"and":[]}},"trigger_condition":{"period":10,"frequency":1,"threshold":3,"operator":">="}}`)
	}
	return h
}

func dryRunAlert() *o2operator.OpenObserveAlert {
	return &o2operator.OpenObserveAlert{ObjectMeta: meta1("a"), Spec: o2operator.OpenObserveAlertSpec{ConfigRef: cfgRef, Name: "a",
		StreamName: "app", StreamType: "logs", FolderName: "team-a", Destinations: []string{"hook"}, Enabled: true, ManagementPolicy: dryRun}}
}

func reconcileAlert(t *testing.T, k8s client.Client) *o2operator.OpenObserveAlert {
	t.Helper()
	key := types.NamespacedName{Namespace: "ns", Name: "a"}
	if _, err := (&AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &o2operator.OpenObserveAlert{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDryRunPlansAFolderToCreateInsteadOfCreatingIt(t *testing.T) {
	o2, url := readOnlyServer(t, alertServer(false, false))
	got := reconcileAlert(t, dryRunCluster(t, url, dryRunAlert()))
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("DryRun sent writes: %v", w)
	}
	p := got.Status.PlannedChanges
	if p == nil || p.Action != o2operator.PlanActionCreate {
		t.Fatalf("plannedChanges = %+v, want Create", p)
	}
	found := false
	for _, c := range p.Changes {
		found = found || c.Path == "folders.alerts.team-a"
	}
	if !found {
		t.Errorf("the folder Enforce would create is not a planned change: %+v", p.Changes)
	}
}

func TestDryRunToEnforceSyncsAndClearsThePlan(t *testing.T) {
	h := alertServer(true, false)
	// Enforce's lookup finds no alert of the name, so its next request is the create.
	h["GET /api/v2/default/alerts"] = answer(`{"list":[]}`)
	o2, url := readOnlyServer(t, h)
	k8s := dryRunCluster(t, url, dryRunAlert())
	if got := reconcileAlert(t, k8s); got.Status.PlannedChanges == nil {
		t.Fatal("no plan in DryRun")
	}
	alert := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "a"}, alert)
	alert.Spec.ManagementPolicy = o2operator.ManagementPolicyEnforce
	alert.Generation = 2
	if err := k8s.Update(context.Background(), alert); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: "ns", Name: "a"}
	// The fake refuses every write with 418, so the reconcile ends in CreateFailed after sending the create.
	_, err := (&AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), key, got)
	if w := o2.violations(); len(w) != 1 || w[0] != "POST /api/v2/default/alerts" {
		t.Fatalf("after the flip Enforce sent %v, want exactly the alert create", w)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); err == nil || ready == nil || ready.Reason != o2operator.ReasonCreateFailed {
		t.Errorf("err %v, Ready %+v; want the refused create reported as CreateFailed", err, ready)
	}
	if got.Status.PlannedChanges != nil {
		t.Errorf("Enforce kept the DryRun plan: %+v", got.Status.PlannedChanges)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready != nil && ready.Reason == o2operator.ReasonDryRun {
		t.Errorf("Enforce kept Ready reason DryRun")
	}
}

func TestDryRunDeleteReleasesWithoutDeleting(t *testing.T) {
	for _, withID := range []bool{false, true} {
		t.Run(fmt.Sprintf("withID=%t", withID), func(t *testing.T) {
			o2, url := readOnlyServer(t, alertServer(true, true))
			alert := dryRunAlert()
			alert.Finalizers = []string{alertFinalizer}
			now := metav1.Now()
			alert.DeletionTimestamp = &now
			if withID {
				alert.Status.OpenObserveID, alert.Status.Organization = "id1", "default"
			}
			k8s := dryRunCluster(t, url, alert)
			rec := record.NewFakeRecorder(10)
			SetFinalizerEvents(rec)
			defer SetFinalizerEvents(nil)
			key := types.NamespacedName{Namespace: "ns", Name: "a"}
			if _, err := (&AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			if w := o2.violations(); len(w) > 0 {
				t.Fatalf("a DryRun delete sent: %v", w)
			}
			if err := k8s.Get(context.Background(), key, &o2operator.OpenObserveAlert{}); err == nil {
				t.Fatal("the finalizer was kept")
			}
			select {
			case e := <-rec.Events:
				if !withID || !strings.Contains(e, o2operator.ReasonLeftInOpenObserve) {
					t.Errorf("event %q for withID=%t", e, withID)
				}
			default:
				if withID {
					t.Error("no LeftInOpenObserve event for an alert an earlier Enforce wrote")
				}
			}
		})
	}
}

func TestDryRunNeverShowsSecretValues(t *testing.T) {
	const secretValue = "Bearer super-secret-token-value"
	h := emptyServer()
	h["GET /api/default/alerts/destinations"] = answer(`[{"name":"d","type":"http","url":"https://hooks.example.com/x","method":"post",` +
		`"headers":{"Authorization":"Bearer old-server-token"}}]`)
	o2, url := readOnlyServer(t, h)
	headers := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "hdr", Namespace: "ns", Labels: map[string]string{o2operator.DestinationHeadersLabel: "true"}},
		Data: map[string][]byte{"auth": []byte(secretValue)}}
	dest := &o2operator.OpenObserveDestination{ObjectMeta: meta1("d"), Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: cfgRef, Name: "d",
		Type: "http", URL: "https://hooks.example.com/x", ManagementPolicy: dryRun,
		HeadersFrom: []o2operator.HeaderFromSecret{{Name: "Authorization", ValueFrom: o2operator.SecretKeyRef{Name: "hdr", Key: "auth"}}}}}
	k8s := dryRunCluster(t, url, dest, headers)
	key := types.NamespacedName{Namespace: "ns", Name: "d"}
	if _, err := (&DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("DryRun sent writes: %v", w)
	}
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), key, got)
	raw, _ := json.Marshal(got.Status)
	for _, leaked := range []string{"super-secret-token-value", "old-server-token", "p\"", "u@example.com"} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("status holds %q: %s", leaked, raw)
		}
	}
	p := got.Status.PlannedChanges
	if p == nil || p.Action != o2operator.PlanActionUpdate {
		t.Fatalf("plannedChanges = %+v, want Update", p)
	}
	listed := false
	for _, c := range p.Changes {
		if c.Path == "spec.headers.Authorization" {
			listed = true
			if !c.Secret || c.Server != "" || c.Desired != "" {
				t.Errorf("the resolved header is shown: %+v", c)
			}
		}
	}
	if !listed {
		t.Errorf("the changed resolved header is not listed: %+v", p.Changes)
	}
}

func TestDryRunHidesSyntheticCredentials(t *testing.T) {
	h := emptyServer()
	h["GET /api/default/synthetics"] = answer(`{"checks":[{"id":"s1","name":"syn","folder_id":"default","enabled":true}],"total":1}`)
	h["GET /api/default/synthetics/s1"] = answer(`{"id":"s1","folder_id":"default","name":"syn","type":"http","target":"https://example.com",` +
		`"config":{},"frequency":{"type":"minutes","interval":5},"enabled":true,"auth":{"type":"bearer","token":"old-server-token"},"variables":[]}`)
	o2, url := readOnlyServer(t, h)
	creds := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "syn-auth", Namespace: "ns"}, Data: map[string][]byte{"token": []byte("new-secret-token")}}
	syn := &o2operator.OpenObserveSynthetic{ObjectMeta: meta1("syn"), Spec: o2operator.OpenObserveSyntheticSpec{ConfigRef: cfgRef, Name: "syn",
		Type: "http", Target: "https://example.com", Enabled: true, Adopt: true, ManagementPolicy: dryRun,
		Auth: &o2operator.SyntheticAuth{Type: "bearer", SecretRef: &o2operator.SyntheticAuthSecretRef{Name: "syn-auth"}}}}
	k8s := dryRunCluster(t, url, syn, creds)
	key := types.NamespacedName{Namespace: "ns", Name: "syn"}
	if _, err := (&SyntheticReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("DryRun sent writes: %v", w)
	}
	got := &o2operator.OpenObserveSynthetic{}
	_ = k8s.Get(context.Background(), key, got)
	raw, _ := json.Marshal(got.Status)
	for _, leaked := range []string{"new-secret-token", "old-server-token"} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("status holds %q: %s", leaked, raw)
		}
	}
	p := got.Status.PlannedChanges
	if p == nil || p.Action != o2operator.PlanActionUpdate {
		t.Fatalf("plannedChanges = %+v, want Update for the changed token", p)
	}
	secret := false
	for _, c := range p.Changes {
		if strings.HasPrefix(c.Path, "spec.auth") {
			secret = secret || (c.Secret && c.Server == "" && c.Desired == "")
		}
	}
	if !secret {
		t.Errorf("the changed token is not listed as a hidden secret: %+v", p.Changes)
	}
}

func TestDryRunConfigNeverShowsCredentials(t *testing.T) {
	_, url := readOnlyServer(t, emptyServer())
	k8s := dryRunCluster(t, url)
	key := types.NamespacedName{Namespace: "ns", Name: "o2"}
	config := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), key, config)
	config.Spec.ManagementPolicy, config.Generation = dryRun, 2
	_ = k8s.Update(context.Background(), config)
	_, _ = (&OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	_ = k8s.Get(context.Background(), key, config)
	raw, _ := json.Marshal(config.Status.PlannedChanges)
	if config.Status.PlannedChanges == nil || strings.Contains(string(raw), "u@example.com") || strings.Contains(string(raw), `"p"`) {
		t.Errorf("a DryRun Config's plan is missing or shows its credentials: %s", raw)
	}
}
