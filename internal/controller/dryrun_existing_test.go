package controller

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	discoveryfake "k8s.io/client-go/discovery/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// existingCase is a kind's DryRun resource, the server objects it finds, and the action its plan must reach.
type existingCase struct {
	dryRunCase
	server map[string]http.HandlerFunc
	extra  []client.Object
	want   string
}

// withOrg adds the organization list every plan reads first.
func withOrg(h map[string]http.HandlerFunc) map[string]http.HandlerFunc {
	h["GET /api/organizations"] = answer(orgsBody)
	return h
}

// existingCases gives each kind but Config a server holding its object, so the plan body runs past every lookup.
func existingCases() map[string]existingCase {
	base := dryRunCases()
	c := func(kind string, mutate func(o dryRunObject), want string, server map[string]http.HandlerFunc, extra ...client.Object) existingCase {
		tc := base[kind]
		tc.obj = tc.obj.DeepCopyObject().(dryRunObject)
		if mutate != nil {
			mutate(tc.obj)
		}
		return existingCase{dryRunCase: tc, server: withOrg(server), extra: extra, want: want}
	}
	alertBody := `{"id":"id1","name":"a","stream_name":"app","stream_type":"logs","is_real_time":true,"enabled":false,"destinations":["hook"],` +
		`"query_condition":{"type":"custom","conditions":{"and":[]}},"trigger_condition":{"period":10,"frequency":1,"threshold":3,"operator":">="}}`
	childAlert := &o2operator.OpenObserveAlert{ObjectMeta: meta1("a"), Spec: o2operator.OpenObserveAlertSpec{ConfigRef: cfgRef, Name: "a"},
		Status: o2operator.OpenObserveAlertStatus{OpenObserveID: "A1", Organization: "default"}}
	return map[string]existingCase{
		"Alert": c("Alert", nil, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/alerts/destinations":           answer(`[{"name":"hook","type":"http","url":"https://h.example.com"}]`),
			"GET /api/v2/default/folders/alerts/name/team-a": answer(`{"folderId":"f1","name":"team-a"}`),
			"GET /api/v2/default/folders/alerts/f1":          answer(`{"folderId":"f1","name":"team-a"}`),
			"GET /api/v2/default/alerts":                     answer(`{"list":[{"alert_id":"id1","name":"a","folder_id":"f1"}]}`),
			"GET /api/v2/default/alerts/id1":                 answer(alertBody),
		}),
		"AlertTemplate": c("AlertTemplate", nil, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/alerts/templates": answer(`{"list":[{"name":"t","body":"{\"old\":1}","type":"http","isDefault":false}]}`),
		}),
		"Destination": c("Destination", nil, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/alerts/destinations": answer(`[{"name":"d","type":"http","url":"https://hooks.example.com/old","method":"post"}]`),
		}),
		"Function": c("Function", nil, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/functions": answer(`{"list":[{"name":"f","function":".a = 2","params":"row","transType":0}]}`),
		}),
		"Folder": c("Folder", func(o dryRunObject) {
			f := o.(*o2operator.OpenObserveFolder)
			f.Spec.Adopt, f.Spec.Description = true, "new"
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/v2/default/folders/dashboards/name/fo": answer(`{"folderId":"F1","name":"fo","description":"old"}`),
		}),
		"Pipeline": c("Pipeline", nil, "existing", map[string]http.HandlerFunc{
			"GET /api/default/pipelines": answer(`{"list":[{"pipeline_id":"P1","name":"p","enabled":true,"source":{"source_type":"realtime","stream_type":"logs"},` +
				`"nodes":[],"edges":[]}]}`),
		}),
		"Dashboard": c("Dashboard", nil, "existing", map[string]http.HandlerFunc{
			"GET /api/v2/default/folders/dashboards/name/team-a": answer(`{"folderId":"F1","name":"team-a"}`),
			"GET /api/default/dashboards":                        answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"F1","title":"db"}]}`),
			"GET /api/default/dashboards/D1":                     answer(`{"v8":{"dashboardId":"D1","title":"db"},"version":8,"hash":"h1"}`),
		}),
		"Stream": c("Stream", func(o dryRunObject) {
			s := o.(*o2operator.OpenObserveStream)
			days := int64(30)
			s.Spec.Adopt, s.Spec.DataRetentionDays = true, &days
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/streams/s/schema": answer(`{"name":"s","stream_type":"logs","settings":{"data_retention":7}}`),
		}),
		"SavedView": c("SavedView", func(o dryRunObject) { o.(*o2operator.OpenObserveSavedView).Spec.Adopt = true }, o2operator.PlanActionUpdate,
			map[string]http.HandlerFunc{
				"GET /api/default/savedviews":    answer(`{"views":[{"view_id":"V1","view_name":"v","view_type":"logs"}]}`),
				"GET /api/default/savedviews/V1": answer(`{"view_id":"V1","view_name":"v","view_type":"logs","data":{"query":"old"}}`),
			}),
		"CompositeAlert": c("CompositeAlert", func(o dryRunObject) {
			ca := o.(*o2operator.OpenObserveCompositeAlert)
			ca.Spec.Adopt, ca.Spec.Expression = true, "{a}"
		}, "existing",
			map[string]http.HandlerFunc{
				"GET /api/v2/default/alerts": answer(`{"list":[{"alert_id":"C1","name":"ca","folder_id":"default"}]}`),
				"GET /api/v2/default/alerts/C1": answer(`{"id":"C1","name":"ca","alert_type":"composite","enabled":false,"folder_id":"default",` +
					`"composite_condition":{"expression":"A1","warning_counts_as_firing":true,"stale_child_policy":"use_last_state"},"destinations":[],"tags":[]}`),
			}, childAlert),
		"Synthetic": c("Synthetic", func(o dryRunObject) { o.(*o2operator.OpenObserveSynthetic).Spec.Adopt = true }, "existing",
			map[string]http.HandlerFunc{
				"GET /api/default/synthetics": answer(`{"checks":[{"id":"s1","name":"syn","folder_id":"default","enabled":true}],"total":1}`),
				"GET /api/default/synthetics/s1": answer(`{"id":"s1","folder_id":"default","name":"syn","type":"http","target":"https://old.example.com",` +
					`"config":{},"frequency":{"type":"minutes","interval":5},"enabled":true,"variables":[]}`),
			}),
		"StatusPage": c("StatusPage", func(o dryRunObject) { o.(*o2operator.OpenObserveStatusPage).Spec.Adopt = true }, o2operator.PlanActionUnknown,
			map[string]http.HandlerFunc{
				"GET /api/default/status_pages": answer(`{"pages":[{"id":"P1","name":"sp","slug":"sp"}],"total":1}`),
			}),
		"StatusPageDomain": c("StatusPageDomain", func(o dryRunObject) {
			o.(*o2operator.OpenObserveStatusPageDomain).Spec.Domain = "status.acme.com"
		}, o2operator.PlanActionUnknown, map[string]http.HandlerFunc{
			"GET /api/default/status_pages/page1/domains": answer(`[` + fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v", true, "pending") + `]`),
		}),
		"AnomalyAlert": c("AnomalyAlert", func(o dryRunObject) { o.(*o2operator.OpenObserveAnomalyAlert).Spec.Adopt = true }, "existing",
			map[string]http.HandlerFunc{
				"GET /api/default/anomaly_detection":     answer(`[{"anomaly_id":"AN1","name":"an","stream_name":"app","folder_id":"default"}]`),
				"GET /api/default/anomaly_detection/AN1": answer(`{"anomaly_id":"AN1","name":"an","stream_name":"app","stream_type":"logs","folder_id":"default"}`),
			}),
		"RegexPattern": c("RegexPattern", func(o dryRunObject) { o.(*o2operator.OpenObserveRegexPattern).Spec.Adopt = true }, o2operator.PlanActionUpdate,
			map[string]http.HandlerFunc{
				"GET /api/default/re_patterns": answer(`{"patterns":[{"id":"P1","name":"rp","description":"","pattern":"old"}]}`),
			}),
		"StreamPatternAssociation": c("StreamPatternAssociation", func(o dryRunObject) {
			o.(*o2operator.OpenObserveStreamPatternAssociation).Spec.Adopt = true
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/re_patterns":        answer(`{"patterns":[{"id":"p1","name":"rp","description":"","pattern":"x"}]}`),
			"GET /api/default/streams/app/schema": answer(`{"name":"app","pattern_associations":[{"field":"msg","pattern_id":"p1","policy":"DropField","apply_at":"AtIngestion"}]}`),
		}),
		"OncallOwnershipRule": c("OncallOwnershipRule", func(o dryRunObject) { o.(*o2operator.OpenObserveOncallOwnershipRule).Spec.Adopt = true },
			o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
				"GET /api/default/oncall/ownership": answer(`[{"id":"R1","team_id":"T9","dimensions":{"service":"api"}}]`),
			}),
		"IncidentIntegration": c("IncidentIntegration", func(o dryRunObject) {
			o.(*o2operator.OpenObserveIncidentIntegration).Status.IntegrationID = "I1"
		}, o2operator.PlanActionUnknown, map[string]http.HandlerFunc{
			"GET /api/v2/default/incidents/integrations/I1/senders": answer(`{"senders":[]}`),
		}),
		"IngestionToken": c("IngestionToken", func(o dryRunObject) { o.(*o2operator.OpenObserveIngestionToken).Spec.Adopt = true }, o2operator.PlanActionUpdate,
			map[string]http.HandlerFunc{
				"GET /api/default/ingestion-tokens": answer(`{"data":[{"name":"it","description":"","enabled":false,"token":"SERVER-TOKEN","is_default":false}]}`),
			}),
		"OpenObserveServiceAccount": c("OpenObserveServiceAccount", func(o dryRunObject) {
			sa := o.(*o2operator.OpenObserveServiceAccount)
			sa.Spec.Adopt, sa.Spec.FirstName = true, "Bot"
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/service_accounts": answer(`{"data":[{"email":"bot@example.com","first_name":"Old","role":"service_account"}]}`),
		}),
		"OpenObserveRole": c("OpenObserveRole", func(o dryRunObject) { o.(*o2operator.OpenObserveRole).Spec.Adopt = true }, o2operator.PlanActionUpdate,
			map[string]http.HandlerFunc{
				"GET /api/default/roles":                  answer(`["role"]`),
				"GET /api/default/roles/role/permissions": answer(`[{"object":"stream:_all_default","permission":"AllowList"}]`),
			}),
		"OpenObserveGroup": c("OpenObserveGroup", func(o dryRunObject) {
			g := o.(*o2operator.OpenObserveGroup)
			g.Spec.Adopt, g.Spec.Roles = true, []string{"readers"}
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/groups":     answer(`["grp"]`),
			"GET /api/default/groups/grp": answer(`{"name":"grp","users":[],"roles":["extra"]}`),
		}),
		"FleetToken": c("FleetToken", func(o dryRunObject) {
			ft := o.(*o2operator.OpenObserveFleetToken)
			ft.UID, ft.Status.TokenID, ft.Status.FleetID = "uid-ft", "K1", "fleet1"
		}, o2operator.PlanActionNoChange, map[string]http.HandlerFunc{
			"GET /api/default/fleet/tokens": answer(`{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_1","revoked":false,"fleet":{"id":"fleet1"}}]}`),
		}, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ft-token", Namespace: "ns", Annotations: map[string]string{fleetTokenIDAnnotation: "K1"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: "FleetToken", Name: "ft", UID: "uid-ft",
				Controller: ptrTo(true)}}}, Data: map[string][]byte{"token": []byte("held")}}),
		"FleetSettings": c("FleetSettings", nil, "existing", map[string]http.HandlerFunc{
			"GET /api/default/fleet/settings": answer(`{"target_collector_version":null,"restricted_components":[],"fleet_defaults":{"heartbeat_interval_secs":30,` +
				`"offline_heartbeats":3,"retention_days":30,"offline_ratio_percent":20,"phase_timeout_secs":1800,"gate":{"observe_secs":600,"window_secs":300,"pass_percent":95}}}`),
		}),
		"AlertCalibrationConfig": c("AlertCalibrationConfig", func(o dryRunObject) {
			v := int64(240)
			o.(*o2operator.OpenObserveAlertCalibrationConfig).Spec.FrequencyMinutes = &v
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/v2/default/alert_calibration/config": answer(`{"enabled":true,"frequency_minutes":120,"window_minutes":43200}`),
		}),
		"SLO": c("SLO", func(o dryRunObject) {
			slo := o.(*o2operator.OpenObserveSLO)
			slo.Spec = newSLO(singleQuerySLI()).Spec
			slo.Spec.Name, slo.Spec.Adopt, slo.Spec.ManagementPolicy = "slo", true, dryRun
		}, "existing", map[string]http.HandlerFunc{
			"GET /api/default/slos": answer(`{"list":[{"id":"S1","name":"slo","folder_id":"default"}]}`),
			"GET /api/default/slos/S1": answer(`{"id":"S1","name":"slo","folder_id":"default","target":99.0,"window_secs":2592000,"sli_type":"count",` +
				`"config":{"source":{"mode":"single_query","query":{"stream":"app","stream_type":"logs","good_expr":"status < 500"}}},"enabled":true,"tags":[]}`),
		}),
		"Downtime": c("Downtime", func(o dryRunObject) {
			d := o.(*o2operator.OpenObserveDowntime)
			d.Spec.Adopt = true
			d.Spec.Schedule = o2operator.DowntimeSchedule{StartsAt: "2030-01-01T00:00:00Z", EndsAt: "2030-01-01T01:00:00Z"}
		}, "existing", map[string]http.HandlerFunc{
			"GET /api/v2/default/downtimes":     answer(`{"items":[{"id":"DT1","name":"dt","folder_id":"default","status":"scheduled"}]}`),
			"GET /api/v2/default/downtimes/DT1": answer(`{"id":"DT1","name":"dt","status":"scheduled","folder_id":"default","version":1,"targets":[]}`),
		}),
		"OncallTeam": c("OncallTeam", func(o dryRunObject) {
			t := o.(*o2operator.OpenObserveOncallTeam)
			t.Spec.Adopt, t.Spec.Timezone = true, "UTC"
			t.Spec.Members = []o2operator.OncallPerson{{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "creds", Key: "username"}}}
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/oncall/teams":             answer(`[{"id":"T1","name":"ot","timezone":"UTC"}]`),
			"GET /api/default/oncall/teams/T1":          answer(`{"id":"T1","name":"ot","timezone":"UTC"}`),
			"GET /api/default/oncall/teams/T1/members":  answer(`[{"user_email":"stranger@example.com"}]`),
			"GET /api/default/oncall/teams/T1/schedule": answer(`{"rotations":[]}`),
			"GET /api/default/oncall/teams/T1/policy":   answer(`{"rungs":[]}`),
			"GET /api/default/oncall/teams/T1/channel":  answer(`{}`),
		}),
		"FleetConfig": c("FleetConfig", func(o dryRunObject) { o.(*o2operator.OpenObserveFleetConfig).Spec.Adopt = true }, o2operator.PlanActionUpdate,
			map[string]http.HandlerFunc{
				"GET /api/default/fleet/configs/fc":            answer(`{"id":"fc","description":"","latest_version":1}`),
				"GET /api/default/fleet/configs/fc/versions/1": answer(`{"yaml":"receivers: {otlp: {port: 1}}\n"}`),
			}),
		"Fleet": c("Fleet", func(o dryRunObject) { o.(*o2operator.OpenObserveFleet).Spec.Adopt = true }, "existing", map[string]http.HandlerFunc{
			"GET /api/default/fleet/fleets": answer(`{"items":[{"id":"FL1","name":"fl","settings":{}}]}`),
		}),
		"OrgSettings": c("OrgSettings", func(o dryRunObject) {
			v := int64(30)
			o.(*o2operator.OpenObserveOrgSettings).Spec.ScrapeInterval = &v
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/settings": answer(`{"data":{"scrape_interval":15,"trace_id_field_name":"set_in_the_ui"}}`),
		}),
		"PrometheusRuleBinding": prbCase(c("PrometheusRuleBinding", func(o dryRunObject) {
			o.(*o2operator.PrometheusRuleBinding).Spec.Folder = "Team"
		}, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/streams":   answer(`{"list":[]}`),
			"GET /api/v2/default/alerts": answer(`{"list":[]}`),
		})),
		"OncallRoutingConfig": c("OncallRoutingConfig", nil, o2operator.PlanActionUpdate, map[string]http.HandlerFunc{
			"GET /api/default/oncall/routing/config": answer(`{"default_team_id":"T9","default_team_name":"ops"}`),
		}),
	}
}

