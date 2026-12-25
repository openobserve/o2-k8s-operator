package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// planOf reconciles obj once with rec against server and returns its plan; any write to OpenObserve fails the test.
func planOf(t *testing.T, server map[string]http.HandlerFunc, obj dryRunObject, rec func(client.Client) reconcile.Reconciler,
	extra ...client.Object) (*o2operator.PlannedChanges, *metav1.Condition, client.Client) {
	t.Helper()
	o2, url := readOnlyServer(t, withOrg(server))
	k8s := dryRunCluster(t, url, append([]client.Object{obj}, extra...)...)
	key := types.NamespacedName{Namespace: "ns", Name: obj.GetName()}
	if _, err := rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("DryRun sent writes: %v", w)
	}
	got := obj.DeepCopyObject().(dryRunObject)
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	conds, planned := got.PlanStatus()
	if *planned == nil {
		t.Fatalf("no plan; conditions %+v", *conds)
	}
	return *planned, meta.FindStatusCondition(*conds, "Ready"), k8s
}

// hasChange reports whether p lists a change at path.
func hasChange(p *o2operator.PlannedChanges, path string) bool {
	for _, c := range p.Changes {
		if c.Path == path {
			return true
		}
	}
	return false
}

func alertRec(c client.Client) reconcile.Reconciler {
	return &AlertReconciler{Client: c, Scheme: c.Scheme()}
}

func dashboardRec(c client.Client) reconcile.Reconciler {
	return &DashboardReconciler{Client: c, Scheme: c.Scheme()}
}

func TestDryRunR01OncallEmailsFromSecretsAreWithheld(t *testing.T) {
	team := dryRunCases()["OncallTeam"].obj.(*o2operator.OpenObserveOncallTeam)
	team.Spec.Adopt, team.Spec.Timezone = true, "UTC"
	team.Spec.Members = []o2operator.OncallPerson{{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "creds", Key: "username"}}}
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/oncall/teams":             answer(`[{"id":"T1","name":"ot","timezone":"UTC"}]`),
		"GET /api/default/oncall/teams/T1/members":  answer(`[{"user_email":"previous@example.test"}]`),
		"GET /api/default/oncall/teams/T1/schedule": answer(`{"rotations":[]}`),
		"GET /api/default/oncall/teams/T1/policy":   answer(`{"rungs":[]}`),
		"GET /api/default/oncall/teams/T1/channel":  answer(`{}`),
	}, team, dryRunCases()["OncallTeam"].rec)
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "u@example.com") || strings.Contains(string(raw), "previous@example.test") {
		t.Fatalf("the plan shows a Secret-derived email: %s", raw)
	}
	if !hasChange(p, "spec.members.0.email") {
		t.Errorf("the changed member is not listed: %+v", p.Changes)
	}
}

func TestDryRunR02OrgMovePlansTheOldAlertsDelete(t *testing.T) {
	alert := dryRunAlert()
	alert.Status.OpenObserveID, alert.Status.Organization, alert.Status.AppliedOrg = "A1", "old", "old"
	p, _, _ := planOf(t, alertServer(true, false), alert, alertRec)
	if !hasChange(p, "organizations.old.alerts.A1") {
		t.Errorf("the delete Enforce makes in the old organization is not planned: %+v", p)
	}
}

func TestDryRunR03PatternChangePlansTheRemovalAndTheAdoptGuard(t *testing.T) {
	a := dryRunCases()["StreamPatternAssociation"].obj.(*o2operator.OpenObserveStreamPatternAssociation)
	a.Status = o2operator.OpenObserveStreamPatternAssociationStatus{PatternID: "P0", StreamName: "app", StreamType: "logs", Field: "msg", Organization: "default"}
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/re_patterns":        answer(`{"patterns":[{"id":"p1","name":"rp","description":"","pattern":"x"}]}`),
		"GET /api/default/streams/app/schema": answer(`{"name":"app","pattern_associations":[{"field":"msg","pattern_id":"p1","policy":"Redact","apply_at":"AtIngestion"}]}`),
	}, a, dryRunCases()["StreamPatternAssociation"].rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonAssociationExists) ||
		!hasChange(p, "associations.logs.app.msg.P0") {
		t.Errorf("plan = %+v, want Unknown naming AssociationExists with the removal of P0 listed", p)
	}
}

