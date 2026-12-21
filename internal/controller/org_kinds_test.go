package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// orgFixture is driftFixture with a Config that consents to org-wide kinds.
func orgFixture(t *testing.T, handlers map[string]http.HandlerFunc, consent bool, objs ...client.Object) (client.Client, *driftO2) {
	t.Helper()
	k8s, o2 := driftFixture(t, handlers, objs...)
	if consent {
		config := &o2operator.OpenObserveConfig{}
		if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, config); err != nil {
			t.Fatal(err)
		}
		config.Annotations = map[string]string{orgConsentAnnotation: "identity, org"}
		if err := k8s.Update(context.Background(), config); err != nil {
			t.Fatal(err)
		}
	}
	return k8s, o2
}

// orgReady reconciles entKey once and returns obj's Ready and Drifted conditions as read back.
func orgReady(t *testing.T, k8s client.Client, r reconcile.Reconciler, obj orgObject) (*metav1.Condition, *metav1.Condition) {
	t.Helper()
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if err := k8s.Get(context.Background(), entKey, obj); err != nil {
		t.Fatalf("get: %v", err)
	}
	return meta.FindStatusCondition(*obj.OrgConditions(), "Ready"), meta.FindStatusCondition(*obj.OrgConditions(), "Drifted")
}

func orgSettingsObject(name string, created time.Time) *o2operator.OpenObserveOrgSettings {
	interval := int64(30)
	return &o2operator.OpenObserveOrgSettings{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Generation: 1, Finalizers: []string{orgSettingsFinalizer}, CreationTimestamp: metav1.NewTime(created)},
		Spec:       o2operator.OpenObserveOrgSettingsSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, ManagementPolicy: "Enforce", ScrapeInterval: &interval},
	}
}

func onlyGets(t *testing.T, o2 *driftO2) {
	t.Helper()
	o2.mu.Lock()
	defer o2.mu.Unlock()
	for _, c := range o2.calls {
		if c.Method != http.MethodGet && c.Method != http.MethodHead {
			t.Fatalf("Observe mode sent %s %s", c.Method, c.Path)
		}
	}
}

func callCount(o2 *driftO2) int {
	o2.mu.Lock()
	defer o2.mu.Unlock()
	return len(o2.calls)
}

const settingsBody = `{"data":{"scrape_interval":15,"trace_id_field_name":"set_in_the_ui"}}`

func TestOrgSettingsWritesOnlyTheSetFieldsAndKeepsTheRest(t *testing.T) {
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/settings":  answer(settingsBody),
		"POST /api/default/settings": answer(`{}`),
	}, true, orgSettingsObject("e1", time.Now()))
	r := NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, false)
	got := &o2operator.OpenObserveOrgSettings{}
	ready, _ := orgReady(t, k8s, r, got)
	// The fake keeps answering 15, so the read-back reports the field as not kept, after the one write.
	if ready == nil || ready.Reason != "FieldsNotKept" || !strings.Contains(ready.Message, "scrapeInterval") {
		t.Fatalf("Ready = %+v", ready)
	}
	post := o2.find("POST", "/api/default/settings")
	if len(post) != 1 || len(post[0].Body) != 1 || post[0].Body["scrape_interval"] != 30.0 {
		t.Fatalf("writes = %+v; only scrape_interval may be sent, trace_id_field_name set outside Kubernetes stays", post)
	}
	if got.Status.AppliedGeneration != 1 || got.Status.Organization != "default" {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestOrgSettingsInSyncAreNotWrittenAndDeleteLeavesThem(t *testing.T) {
	obj := orgSettingsObject("e1", time.Now())
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/settings": answer(`{"data":{"scrape_interval":30}}`),
	}, true, obj)
	r := NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, false)
	got := &o2operator.OpenObserveOrgSettings{}
	ready, drifted := orgReady(t, k8s, r, got)
	if ready == nil || ready.Reason != "Applied" || drifted == nil || drifted.Status != metav1.ConditionFalse {
		t.Fatalf("Ready = %+v, Drifted = %+v", ready, drifted)
	}
	var observed map[string]interface{}
	_ = json.Unmarshal(got.Status.Observed.Raw, &observed)
	if observed["scrapeInterval"] != 30.0 || len(observed) != 1 {
		t.Fatalf("observed = %v", observed)
	}
	if err := k8s.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	before := callCount(o2)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if err := k8s.Get(context.Background(), entKey, got); !apierrors.IsNotFound(err) {
		t.Fatalf("object still there: %v", err)
	}
	if o2.count("POST", "/api/default/settings") != 0 || callCount(o2) != before {
		t.Fatal("deleting OrgSettings must leave the server's values alone")
	}
}

