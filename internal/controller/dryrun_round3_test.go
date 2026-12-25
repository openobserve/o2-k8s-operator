package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func TestDryRunF1EmailsFromSecretsAreWithheldWhateverTheyContain(t *testing.T) {
	const email = `R&D<"x\y>@corp.example`
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "oncall-email", Namespace: "ns"}, Data: map[string][]byte{"email": []byte(email)}}
	team := dryRunCases()["OncallTeam"].obj.(*o2operator.OpenObserveOncallTeam)
	team.Spec.Adopt, team.Spec.Timezone = true, "UTC"
	team.Spec.Members = []o2operator.OncallPerson{{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "oncall-email", Key: "email"}}, {Email: "plain@example.test"}}
	p, ready, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/oncall/teams":             answer(`[{"id":"T1","name":"ot","timezone":"UTC"}]`),
		"GET /api/default/oncall/teams/T1/members":  answer(`[{"user_email":"previous@example.test"}]`),
		"GET /api/default/oncall/teams/T1/schedule": answer(`{"rotations":[]}`),
		"GET /api/default/oncall/teams/T1/policy":   answer(`{"rungs":[]}`),
		"GET /api/default/oncall/teams/T1/channel":  answer(`{}`),
	}, team, dryRunCases()["OncallTeam"].rec, secret)
	raw, _ := json.Marshal(p)
	for _, piece := range []string{"corp.example", "R&D", `R\u0026D`, "previous@example.test"} {
		if strings.Contains(string(raw), piece) || strings.Contains(ready.Message, piece) {
			t.Errorf("the plan shows %q from a Secret-filled field: %s", piece, raw)
		}
	}
	if p.Action != o2operator.PlanActionUpdate || len(p.Changes) == 0 {
		t.Fatalf("plan = %+v, want Update listing the members change", p)
	}
	for _, c := range p.Changes {
		if strings.HasPrefix(c.Path, "spec.members") && (!c.Secret || c.Server != "" || c.Desired != "") {
			t.Errorf("a change of a Secret-filled field shows values: %+v", c)
		}
	}
}

// statusPageAt is a DryRun StatusPage recorded as page P1 on the server at url.
func statusPageAt(url string) *o2operator.OpenObserveStatusPage {
	page := dryRunCases()["StatusPage"].obj.(*o2operator.OpenObserveStatusPage)
	page.Status.StatusPageID, page.Status.Organization, page.Status.Endpoint = "P1", "default", openobserve.CanonicalEndpoint(url)
	return page
}

// reconcilePage reconciles page once against a fake holding P1 and returns its plan and Ready.
func reconcilePage(t *testing.T, server map[string]http.HandlerFunc, page func(url string) *o2operator.OpenObserveStatusPage,
	extra ...client.Object) (*o2operator.PlannedChanges, *metav1.Condition) {
	t.Helper()
	o2, url := readOnlyServer(t, withOrg(server))
	obj := page(url)
	k8s := dryRunCluster(t, url, append([]client.Object{obj}, extra...)...)
	key := types.NamespacedName{Namespace: "ns", Name: obj.Name}
	if _, err := dryRunCases()["StatusPage"].rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("DryRun sent writes: %v", w)
	}
	got := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), key, got)
	return got.Status.PlannedChanges, meta.FindStatusCondition(got.Status.Conditions, "Ready")
}

func TestDryRunF10ExistingPageWithAFailingCheckPlansTheDraft(t *testing.T) {
	p, _ := reconcilePage(t, map[string]http.HandlerFunc{"GET /api/default/status_pages/P1": answer(`{"id":"P1","name":"sp","slug":"sp"}`)},
		func(url string) *o2operator.OpenObserveStatusPage {
			page := statusPageAt(url)
			page.Spec.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}}
			return page
		})
	if p == nil || p.Action != o2operator.PlanActionUnknown || !hasChange(p, "visibility") || !strings.Contains(p.Message, "draft") {
		t.Errorf("plan = %+v, want Unknown listing the draft Enforce sets", p)
	}
}