func TestDryRunR04DashboardFolderMoveIsPlanned(t *testing.T) {
	d := dryRunCases()["Dashboard"].obj.(*o2operator.OpenObserveDashboard)
	d.Spec.FolderName = "teamB"
	d.Status.DashboardID, d.Status.FolderID, d.Status.Organization, d.Status.AppliedOrg = "D1", "default", "default", "default"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/folders/dashboards/name/teamB": answer(`{"folderId":"fB","name":"teamB"}`),
		"GET /api/default/dashboards":                       answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"db"}]}`),
		"GET /api/default/dashboards/D1":                    answer(`{"v8":{"dashboardId":"D1","title":"db"},"version":8,"hash":"h1"}`),
	}, d, dashboardRec)
	if p.Action != o2operator.PlanActionUpdate || !hasChange(p, "spec.folderName") {
		t.Errorf("plan = %+v, want Update with the folder move", p)
	}
}

func TestDryRunR06StatusPageWithAMissingSyntheticIsUnknown(t *testing.T) {
	page := dryRunCases()["StatusPage"].obj.(*o2operator.OpenObserveStatusPage)
	page.Spec.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}}
	p, _, _ := planOf(t, map[string]http.HandlerFunc{"GET /api/default/status_pages": answer(`{"pages":[],"total":0}`)}, page,
		dryRunCases()["StatusPage"].rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonChildNotReady) || !strings.Contains(p.Message, "api-check") {
		t.Errorf("plan = %+v, want Unknown naming ChildNotReady and api-check", p)
	}
}

func TestDryRunR07UnadoptedDomainClaimIsDomainExists(t *testing.T) {
	d := dryRunCases()["StatusPageDomain"].obj.(*o2operator.OpenObserveStatusPageDomain)
	d.Spec.Domain = "status.acme.com"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/status_pages/page1/domains": answer(`[` + fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v", true, "pending") + `]`),
	}, d, dryRunCases()["StatusPageDomain"].rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonDomainExists) {
		t.Errorf("plan = %+v, want Unknown naming DomainExists", p)
	}
}

func TestDryRunR08FleetConfigPlansTheVersionEnforcePublishes(t *testing.T) {
	fc := dryRunCases()["FleetConfig"].obj.(*o2operator.OpenObserveFleetConfig)
	fc.Spec.Adopt, fc.Spec.YAML = true, "# a comment\nreceivers: {}\n"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/configs/fc":            answer(`{"id":"fc","description":"","latest_version":1}`),
		"GET /api/default/fleet/configs/fc/versions/1": answer(`{"yaml":"receivers: {}\n"}`),
	}, fc, dryRunCases()["FleetConfig"].rec)
	if p.Action != o2operator.PlanActionUpdate || !hasChange(p, "version") {
		t.Errorf("plan = %+v, want Update with the version Enforce publishes", p)
	}
}

func TestDryRunR09PlaceholderInAHeaderSecretIsUnresolvedCredentials(t *testing.T) {
	headers := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "hdr", Namespace: "ns", Labels: map[string]string{o2operator.DestinationHeadersLabel: "true"}},
		Data: map[string][]byte{"auth": []byte("Bearer REDACTED_BY_O2_EXPORT")}}
	d := dryRunCases()["Destination"].obj.(*o2operator.OpenObserveDestination)
	d.Spec.HeadersFrom = []o2operator.HeaderFromSecret{{Name: "Authorization", ValueFrom: o2operator.SecretKeyRef{Name: "hdr", Key: "auth"}}}
	p, _, _ := planOf(t, map[string]http.HandlerFunc{}, d, dryRunCases()["Destination"].rec, headers)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonUnresolvedCredentials) {
		t.Errorf("plan = %+v, want Unknown naming UnresolvedCredentials", p)
	}
}

func TestDryRunR10LeavingDryRunDropsItsSyncedCondition(t *testing.T) {
	tc := dryRunCases()["Folder"]
	_, _, k8s := planOf(t, map[string]http.HandlerFunc{}, tc.obj, tc.rec)
	key := types.NamespacedName{Namespace: "ns", Name: tc.obj.GetName()}
	f := &o2operator.OpenObserveFolder{}
	_ = k8s.Get(context.Background(), key, f)
	f.Spec.ManagementPolicy, f.Generation = o2operator.ManagementPolicyEnforce, 2
	if err := k8s.Update(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	_, _ = tc.rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	_ = k8s.Get(context.Background(), key, f)
	if s := meta.FindStatusCondition(f.Status.Conditions, "Synced"); s != nil && s.Reason == o2operator.ReasonDryRun {
		t.Errorf("Synced still says DryRun after the flip: %+v", s)
	}
}

func TestDryRunR11SingletonLeavingDryRunDropsThePlanOnAnEarlyStop(t *testing.T) {
	tc := dryRunCases()["OrgSettings"]
	_, _, k8s := planOf(t, map[string]http.HandlerFunc{"GET /api/default/settings": answer(settingsBody)}, tc.obj, tc.rec)
	config := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, config)
	config.Annotations = nil
	_ = k8s.Update(context.Background(), config)
	key := types.NamespacedName{Namespace: "ns", Name: tc.obj.GetName()}
	s := &o2operator.OpenObserveOrgSettings{}
	_ = k8s.Get(context.Background(), key, s)
	s.Spec.ManagementPolicy, s.Generation = o2operator.ManagementPolicyObserve, 2
	_ = k8s.Update(context.Background(), s)
	_, _ = tc.rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	_ = k8s.Get(context.Background(), key, s)
	if s.Status.PlannedChanges != nil {
		t.Errorf("Observe kept the DryRun plan after consent was withdrawn: %+v", s.Status.PlannedChanges)
	}
}

func TestDryRunR12PlanReadsTheOrganizationEnforceSyncsInto(t *testing.T) {
	d := dryRunCases()["Dashboard"].obj.(*o2operator.OpenObserveDashboard)
	d.Spec.FolderName = ""
	d.Status.DashboardID, d.Status.FolderID, d.Status.Organization, d.Status.AppliedOrg = "D1", "default", "team", "default"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/team/dashboards":    answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"db"}]}`),
		"GET /api/team/dashboards/D1": answer(`{"v8":{"dashboardId":"D1","title":"db"},"version":8,"hash":"h1"}`),
	}, d, dashboardRec)
	if p.Action != o2operator.PlanActionUpdate && p.Action != o2operator.PlanActionNoChange {
		t.Errorf("plan = %+v; Enforce keeps the recorded organization team and updates D1 there", p)
	}
}