func TestOrgSettingsObserveSendsOnlyGetsAndReportsDrift(t *testing.T) {
	obj := orgSettingsObject("e1", time.Now())
	obj.Spec.ManagementPolicy = "Observe"
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/settings":  answer(settingsBody),
		"POST /api/default/settings": answer(`{}`),
	}, true, obj)
	got := &o2operator.OpenObserveOrgSettings{}
	ready, drifted := orgReady(t, k8s, NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, false), got)
	if ready == nil || ready.Reason != "Observed" || ready.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %+v", ready)
	}
	if drifted == nil || drifted.Status != metav1.ConditionTrue || !strings.Contains(drifted.Message, "scrapeInterval") {
		t.Fatalf("Drifted = %+v", drifted)
	}
	onlyGets(t, o2)
	if !strings.Contains(string(got.Status.Observed.Raw), `"scrapeInterval":15`) {
		t.Fatalf("observed = %s", got.Status.Observed.Raw)
	}
}

func TestObserveOnlyOverridesEnforce(t *testing.T) {
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/settings":  answer(settingsBody),
		"POST /api/default/settings": answer(`{}`),
	}, true, orgSettingsObject("e1", time.Now()))
	ready, _ := orgReady(t, k8s, NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, true), &o2operator.OpenObserveOrgSettings{})
	if ready == nil || ready.Reason != "Observed" || !strings.Contains(ready.Message, "O2_ORG_KINDS_OBSERVE_ONLY") {
		t.Fatalf("Ready = %+v", ready)
	}
	onlyGets(t, o2)
}

func TestDuplicateSingletonOlderWinsAndNewerSendsNothing(t *testing.T) {
	older := orgSettingsObject("a-older", time.Now().Add(-time.Hour))
	newer := orgSettingsObject("e1", time.Now())
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{"GET /api/default/settings": answer(settingsBody)}, true, older, newer)
	ready, _ := orgReady(t, k8s, NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, false), &o2operator.OpenObserveOrgSettings{})
	if ready == nil || ready.Reason != "DuplicateSingleton" || !strings.Contains(ready.Message, "ns/a-older") {
		t.Fatalf("Ready = %+v", ready)
	}
	if n := callCount(o2); n != 0 {
		t.Fatalf("the newer object sent %d request(s)", n)
	}
}

func TestDuplicateSingletonTieBreaksOnName(t *testing.T) {
	at := time.Now()
	a, b := orgSettingsObject("a", at), orgSettingsObject("e1", at)
	if !orgOlder(a, b) || orgOlder(b, a) {
		t.Fatal("same creation time must order by namespace/name")
	}
}

func TestMissingConsentIsOrgWideNotAllowedWithoutRequests(t *testing.T) {
	k8s, o2 := orgFixture(t, nil, false, orgSettingsObject("e1", time.Now()))
	ready, _ := orgReady(t, k8s, NewOrgSettingsReconciler(k8s, k8s.Scheme(), 0, false), &o2operator.OpenObserveOrgSettings{})
	if ready == nil || ready.Reason != "OrgWideNotAllowed" || !strings.Contains(ready.Message, orgConsentAnnotation) {
		t.Fatalf("Ready = %+v", ready)
	}
	if n := callCount(o2); n != 0 {
		t.Fatalf("%d request(s) sent without consent", n)
	}
}