// prbCase serves the PrometheusRule CRD, so the binding's plan selects rules (none) instead of stopping early.
func prbCase(tc existingCase) existingCase {
	disc := &discoveryfake.FakeDiscovery{Fake: &clienttesting.Fake{}}
	disc.Resources = []*metav1.APIResourceList{{GroupVersion: PrometheusRuleGVK.GroupVersion().String(),
		APIResources: []metav1.APIResource{{Name: "prometheusrules", Kind: "PrometheusRule", Namespaced: true}}}}
	tc.rec = func(c client.Client) reconcile.Reconciler {
		return &PrometheusRuleBindingReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), Recorder: record.NewFakeRecorder(100), Discovery: disc, ClusterID: "test"}
	}
	return tc
}

// reconcileTwice runs the kind's reconciler twice and returns the resource after each pass.
func reconcileTwice(t *testing.T, k8s client.Client, tc dryRunCase) (dryRunObject, dryRunObject) {
	t.Helper()
	key := types.NamespacedName{Namespace: "ns", Name: tc.obj.GetName()}
	var out []dryRunObject
	for i := 0; i < 2; i++ {
		if _, err := tc.rec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
		got := tc.obj.DeepCopyObject().(dryRunObject)
		if err := k8s.Get(context.Background(), key, got); err != nil {
			t.Fatal(err)
		}
		out = append(out, got)
	}
	return out[0], out[1]
}