func TestDryRunF16PageChecksNameEnforcesReasonAndRetryTemporaryReads(t *testing.T) {
	p, _ := reconcilePage(t, map[string]http.HandlerFunc{}, func(url string) *o2operator.OpenObserveStatusPage {
		page := dryRunCases()["StatusPage"].obj.(*o2operator.OpenObserveStatusPage)
		page.Spec.Visibility, page.Spec.PasswordSecretRef = "password", &o2operator.StatusPageSecretKeyRef{Name: "missing"}
		return page
	})
	if p == nil || !strings.Contains(p.Message, o2operator.ReasonSecretError) {
		t.Errorf("plan = %+v, want the reason Enforce reports, SecretError", p)
	}
	syn := &o2operator.OpenObserveSynthetic{ObjectMeta: meta1("syn"), Spec: o2operator.OpenObserveSyntheticSpec{ConfigRef: cfgRef, Name: "syn"},
		Status: o2operator.OpenObserveSyntheticStatus{SyntheticID: "K1", ObservedGeneration: 1, Organization: "default",
			Conditions: []metav1.Condition{{Type: "Synced", Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: o2operator.ReasonSynced}}}}
	_, ready := reconcilePage(t, map[string]http.HandlerFunc{
		"GET /api/default/synthetics/K1": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) },
	}, func(url string) *o2operator.OpenObserveStatusPage {
		page := dryRunCases()["StatusPage"].obj.(*o2operator.OpenObserveStatusPage)
		page.Spec.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"syn"}}}
		return page
	}, syn)
	if ready == nil || ready.Reason != o2operator.ReasonPlanFailed {
		t.Errorf("Ready = %+v, want PlanFailed for a temporary read failure, retried soon", ready)
	}
}

func TestDryRunF11SingletonRecordsANewOrganizationAndEndpoint(t *testing.T) {
	tc := dryRunCases()["OrgSettings"]
	s := tc.obj.(*o2operator.OpenObserveOrgSettings)
	_, _, k8s := planOf(t, map[string]http.HandlerFunc{"GET /api/default/settings": answer(settingsBody)}, s, tc.rec)
	key := types.NamespacedName{Namespace: "ns", Name: s.Name}
	got := &o2operator.OpenObserveOrgSettings{}
	_ = k8s.Get(context.Background(), key, got)
	// The plan is unchanged when the Config is re-pointed, so only the organization and endpoint differ from the stored status.
	got.Status.Organization, got.Status.Endpoint = "old", "https://old.example.com"
	if err := k8s.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_, _ = tc.rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.Organization != "default" || strings.Contains(got.Status.Endpoint, "old.example.com") {
		t.Errorf("status keeps organization %q and endpoint %q", got.Status.Organization, got.Status.Endpoint)
	}
}

func TestDryRunF12AssociationRemovalIsListedWhenTheNewStreamIsMissing(t *testing.T) {
	a := dryRunCases()["StreamPatternAssociation"].obj.(*o2operator.OpenObserveStreamPatternAssociation)
	a.Spec.StreamName, a.Spec.PatternID = "app2", "p1"
	a.Status = o2operator.OpenObserveStreamPatternAssociationStatus{PatternID: "P0", StreamName: "app", StreamType: "logs", Field: "msg", Organization: "default"}
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/re_patterns": answer(`{"patterns":[{"id":"p1","name":"rp","description":"","pattern":"x"}]}`),
	}, a, dryRunCases()["StreamPatternAssociation"].rec)
	if p.Action != o2operator.PlanActionUnknown || !hasChange(p, "associations.logs.app.msg.P0") || !strings.Contains(p.Message, o2operator.ReasonStreamNotFound) {
		t.Errorf("plan = %+v, want Unknown naming StreamNotFound with the removal of P0 listed", p)
	}
}