func TestDisabledKindIsDormant(t *testing.T) {
	obj := orgSettingsObject("e1", time.Now())
	k8s, o2 := orgFixture(t, nil, true, obj)
	r := &OrgDormantReconciler{Client: k8s, Kind: "OrgSettings", NewObject: func() client.Object { return &o2operator.OpenObserveOrgSettings{} }}
	got := &o2operator.OpenObserveOrgSettings{}
	ready, _ := orgReady(t, k8s, r, got)
	if ready == nil || ready.Reason != "KindDisabled" || !strings.Contains(ready.Message, "O2_ENABLE_ORG_KINDS") {
		t.Fatalf("Ready = %+v", ready)
	}
	if len(got.Finalizers) != 1 || callCount(o2) != 0 {
		t.Fatal("a dormant controller keeps the finalizer and never contacts the server")
	}
}

func calibrationObject(reset bool) *o2operator.OpenObserveAlertCalibrationConfig {
	freq := int64(120)
	return &o2operator.OpenObserveAlertCalibrationConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{alertCalibrationConfigFinalizer}},
		Spec:       o2operator.OpenObserveAlertCalibrationConfigSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, FrequencyMinutes: &freq, ResetOnDelete: reset},
	}
}

func TestAlertCalibrationResetOnDelete(t *testing.T) {
	for _, reset := range []bool{false, true} {
		k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
			"GET /api/v2/default/alert_calibration/config": answer(`{"enabled":true,"frequency_minutes":120,"window_minutes":43200}`),
			"PUT /api/v2/default/alert_calibration/config": answer(`{}`),
		}, true, calibrationObject(reset))
		r := NewAlertCalibrationConfigReconciler(k8s, k8s.Scheme(), 0, false)
		got := &o2operator.OpenObserveAlertCalibrationConfig{}
		if ready, _ := orgReady(t, k8s, r, got); ready == nil || ready.Reason != "Applied" {
			t.Fatalf("reset=%v: Ready = %+v", reset, ready)
		}
		_ = k8s.Delete(context.Background(), got)
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
		puts := o2.find("PUT", "/api/v2/default/alert_calibration/config")
		switch {
		case !reset && len(puts) != 0:
			t.Fatalf("resetOnDelete false wrote %+v", puts)
		case reset && (len(puts) != 1 || puts[0].Body["frequency_minutes"] != 1440.0 || puts[0].Body["window_minutes"] != 43200.0 || puts[0].Body["enabled"] != true):
			t.Fatalf("resetOnDelete true wrote %+v, want the defaults", puts)
		}
	}
}

func TestFleetSettingsResetOnDeleteWritesTheDefaults(t *testing.T) {
	obj := &o2operator.OpenObserveFleetSettings{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{fleetSettingsFinalizer}},
		Spec:       o2operator.OpenObserveFleetSettingsSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, RestrictedComponents: []string{"exec"}, ResetOnDelete: true},
	}
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/settings": answer(`{"target_collector_version":null,"restricted_components":[],"fleet_defaults":{"heartbeat_interval_secs":30,"offline_heartbeats":3,"retention_days":30,"offline_ratio_percent":20,"phase_timeout_secs":1800,"gate":{"observe_secs":600,"window_secs":300,"pass_percent":95}}}`),
		"PUT /api/default/fleet/settings": answer(`{}`),
	}, true, obj)
	r := NewFleetSettingsReconciler(k8s, k8s.Scheme(), 0, false)
	got := &o2operator.OpenObserveFleetSettings{}
	orgReady(t, k8s, r, got)
	puts := o2.find("PUT", "/api/default/fleet/settings")
	if len(puts) != 1 || fmt.Sprint(puts[0].Body["restricted_components"]) != "[exec]" {
		t.Fatalf("write = %+v", puts)
	}
	_ = k8s.Delete(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	puts = o2.find("PUT", "/api/default/fleet/settings")
	if len(puts) != 2 || fmt.Sprint(puts[1].Body["restricted_components"]) != "[]" || puts[1].Body["target_collector_version"] != nil {
		t.Fatalf("reset = %+v", puts)
	}
}