func TestDryRunPlansEveryKindAgainstExistingObjects(t *testing.T) {
	cases := existingCases()
	if len(cases) != len(dryRunCases()) {
		t.Fatalf("%d kinds have an existing-object case, want all %d", len(cases), len(dryRunCases()))
	}
	for kind, tc := range cases {
		t.Run(kind, func(t *testing.T) {
			o2, url := readOnlyServer(t, tc.server)
			k8s := dryRunCluster(t, url, append([]client.Object{tc.obj}, tc.extra...)...)
			first, second := reconcileTwice(t, k8s, tc.dryRunCase)
			if w := o2.violations(); len(w) > 0 {
				t.Fatalf("DryRun sent writes: %v", w)
			}
			conds, planned := first.PlanStatus()
			ready := meta.FindStatusCondition(*conds, "Ready")
			if ready == nil || ready.Reason != o2operator.ReasonDryRun || *planned == nil {
				t.Fatalf("Ready = %+v, plan %+v; want reason DryRun with a plan", ready, *planned)
			}
			action := (*planned).Action
			t.Logf("%s: %s; changes %+v", action, ready.Message, (*planned).Changes)
			switch {
			case tc.want == "existing" && action != o2operator.PlanActionUpdate && action != o2operator.PlanActionNoChange:
				t.Errorf("action %s, want Update or NoChange for an object the server holds", action)
			case tc.want != "existing" && action != tc.want:
				t.Errorf("action %s, want %s", action, tc.want)
			}
			_, again := second.PlanStatus()
			if second.GetResourceVersion() != first.GetResourceVersion() || !(*again).ComputedAt.Equal((*planned).ComputedAt) {
				t.Errorf("a second reconcile rewrote the unchanged plan: resourceVersion %s -> %s", first.GetResourceVersion(), second.GetResourceVersion())
			}
		})
	}
}