func TestDryRunR13AlertPlanFindsWhereTheAlertIsNow(t *testing.T) {
	alert := dryRunAlert()
	alert.Spec.FolderName = ""
	alert.Status.OpenObserveID, alert.Status.FolderID, alert.Status.Organization, alert.Status.AppliedOrg = "id1", "default", "default", "default"
	h := alertServer(true, true)
	h["GET /api/v2/default/alerts"] = func(w http.ResponseWriter, r *http.Request) {
		if f := r.URL.Query().Get("folder"); f != "" && f != "f1" {
			fmt.Fprint(w, `{"list":[]}`)
			return
		}
		fmt.Fprint(w, `{"list":[{"alert_id":"id1","name":"a","folder_id":"f1"}]}`)
	}
	h["GET /api/v2/default/folders/alerts"] = answer(`{"list":[{"folderId":"default","name":"default"},{"folderId":"f1","name":"team-a"}]}`)
	p, _, _ := planOf(t, h, alert, alertRec)
	if !hasChange(p, "spec.folderName") {
		t.Errorf("plan = %+v, want the move Enforce makes from f1 back to default", p)
	}
}

func TestDryRunR14FleetTokenWithALostSecretIsTokenLost(t *testing.T) {
	ft := dryRunCases()["FleetToken"].obj.(*o2operator.OpenObserveFleetToken)
	ft.Status.TokenID, ft.Status.FleetID = "K1", "fleet1"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/tokens": answer(`{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_1","revoked":false,"fleet":{"id":"fleet1"}}]}`),
	}, ft, dryRunCases()["FleetToken"].rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonTokenLost) {
		t.Errorf("plan = %+v, want Unknown naming TokenLost", p)
	}
}

func TestDryRunR15SLOCreateRunsTheAccessCheck(t *testing.T) {
	slo := dryRunCases()["SLO"].obj.(*o2operator.OpenObserveSLO)
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": answer(`{"list":[]}`),
		"GET /api/default/slos/o2-operator-access-check": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"forbidden"}`, http.StatusForbidden)
		},
	}, slo, dryRunCases()["SLO"].rec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonSLOAccessDenied) {
		t.Errorf("plan = %+v, want Unknown naming SLOAccessDenied", p)
	}
}

func TestDryRunR16EndedDowntimeGoneFromTheServerIsLeft(t *testing.T) {
	d := dryRunCases()["Downtime"].obj.(*o2operator.OpenObserveDowntime)
	d.Status.DowntimeID, d.Status.State, d.Status.Organization = "DT1", "ended", "default"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{"GET /api/v2/default/downtimes": answer(`{"items":[]}`)}, d, dryRunCases()["Downtime"].rec)
	if p.Action != o2operator.PlanActionNoChange {
		t.Errorf("plan = %+v, want NoChange: Enforce never recreates a finished downtime", p)
	}
}

func TestDryRunR17IngestionTokenDescriptionIsNotPlanned(t *testing.T) {
	it := dryRunCases()["IngestionToken"].obj.(*o2operator.OpenObserveIngestionToken)
	it.Spec.Adopt, it.Spec.Description = true, "new"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/ingestion-tokens": answer(`{"data":[{"name":"it","description":"old","enabled":true,"token":"T","is_default":false}]}`),
	}, it, dryRunCases()["IngestionToken"].rec)
	if p.Action != o2operator.PlanActionNoChange || hasChange(p, "spec.description") {
		t.Errorf("plan = %+v, want NoChange: Enforce never changes a token's description", p)
	}
}

func TestDryRunR24TerminalDeleteReasonsAreNotRetryable(t *testing.T) {
	for _, r := range o2operator.Reasons {
		if (r.Reason == o2operator.ReasonNotDisabled || r.Reason == o2operator.ReasonNotDeleted) && r.Retryable {
			t.Errorf("%s releases the finalizer and is never retried, but the table says retryable", r.Reason)
		}
	}
}

func TestDryRunF5NamesWithCredentialWordsStayVisible(t *testing.T) {
	tc := dryRunCases()["Dashboard"]
	d := tc.obj.(*o2operator.OpenObserveDashboard)
	d.Spec.FolderName = "secrets-team"
	p, _, _ := planOf(t, map[string]http.HandlerFunc{}, d, tc.rec)
	for _, c := range p.Changes {
		if c.Path == "folders.dashboards.secrets-team" && !c.Secret && c.Desired != "" {
			return
		}
	}
	t.Errorf("a folder named secrets-team is hidden as a secret: %+v", p.Changes)
}