func TestOncallRoutingResolvesTeamRefAndClearsOnDelete(t *testing.T) {
	team := &o2operator.OpenObserveOncallTeam{ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: "ns"},
		Status: o2operator.OpenObserveOncallTeamStatus{TeamID: "T9", Organization: "default"}}
	rc := &o2operator.OpenObserveOncallRoutingConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{oncallRoutingConfigFinalizer}},
		Spec:       o2operator.OpenObserveOncallRoutingConfigSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, DefaultTeamRef: "ops"},
	}
	current := `{"default_team_id":null,"default_team_name":null}`
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/oncall/routing/config": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, current) },
		"PUT /api/default/oncall/routing/config": func(w http.ResponseWriter, r *http.Request) {
			current = `{"default_team_id":"T9","default_team_name":"ops"}`
			fmt.Fprint(w, current)
		},
	}, true, team, rc)
	r := NewOncallRoutingConfigReconciler(k8s, k8s.Scheme(), 0, false)
	got := &o2operator.OpenObserveOncallRoutingConfig{}
	if ready, _ := orgReady(t, k8s, r, got); ready == nil || ready.Reason != "Applied" {
		t.Fatalf("Ready = %+v", ready)
	}
	puts := o2.find("PUT", "/api/default/oncall/routing/config")
	if len(puts) != 1 || puts[0].Body["default_team_id"] != "T9" {
		t.Fatalf("set = %+v", puts)
	}
	_ = k8s.Delete(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	puts = o2.find("PUT", "/api/default/oncall/routing/config")
	if len(puts) != 2 || len(puts[1].Body) != 0 {
		t.Fatalf("clear = %+v; delete must clear the default team", puts)
	}
}

func TestOncallRoutingWaitsForItsTeam(t *testing.T) {
	rc := &o2operator.OpenObserveOncallRoutingConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{oncallRoutingConfigFinalizer}},
		Spec:       o2operator.OpenObserveOncallRoutingConfigSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, DefaultTeamRef: "missing"},
	}
	k8s, o2 := orgFixture(t, nil, true, rc)
	ready, _ := orgReady(t, k8s, NewOncallRoutingConfigReconciler(k8s, k8s.Scheme(), 0, false), &o2operator.OpenObserveOncallRoutingConfig{})
	if ready == nil || ready.Reason != "ReferenceNotReady" || o2.count("PUT", "/api/default/oncall/routing/config") != 0 {
		t.Fatalf("Ready = %+v", ready)
	}
}

func fleetConfigObject(yaml string) *o2operator.OpenObserveFleetConfig {
	return &o2operator.OpenObserveFleetConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "otel", Namespace: "ns", Generation: 1, Finalizers: []string{fleetConfigFinalizer}},
		Spec:       o2operator.OpenObserveFleetConfigSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, YAML: yaml, Message: "m"},
	}
}