func TestDryRunF13BindingWaitingForAnOrgChangePlansNothing(t *testing.T) {
	tc := prbCase(existingCase{dryRunCase: dryRunCases()["PrometheusRuleBinding"]})
	b := tc.obj.(*o2operator.PrometheusRuleBinding)
	b.Status.Organization = "old"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/streams":   answer(`{"list":[]}`),
		"GET /api/v2/default/alerts": answer(`{"list":[]}`),
	}, b, tc.rec)
	if p.Action != o2operator.PlanActionUnknown || len(p.Changes) != 0 || !strings.Contains(p.Message, o2operator.ReasonOrgChangeWaiting) {
		t.Errorf("plan = %+v, want Unknown naming OrgChangeWaiting with no changes", p)
	}
}

func TestDryRunF14NoOrgMoveDeleteOnAnotherServer(t *testing.T) {
	tc := dryRunCases()["Function"]
	f := tc.obj.(*o2operator.OpenObserveFunction)
	f.Status.OpenObserveFunctionID, f.Status.Organization, f.Status.Endpoint = "f", "old", "https://other.example.com"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{"GET /api/default/functions": answer(`{"list":[]}`)}, f, tc.rec)
	for _, c := range p.Changes {
		if strings.HasPrefix(c.Path, "organizations.") {
			t.Errorf("a delete on another server is planned: %+v", c)
		}
	}
}

func TestDryRunF15DashboardMovesIntoAFolderEnforceCreates(t *testing.T) {
	d := dryRunCases()["Dashboard"].obj.(*o2operator.OpenObserveDashboard)
	d.Spec.FolderName = "newf"
	d.Status.DashboardID, d.Status.FolderID, d.Status.Organization, d.Status.AppliedOrg = "D1", "default", "default", "default"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/dashboards":    answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"db"}]}`),
		"GET /api/default/dashboards/D1": answer(`{"v8":{"dashboardId":"D1","title":"db"},"version":8,"hash":"h1"}`),
	}, d, dashboardRec)
	if !hasChange(p, "folders.dashboards.newf") || !hasChange(p, "spec.folderName") {
		t.Errorf("plan = %+v, want the folder created and the dashboard moved into it", p)
	}
}

func TestDryRunF17DomainPlansEnforcesStops(t *testing.T) {
	tc := dryRunCases()["StatusPageDomain"]
	moved := tc.obj.DeepCopyObject().(*o2operator.OpenObserveStatusPageDomain)
	moved.Status.DomainID, moved.Status.Organization, moved.Status.Endpoint = "D1", "default", "https://other.example.com"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{}, moved, tc.rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonServerChanged) {
		t.Errorf("plan = %+v, want Unknown naming ServerChanged", p)
	}
	page := &o2operator.OpenObserveStatusPage{ObjectMeta: meta1("page"), Spec: o2operator.OpenObserveStatusPageSpec{ConfigRef: cfgRef, Name: "page"},
		Status: o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}}
	ref := tc.obj.DeepCopyObject().(*o2operator.OpenObserveStatusPageDomain)
	ref.Spec.StatusPageID, ref.Spec.StatusPageRef = "", "page"
	p, _, _ = planOf(t, map[string]http.HandlerFunc{"GET /api/default/status_pages/P1/domains": answer(`[]`)}, ref, tc.rec, page)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonChildNotReady) {
		t.Errorf("plan = %+v, want Unknown naming ChildNotReady for a page that has not synced", p)
	}
}

func TestDryRunF18RecordedSLOGoneRunsTheAccessCheck(t *testing.T) {
	tc := dryRunCases()["SLO"]
	slo := tc.obj.(*o2operator.OpenObserveSLO)
	slo.Status.SloID, slo.Status.Organization = "S1", "default"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": answer(`{"list":[]}`),
		"GET /api/default/slos/o2-operator-access-check": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"forbidden"}`, http.StatusForbidden)
		},
	}, slo, tc.rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonSLOAccessDenied) {
		t.Errorf("plan = %+v, want Unknown naming SLOAccessDenied", p)
	}
}