func TestFleetConfigPublishesOnlyOnYAMLChange(t *testing.T) {
	exists, latest := false, 0
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/configs/otel": func(w http.ResponseWriter, r *http.Request) {
			if !exists {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"code":404,"message":"configuration otel not found"}`)
				return
			}
			fmt.Fprintf(w, `{"id":"otel","latest_version":%d}`, latest)
		},
		"POST /api/default/fleet/configs/validate": answer(`{"issues":{}}`),
		"POST /api/default/fleet/configs": func(w http.ResponseWriter, r *http.Request) {
			exists = true
			fmt.Fprint(w, `{}`)
		},
		"POST /api/default/fleet/configs/otel/versions": func(w http.ResponseWriter, r *http.Request) {
			latest++
			fmt.Fprintf(w, `{"version":%d}`, latest)
		},
	}, true, fleetConfigObject("receivers: {a: 1}"))
	key := types.NamespacedName{Namespace: "ns", Name: "otel"}
	r := &FleetConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleetConfig{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.Version != 1 || !exists || got.Status.YAMLHash != fleetYAMLHash("receivers: {a: 1}") {
		t.Fatalf("status = %+v", got.Status)
	}
	got.Spec.Message, got.Generation = "only the message", 2
	_ = k8s.Update(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if n := o2.count("POST", "/api/default/fleet/configs/otel/versions"); n != 1 {
		t.Fatalf("published %d times after a message-only change, want 1", n)
	}
	_ = k8s.Get(context.Background(), key, got)
	got.Spec.YAML, got.Generation = "receivers: {a: 2}", 3
	_ = k8s.Update(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	_ = k8s.Get(context.Background(), key, got)
	pubs := o2.find("POST", "/api/default/fleet/configs/otel/versions")
	if got.Status.Version != 2 || len(pubs) != 2 || pubs[1].Body["yaml"] != "receivers: {a: 2}" || o2.count("POST", "/api/default/fleet/configs/validate") != 2 {
		t.Fatalf("status = %+v, publishes = %+v", got.Status, pubs)
	}
}

func TestFleetConfigNeverPublishesAfterAFailedValidation(t *testing.T) {
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/configs/otel":      reply(404, `{"code":404,"message":"configuration otel not found"}`),
		"POST /api/default/fleet/configs/validate": answer(`{"issues":{"":[{"severity":"error","text":"no pipelines"}]}}`),
	}, true, fleetConfigObject("receivers: {}"))
	key := types.NamespacedName{Namespace: "ns", Name: "otel"}
	_, _ = (&FleetConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleetConfig{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "ValidationFailed" || !strings.Contains(ready.Message, "no pipelines") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/fleet/configs")+o2.count("POST", "/api/default/fleet/configs/otel/versions") != 0 {
		t.Fatal("nothing may be created or published after a failed validation")
	}
}

func TestFleetConfigInUseKeepsTheFinalizer(t *testing.T) {
	fc := fleetConfigObject("y")
	now := metav1.Now()
	fc.DeletionTimestamp = &now
	fc.Status = o2operator.OpenObserveFleetConfigStatus{ConfigID: "otel", Organization: "default", Version: 1}
	k8s, _ := orgFixture(t, map[string]http.HandlerFunc{
		"DELETE /api/default/fleet/configs/otel": reply(409, `{"code":409,"message":"configuration otel is in use","references":{"fleets":1}}`),
	}, true, fc)
	key := types.NamespacedName{Namespace: "ns", Name: "otel"}
	_, _ = (&FleetConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleetConfig{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatalf("the FleetConfig went although the server keeps it: %v", err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "ConfigInUse" {
		t.Fatalf("Ready = %+v", ready)
	}
}

func fleetTokenObject() *o2operator.OpenObserveFleetToken {
	return &o2operator.OpenObserveFleetToken{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, UID: "uid-ft", Finalizers: []string{fleetTokenFinalizer}},
		Spec: o2operator.OpenObserveFleetTokenSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "edge", FleetID: "F1",
			TokenSecretRef: o2operator.FleetTokenSecretRef{Name: "edge-token"}},
	}
}

func TestFleetTokenLivesOnlyInItsSecretAndRotationRevokesThenCreates(t *testing.T) {
	n := 0
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/fleet/tokens": func(w http.ResponseWriter, r *http.Request) {
			n++
			fmt.Fprintf(w, `{"id":"K%d","name":"x","prefix":"o2ft_%d","token":"o2ft_secret_%d","fleet":{"id":"F1"}}`, n, n, n)
		},
		"GET /api/default/fleet/tokens":            answer(`{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_1","revoked":false,"fleet":{"id":"F1"}}]}`),
		"POST /api/default/fleet/tokens/K1/revoke": answer(`{}`),
		"POST /api/default/fleet/tokens/K2/revoke": answer(`{}`),
	}, true, fleetTokenObject())
	r := &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveFleetToken{}
	if ready, _ := orgReady(t, k8s, r, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	sec := &corev1.Secret{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "edge-token"}, sec); err != nil || string(sec.Data["token"]) != "o2ft_secret_1" {
		t.Fatalf("secret = %v, %v", sec.Data, err)
	}
	status, _ := json.Marshal(got.Status)
	if strings.Contains(string(status), "o2ft_secret") {
		t.Fatal("the token must never appear in the status")
	}
	got.Spec.RotateToken, got.Generation = 1, 2
	_ = k8s.Update(context.Background(), got)
	if ready, _ := orgReady(t, k8s, r, got); ready == nil || ready.Reason != "TokenRotated" {
		t.Fatalf("Ready = %+v", ready)
	}
	o2.mu.Lock()
	var order []string
	for _, c := range o2.calls {
		if c.Method == "POST" {
			order = append(order, c.Path+":"+fmt.Sprint(c.Body["name"]))
		}
	}
	o2.mu.Unlock()
	want := "/api/default/fleet/tokens:edge /api/default/fleet/tokens/K1/revoke:<nil> /api/default/fleet/tokens:edge-r1"
	if strings.Join(order, " ") != want {
		t.Fatalf("writes = %v, want %s", order, want)
	}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "edge-token"}, sec)
	if string(sec.Data["token"]) != "o2ft_secret_2" || got.Status.TokenID != "K2" {
		t.Fatalf("after rotation secret = %s, status = %+v", sec.Data["token"], got.Status)
	}
	_ = k8s.Delete(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if o2.count("POST", "/api/default/fleet/tokens/K2/revoke") != 1 {
		t.Fatal("deleting a FleetToken revokes its token")
	}
}

func TestFleetTokenSecretWriteForbiddenBeforeAnyCreate(t *testing.T) {
	k8s, o2 := orgFixture(t, nil, true, fleetTokenObject())
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "edge-token", fmt.Errorf("RBAC"))
	denied := interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return forbidden
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	ready, _ := orgReady(t, denied, &FleetTokenReconciler{Client: denied, Scheme: k8s.Scheme()}, &o2operator.OpenObserveFleetToken{})
	if ready == nil || ready.Reason != "SecretWriteForbidden" {
		t.Fatalf("Ready = %+v", ready)
	}
	if callCount(o2) != 0 {
		t.Fatal("no token may be created while it could not be stored")
	}
}

func TestFleetTokenLostSecretIsReported(t *testing.T) {
	ft := fleetTokenObject()
	ft.Status = o2operator.OpenObserveFleetTokenStatus{TokenID: "K1", TokenName: "edge", FleetID: "F1", Organization: "default", ObservedGeneration: 1}
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/tokens": answer(`{"total":1,"items":[{"id":"K1","name":"edge","revoked":false,"fleet":{"id":"F1"}}]}`),
	}, true, ft)
	ready, _ := orgReady(t, k8s, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveFleetToken{})
	if ready == nil || ready.Reason != "TokenLost" || !strings.Contains(ready.Message, "rotateToken") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/fleet/tokens") != 0 {
		t.Fatal("a lost token is reported, not silently replaced")
	}
}

func TestFleetKindsWriteNothingWhenObserveOnly(t *testing.T) {
	k8s, o2 := orgFixture(t, nil, true, fleetTokenObject())
	ready, _ := orgReady(t, k8s, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme(), ObserveOnly: true}, &o2operator.OpenObserveFleetToken{})
	if ready == nil || ready.Reason != "ObserveOnly" || callCount(o2) != 0 {
		t.Fatalf("Ready = %+v", ready)
	}
}

func TestFleetSetsTheVersionOfItsFleetConfig(t *testing.T) {
	fc := fleetConfigObject("y")
	fc.Status = o2operator.OpenObserveFleetConfigStatus{ConfigID: "otel", Organization: "default", Version: 2}
	fl := &o2operator.OpenObserveFleet{
		ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{fleetFinalizer}},
		Spec:       o2operator.OpenObserveFleetSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "edge", FleetConfigRef: "otel"},
	}
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/fleet/fleets":           answer(`{"id":"F1","name":"edge","settings":{}}`),
		"PUT /api/default/fleet/fleets/F1/desired": answer(`{}`),
	}, true, fc, fl)
	got := &o2operator.OpenObserveFleet{}
	if ready, _ := orgReady(t, k8s, &FleetReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	d := o2.find("PUT", "/api/default/fleet/fleets/F1/desired")
	if len(d) != 1 || d[0].Body["config"] != "otel" || d[0].Body["version"] != 2.0 || o2.count("PUT", "/api/default/fleet/fleets/F1/settings") != 0 {
		t.Fatalf("desired = %+v", d)
	}
	if got.Status.FleetID != "F1" || got.Status.DesiredVersion != 2 {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestParseOrgKinds(t *testing.T) {
	if got, err := ParseOrgKinds(""); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	if got, err := ParseOrgKinds("all"); err != nil || len(got) != len(OrgKindNames) {
		t.Fatalf("all = %v, %v", got, err)
	}
	if got, err := ParseOrgKinds(" OrgSettings , FleetToken"); err != nil || !got["OrgSettings"] || !got["FleetToken"] || got["Fleet"] {
		t.Fatalf("list = %v, %v", got, err)
	}
	for _, bad := range []string{"orgsettings", "All", "OrgSettings,Nope", "OrgSettings,"} {
		if _, err := ParseOrgKinds(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	if v, err := ParseOrgObserveOnly("true"); !v || err != nil {
		t.Fatal("true")
	}
	if _, err := ParseOrgObserveOnly("yes"); err == nil {
		t.Fatal("yes must be refused")
	}
}

func TestOrgNormalizeEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPS://O2.Example.com/":        "https://o2.example.com",
		"https://o2.example.com:5080/x/": "https://o2.example.com:5080/x",
		"https://o2.example.com":         "https://o2.example.com",
	} {
		if got := openobserve.CanonicalEndpoint(in); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}

func TestOrgSingletonKeyIgnoresTheDefaultPort(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	_ = o2operator.AddToScheme(scheme)
	port := &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "port", Namespace: "ns"},
		Spec: o2operator.OpenObserveConfigSpec{Endpoint: "https://O2.example:443/", Organization: "default"}}
	fromConfig := orgSettingsObject("a-config", time.Now().Add(-time.Hour))
	fromConfig.Spec.ConfigRef.Name = "port"
	fromStatus := orgSettingsObject("a-status", time.Now().Add(-2*time.Hour))
	fromStatus.Spec.ConfigRef.Name = "gone"
	fromStatus.Status.Endpoint, fromStatus.Status.Organization = "https://o2.example:443", "default"
	self := orgSettingsObject("e1", time.Now())
	for _, held := range []*o2operator.OpenObserveOrgSettings{fromConfig, fromStatus} {
		c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(port, held).Build()
		holder, err := orgSingletonHolder(context.Background(), c, &o2operator.OpenObserveOrgSettingsList{}, self,
			openobserve.CanonicalEndpoint("https://o2.example"), "default", true)
		if err != nil || holder == nil || holder.GetName() != held.Name {
			t.Fatalf("%s on https://o2.example:443 not found as the holder of https://o2.example: holder=%v err=%v", held.Name, holder, err)
		}
	}
}

func TestSameServerAcceptsAnEndpointRecordedWithTheDefaultPort(t *testing.T) {
	config := &o2operator.OpenObserveConfig{Spec: o2operator.OpenObserveConfigSpec{Endpoint: "https://o2.example"}}
	if !sameServer("https://o2.example:443", serverOf(config)) {
		t.Fatal("an endpoint recorded with :443 must stay the Config's server")
	}
	if sameServer("https://o2.example:5080", serverOf(config)) {
		t.Fatal("another port is another server")
	}
}
