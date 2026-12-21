package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var entKey = types.NamespacedName{Name: "e1", Namespace: "ns"}

func entMeta(finalizer string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: "e1", Namespace: "ns", Generation: 1, Finalizers: []string{finalizer}}
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

// reconcileOnce runs r once for entKey and returns the Ready condition of obj read back.
func reconcileOnce(t *testing.T, k8s client.Client, r reconcile.Reconciler, obj client.Object) *metav1.Condition {
	t.Helper()
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if err := k8s.Get(context.Background(), entKey, obj); err != nil {
		return nil
	}
	var conds []metav1.Condition
	switch o := obj.(type) {
	case *o2operator.OpenObserveAnomalyAlert:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveDowntime:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveRegexPattern:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveStreamPatternAssociation:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveOncallTeam:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveOncallOwnershipRule:
		conds = o.Status.Conditions
	case *o2operator.OpenObserveIncidentIntegration:
		conds = o.Status.Conditions
	}
	return meta.FindStatusCondition(conds, "Ready")
}

func newAnomaly() *o2operator.OpenObserveAnomalyAlert {
	return &o2operator.OpenObserveAnomalyAlert{ObjectMeta: entMeta(anomalyAlertFinalizer), Spec: o2operator.OpenObserveAnomalyAlertSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "spikes", StreamName: "app", StreamType: "logs", DetectionFunction: "count",
		HistogramInterval: "5m", ScheduleInterval: "5m", DetectionWindowSeconds: 900, TrainingWindowDays: 1}}
}

func TestAnomalyAlertIsCreatedDisabledAndUpdatedWithoutRestartingDetection(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                 answer(orgsBody),
		"GET /api/default/anomaly_detection":     answer(`[{"anomaly_id":"X","name":"other"}]`),
		"POST /api/default/anomaly_detection":    answer(`{"anomaly_id":"AN1","status":0}`),
		"GET /api/default/anomaly_detection/AN1": answer(`{"anomaly_id":"AN1","name":"spikes","stream_name":"app","status":"waiting","is_trained":false}`),
		"PUT /api/default/anomaly_detection/AN1": answer(`{}`),
	}, newAnomaly())
	r := &AnomalyAlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveAnomalyAlert{}
	if ready := reconcileOnce(t, k8s, r, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	post := o2.find("POST", "/api/default/anomaly_detection")
	b := post[0].Body
	if b["enabled"] != false || b["stream_name"] != "app" || b["schedule_interval"] != "5m" || b["training_window_days"] != 1.0 ||
		b["query_mode"] != "filters" || b["folder_id"] != "default" || b["detection_function_field"] != nil {
		t.Fatalf("create body = %v", b)
	}
	if got.Status.AnomalyID != "AN1" || got.Status.TrainingStatus != "waiting" {
		t.Fatalf("status = %+v", got.Status)
	}
	got.Spec.Description, got.Generation = "edited", 2
	_ = k8s.Update(context.Background(), got)
	reconcileOnce(t, k8s, r, got)
	put := o2.find("PUT", "/api/default/anomaly_detection/AN1")
	if len(put) != 1 || put[0].Body["description"] != "edited" || put[0].Body["schedule_interval"] != nil || put[0].Body["stream_name"] != nil {
		t.Fatalf("update calls = %+v", put)
	}
}

func TestAnomalyAlertWithTheNameOfAnotherIsRefusedWithoutAdopt(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/default/anomaly_detection": answer(`[{"anomaly_id":"X","name":"spikes","stream_name":"app"}]`),
	}, newAnomaly())
	if ready := reconcileOnce(t, k8s, &AnomalyAlertReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveAnomalyAlert{}); ready.Reason != "AnomalyAlertExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/anomaly_detection")+o2.count("PUT", "/api/default/anomaly_detection/X") != 0 {
		t.Fatal("nothing may be written without adopt")
	}
}

func TestEnterpriseKindOnOpenSourceReportsEnterpriseRequired(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /config":                        answer(`{"build_type":"opensource"}`),
		"GET /api/default/anomaly_detection": reply(401, `Unauthorized Access`),
	}, newAnomaly())
	ready := reconcileOnce(t, k8s, &AnomalyAlertReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveAnomalyAlert{})
	if ready == nil || ready.Reason != "EnterpriseRequired" || !strings.Contains(ready.Message, "requires OpenObserve Enterprise") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/anomaly_detection") != 0 {
		t.Fatal("nothing may be written to an open source server")
	}
}

func TestAnomalyAlertDeletedBehindForbiddenIsGone(t *testing.T) {
	a := newAnomaly()
	now := metav1.Now()
	a.DeletionTimestamp = &now
	a.Status = o2operator.OpenObserveAnomalyAlertStatus{AnomalyID: "AN1", Organization: "default"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                    answer(orgsBody),
		"DELETE /api/default/anomaly_detection/AN1": reply(403, `Unauthorized Access`),
		"GET /api/default/anomaly_detection":        answer(`[]`),
	}, a)
	r := &AnomalyAlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey}); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Get(context.Background(), entKey, &o2operator.OpenObserveAnomalyAlert{}); err == nil {
		t.Fatal("a config the list no longer has is deleted, so the resource must go")
	}
	if o2.count("DELETE", "/api/default/anomaly_detection/AN1") != 1 {
		t.Fatal("expected one delete")
	}
}

func newDowntime() *o2operator.OpenObserveDowntime {
	return &o2operator.OpenObserveDowntime{ObjectMeta: entMeta(downtimeFinalizer), Spec: o2operator.OpenObserveDowntimeSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "maint", FolderName: "ops",
		Targets:  []o2operator.DowntimeTarget{{Module: "alerts", FolderNames: []string{"team"}, AlertRefs: []string{"a1"}, IncidentMode: "none"}},
		Schedule: o2operator.DowntimeSchedule{StartsAt: "2030-01-01T00:00:00Z", EndsAt: "2030-01-01T01:00:00Z"}}}
}

func TestDowntimeTargetsResolveToTheRunsFolderAndAlert(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                       answer(orgsBody),
		"GET /api/v2/default/folders/downtimes":        answer(`{"list":[{"folderId":"DF","name":"ops"}]}`),
		"GET /api/v2/default/folders/alerts/name/team": answer(`{"folderId":"AF","name":"team"}`),
		"GET /api/v2/default/downtimes":                answer(`{"items":[{"id":"X","name":"maint","folder_id":"other"}]}`),
		"POST /api/v2/default/downtimes":               answer(`{"id":"DT1"}`),
		"GET /api/v2/default/downtimes/DT1":            answer(`{"id":"DT1","status":"scheduled","folder_id":"DF","version":1}`),
	}, newDowntime(), syncedAlert(""))
	got := &o2operator.OpenObserveDowntime{}
	if ready := reconcileOnce(t, k8s, &DowntimeReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	b := o2.find("POST", "/api/v2/default/downtimes")[0].Body
	target := b["targets"].([]interface{})[0].(map[string]interface{})
	folders := target["folders"].(map[string]interface{})
	if b["folder_id"] != "DF" || folders["kind"] != "some" || folders["folder_ids"].([]interface{})[0] != "AF" ||
		target["ids"].([]interface{})[0] != "A1" || target["incident_mode"] != "none" || b["show_banner"] != true {
		t.Fatalf("create body = %v", b)
	}
	if b["schedule"].(map[string]interface{})["starts_at"] != 1893456000000000.0 || got.Status.State != "scheduled" || got.Status.DowntimeID != "DT1" {
		t.Fatalf("schedule %v, status %+v", b["schedule"], got.Status)
	}
}

func TestDowntimeUpdateSendsTheVersionAndMovesSeparately(t *testing.T) {
	d := newDowntime()
	d.Spec.Targets[0].FolderNames, d.Spec.Targets[0].AlertRefs = nil, nil
	d.Generation = 2
	d.Status = o2operator.OpenObserveDowntimeStatus{DowntimeID: "DT1", Organization: "default", ObservedGeneration: 1}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                answer(orgsBody),
		"GET /api/v2/default/folders/downtimes": answer(`{"list":[{"folderId":"DF","name":"ops"}]}`),
		"GET /api/v2/default/downtimes/DT1":     answer(`{"id":"DT1","status":"scheduled","folder_id":"default","version":4,"alert_groups":["g"]}`),
		"PUT /api/v2/default/downtimes/DT1":     answer(`{}`),
		"PATCH /api/v2/default/downtimes/move":  answer(`{}`),
	}, d)
	if ready := reconcileOnce(t, k8s, &DowntimeReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveDowntime{}); ready.Reason != "Updated" {
		t.Fatalf("Ready = %+v", ready)
	}
	put := o2.find("PUT", "/api/v2/default/downtimes/DT1")[0].Body
	if put["version"] != 4.0 || put["folder_id"] != "default" || put["alert_groups"] == nil {
		t.Fatalf("update body = %v", put)
	}
	if move := o2.find("PATCH", "/api/v2/default/downtimes/move"); len(move) != 1 || move[0].Body["dst_folder_id"] != "DF" {
		t.Fatalf("move = %+v", move)
	}
}

func TestDowntimeIsCancelledBeforeItIsDeleted(t *testing.T) {
	d := newDowntime()
	now := metav1.Now()
	d.DeletionTimestamp = &now
	d.Status = o2operator.OpenObserveDowntimeStatus{DowntimeID: "DT1", Organization: "default"}
	var order []string
	track := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { order = append(order, name); fmt.Fprint(w, `{}`) }
	}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                    answer(orgsBody),
		"GET /api/v2/default/downtimes/DT1":         answer(`{"id":"DT1","status":"scheduled","folder_id":"DF"}`),
		"POST /api/v2/default/downtimes/DT1/cancel": track("cancel"),
		"DELETE /api/v2/default/downtimes/DT1":      track("delete"),
	}, d)
	if _, err := (&DowntimeReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "cancel,delete" {
		t.Fatalf("calls = %v", order)
	}
}

func TestFinishedDowntimeIsNotCreatedAgain(t *testing.T) {
	d := newDowntime()
	d.Generation = 2
	d.Status = o2operator.OpenObserveDowntimeStatus{DowntimeID: "DT1", Organization: "default", State: "ended", ObservedGeneration: 1}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                       answer(orgsBody),
		"GET /api/v2/default/folders/downtimes":        answer(`{"list":[{"folderId":"DF","name":"ops"}]}`),
		"GET /api/v2/default/folders/alerts/name/team": answer(`{"folderId":"AF","name":"team"}`),
		"GET /api/v2/default/downtimes/DT1":            reply(404, `{"code":404,"message":"Downtime not found"}`),
	}, d, syncedAlert(""))
	if ready := reconcileOnce(t, k8s, &DowntimeReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveDowntime{}); ready.Reason != "Finished" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/downtimes") != 0 {
		t.Fatal("an ended downtime the server's retention removed must not come back")
	}
}

func TestDowntimeFollowsAReplacedAlert(t *testing.T) {
	for _, tc := range []struct {
		name, stored string
		puts         int
	}{
		{"alert replaced since the last sync", "A0", 1},
		{"alert unchanged", "A1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDowntime()
			d.Status = o2operator.OpenObserveDowntimeStatus{DowntimeID: "DT1", Organization: "default", ObservedGeneration: 1,
				State: "scheduled", LastSyncTime: &metav1.Time{Time: time.Now()}}
			stored := fmt.Sprintf(`{"id":"DT1","status":"scheduled","folder_id":"DF","version":1,
				"targets":[{"module":"alerts","folders":{"kind":"some","folder_ids":["AF"]},"ids":[%q],"incident_mode":"none"}]}`, tc.stored)
			k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
				"GET /api/organizations":                       answer(orgsBody),
				"GET /api/v2/default/folders/downtimes":        answer(`{"list":[{"folderId":"DF","name":"ops"}]}`),
				"GET /api/v2/default/folders/alerts/name/team": answer(`{"folderId":"AF","name":"team"}`),
				"GET /api/v2/default/downtimes/DT1":            answer(stored),
				"PUT /api/v2/default/downtimes/DT1":            answer(`{}`),
			}, d, syncedAlert(""))
			reconcileOnce(t, k8s, &DowntimeReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveDowntime{})
			put := o2.find("PUT", "/api/v2/default/downtimes/DT1")
			if len(put) != tc.puts {
				t.Fatalf("PUTs = %d, want %d", len(put), tc.puts)
			}
			if tc.puts == 1 && put[0].Body["targets"].([]interface{})[0].(map[string]interface{})["ids"].([]interface{})[0] != "A1" {
				t.Fatalf("update body = %v", put[0].Body)
			}
		})
	}
}

func newRegexPattern() *o2operator.OpenObserveRegexPattern {
	return &o2operator.OpenObserveRegexPattern{ObjectMeta: entMeta(regexPatternFinalizer), Spec: o2operator.OpenObserveRegexPatternSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "ssn", Description: "d", Pattern: `\d{3}`}}
}

func TestRegexPatternIsCreatedAndFoundByName(t *testing.T) {
	listed := `{"patterns":[]}`
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":       answer(orgsBody),
		"GET /api/default/re_patterns": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, listed) },
		"POST /api/default/re_patterns": func(w http.ResponseWriter, r *http.Request) {
			listed = `{"patterns":[{"id":"P1","name":"ssn","description":"d","pattern":"\\d{3}"}]}`
			fmt.Fprint(w, `{"code":200,"message":"Pattern created successfully"}`)
		},
		"PUT /api/default/re_patterns/P1": answer(`{}`),
	}, newRegexPattern())
	r := &RegexPatternReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveRegexPattern{}
	if ready := reconcileOnce(t, k8s, r, got); ready.Reason != "Created" || got.Status.PatternID != "P1" {
		t.Fatalf("Ready = %+v, status %+v", ready, got.Status)
	}
	if b := o2.find("POST", "/api/default/re_patterns")[0].Body; b["name"] != "ssn" || b["pattern"] != `\d{3}` || b["description"] != "d" {
		t.Fatalf("create body = %v", b)
	}
	got.Spec.Pattern, got.Generation = `\d{4}`, 2
	_ = k8s.Update(context.Background(), got)
	reconcileOnce(t, k8s, r, got)
	if put := o2.find("PUT", "/api/default/re_patterns/P1"); len(put) != 1 || put[0].Body["pattern"] != `\d{4}` {
		t.Fatalf("update = %+v", put)
	}
}

func TestRegexPatternInUseWaitsForItsAssociations(t *testing.T) {
	p := newRegexPattern()
	now := metav1.Now()
	p.DeletionTimestamp = &now
	p.Status = o2operator.OpenObserveRegexPatternStatus{PatternID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"DELETE /api/default/re_patterns/P1": reply(400, `{"code":400,"message":"Cannot delete pattern, associated with [\"default/logs/app:message\"]"}`),
	}, p)
	got := &o2operator.OpenObserveRegexPattern{}
	if ready := reconcileOnce(t, k8s, &RegexPatternReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "PatternInUse" {
		t.Fatalf("Ready = %+v", ready)
	}
}

func newAssociation() *o2operator.OpenObserveStreamPatternAssociation {
	return &o2operator.OpenObserveStreamPatternAssociation{ObjectMeta: entMeta(patternAssociationFinalizer), Spec: o2operator.OpenObserveStreamPatternAssociationSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, StreamName: "app", Field: "message", PatternRef: "e1", Policy: "Redact"}}
}

func syncedPattern() *o2operator.OpenObserveRegexPattern {
	p := newRegexPattern()
	p.Status = o2operator.OpenObserveRegexPatternStatus{PatternID: "P1", Organization: "default"}
	return p
}

func TestAssociationIsAddedAndEditedAsRemovePlusAdd(t *testing.T) {
	schema := `{"name":"app","pattern_associations":[]}`
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":              answer(orgsBody),
		"GET /api/default/re_patterns":        answer(`{"patterns":[{"id":"P1","name":"ssn","pattern":"x"}]}`),
		"GET /api/default/streams/app/schema": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, schema) },
		"PUT /api/default/streams/app/settings": func(w http.ResponseWriter, r *http.Request) {
			schema = `{"name":"app","pattern_associations":[{"field":"message","pattern_id":"P1","policy":"Redact","apply_at":"AtIngestion"}]}`
			fmt.Fprint(w, `{}`)
		},
	}, newAssociation(), syncedPattern())
	r := &StreamPatternAssociationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveStreamPatternAssociation{}
	if ready := reconcileOnce(t, k8s, r, got); ready.Reason != "Created" || got.Status.PatternName != "ssn" {
		t.Fatalf("Ready = %+v, status %+v", ready, got.Status)
	}
	add := o2.find("PUT", "/api/default/streams/app/settings")[0]
	pa := add.Body["pattern_associations"].(map[string]interface{})
	if add.Query != "type=logs" || len(pa["add"].([]interface{})) != 1 || len(pa["remove"].([]interface{})) != 0 ||
		pa["add"].([]interface{})[0].(map[string]interface{})["apply_at"] != "AtIngestion" {
		t.Fatalf("add = %+v", add)
	}
	got.Spec.Policy, got.Generation = "Hash", 2
	_ = k8s.Update(context.Background(), got)
	reconcileOnce(t, k8s, r, got)
	edit := o2.find("PUT", "/api/default/streams/app/settings")[1].Body["pattern_associations"].(map[string]interface{})
	if edit["add"].([]interface{})[0].(map[string]interface{})["policy"] != "Hash" || edit["remove"].([]interface{})[0].(map[string]interface{})["policy"] != "Redact" {
		t.Fatalf("edit = %v", edit)
	}
}

func TestAssociationWaitsForItsStreamAndRefusesAnExistingOne(t *testing.T) {
	schema := reply(404, `{"code":404,"message":"stream not found"}`)
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":              answer(orgsBody),
		"GET /api/default/re_patterns":        answer(`{"patterns":[{"id":"P1","name":"ssn","pattern":"x"}]}`),
		"GET /api/default/streams/app/schema": func(w http.ResponseWriter, r *http.Request) { schema(w, r) },
	}
	k8s, o2 := driftFixture(t, handlers, newAssociation(), syncedPattern())
	r := &StreamPatternAssociationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if ready := reconcileOnce(t, k8s, r, &o2operator.OpenObserveStreamPatternAssociation{}); ready.Reason != "StreamNotFound" {
		t.Fatalf("Ready = %+v", ready)
	}
	schema = answer(`{"name":"app","pattern_associations":[{"field":"message","pattern_id":"P1","policy":"Redact","apply_at":"AtIngestion"}]}`)
	if ready := reconcileOnce(t, k8s, r, &o2operator.OpenObserveStreamPatternAssociation{}); ready.Reason != "AssociationExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/streams/app/settings") != 0 {
		t.Fatal("nothing may be written without adopt")
	}
}

func newTeam() *o2operator.OpenObserveOncallTeam {
	me := []o2operator.OncallPerson{{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "creds", Key: "username"}}}
	return &o2operator.OpenObserveOncallTeam{ObjectMeta: entMeta(oncallTeamFinalizer), Spec: o2operator.OpenObserveOncallTeamSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "sre", Timezone: "UTC", Members: me,
		Schedule: &o2operator.OncallSchedule{Rotations: []o2operator.OncallRotation{{ID: "primary", Name: "Primary",
			ShiftRules: []o2operator.OncallShiftRule{{Members: me, ShiftLength: "168h", Anchor: "2030-01-07T09:00:00Z",
				Restrictions: []o2operator.OncallRestriction{{Days: []string{"sat"}, StartTime: "22:00", EndTime: "24:00"}}}}}}},
		EscalationPolicy: &o2operator.OncallEscalationPolicy{Rungs: []o2operator.OncallRung{{Priority: 1, Channels: []string{"email"},
			Steps: []o2operator.OncallStep{{RotationIDs: []string{"primary"}}, {AfterSeconds: 300, WholeTeam: true}}}}},
		Channel: &o2operator.OncallChannel{}}}
}

func TestOncallTeamIsCreatedWithMembersFromASecretScheduleAndPolicy(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                      answer(orgsBody),
		"GET /api/default/oncall/teams":               answer(`[{"id":"X","name":"other"}]`),
		"POST /api/default/oncall/teams":              answer(`{"id":"T1","name":"sre","timezone":"UTC"}`),
		"GET /api/default/oncall/teams/T1/members":    answer(`[{"user_email":"stranger@example.com"}]`),
		"POST /api/default/oncall/teams/T1/members":   answer(`[]`),
		"DELETE /api/default/oncall/teams/T1/members": answer(`{}`),
		"PUT /api/default/oncall/teams/T1/schedule":   answer(`{}`),
		"PUT /api/default/oncall/teams/T1/policy":     answer(`{}`),
		"PUT /api/default/oncall/teams/T1/channel":    answer(`{}`),
		"GET /api/default/oncall/teams/T1/schedule":   answer(`{"rotations":[{"id":"primary"}]}`),
	}, newTeam())
	got := &o2operator.OpenObserveOncallTeam{}
	if ready := reconcileOnce(t, k8s, &OncallTeamReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	if create := o2.find("POST", "/api/default/oncall/teams")[0].Body; fmt.Sprint(create["members"]) != "[u]" || create["timezone"] != "UTC" {
		t.Fatalf("create body = %v", create)
	}
	if add := o2.find("POST", "/api/default/oncall/teams/T1/members"); len(add) != 1 || add[0].Body["user_email"] != "u" {
		t.Fatalf("member add = %+v", add)
	}
	if rm := o2.find("DELETE", "/api/default/oncall/teams/T1/members"); len(rm) != 1 || rm[0].Query != "user_email=stranger%40example.com" {
		t.Fatalf("member remove = %+v", rm)
	}
	rule := o2.find("PUT", "/api/default/oncall/teams/T1/schedule")[0].Body["rotations"].([]interface{})[0].(map[string]interface{})["shift_rules"].([]interface{})[0].(map[string]interface{})
	w := rule["restrictions"].([]interface{})[0].(map[string]interface{})
	if rule["shift_micros"] != 604800000000.0 || rule["members"].([]interface{})[0] != "u" || rule["name"] != "Base" ||
		w["days"].([]interface{})[0] != 5.0 || w["start_minute"] != 1320.0 || w["end_minute"] != 1440.0 {
		t.Fatalf("shift rule = %v", rule)
	}
	policy := o2.find("PUT", "/api/default/oncall/teams/T1/policy")[0].Body
	steps := policy["rungs"].([]interface{})[0].(map[string]interface{})["steps"].([]interface{})
	if steps[0].(map[string]interface{})["targets"].([]interface{})[0].(map[string]interface{})["rotation_id"] != "primary" ||
		steps[1].(map[string]interface{})["after_micros"] != 300000000.0 || policy["l0"].(map[string]interface{})["triage_budget_seconds"] != 90.0 {
		t.Fatalf("policy = %v", policy)
	}
	if ch := o2.find("PUT", "/api/default/oncall/teams/T1/channel")[0].Body; fmt.Sprint(ch["destinations"]) != "[]" {
		t.Fatalf("channel = %v", ch)
	}
	if got.Status.TeamID != "T1" || got.Status.Members != 1 || got.Status.Rotations != 1 {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestOncallTeamWithAMissingSecretWritesNothing(t *testing.T) {
	team := newTeam()
	team.Spec.Members[0].EmailFrom.Name = "absent"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, team)
	if ready := reconcileOnce(t, k8s, &OncallTeamReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveOncallTeam{}); ready.Reason != "SecretError" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/oncall/teams") != 0 {
		t.Fatal("no team may be created before its members resolve")
	}
}

func TestOwnershipRuleClaimsDimensionsForItsTeam(t *testing.T) {
	team := newTeam()
	team.Name = "sre"
	team.Status = o2operator.OpenObserveOncallTeamStatus{TeamID: "T1", Organization: "default"}
	rule := &o2operator.OpenObserveOncallOwnershipRule{ObjectMeta: entMeta(ownershipRuleFinalizer), Spec: o2operator.OpenObserveOncallOwnershipRuleSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, TeamRef: "sre", Dimensions: map[string]string{"service": "checkout"}}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/default/oncall/ownership":  answer(`[{"id":"R0","team_id":"T9","dimensions":{"service":"billing"}}]`),
		"POST /api/default/oncall/ownership": answer(`{"id":"R1","team_id":"T1","dimensions":{"service":"checkout"}}`),
	}, rule, team)
	got := &o2operator.OpenObserveOncallOwnershipRule{}
	if ready := reconcileOnce(t, k8s, &OncallOwnershipRuleReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready.Reason != "Created" || got.Status.RuleID != "R1" {
		t.Fatalf("Ready = %+v, status %+v", ready, got.Status)
	}
	if b := o2.find("POST", "/api/default/oncall/ownership")[0].Body; b["team_id"] != "T1" || b["dimensions"].(map[string]interface{})["service"] != "checkout" {
		t.Fatalf("create body = %v", b)
	}
}

func TestOwnershipRuleOnAClaimedPathIsRefused(t *testing.T) {
	rule := &o2operator.OpenObserveOncallOwnershipRule{ObjectMeta: entMeta(ownershipRuleFinalizer), Spec: o2operator.OpenObserveOncallOwnershipRuleSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, TeamID: "T1", Dimensions: map[string]string{"service": "checkout"}}}
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/oncall/ownership": answer(`[{"id":"R0","team_id":"T9","dimensions":{"service":"checkout"}}]`),
	}, rule)
	if ready := reconcileOnce(t, k8s, &OncallOwnershipRuleReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveOncallOwnershipRule{}); ready.Reason != "OwnershipRuleExists" {
		t.Fatalf("Ready = %+v", ready)
	}
}

func newIntegration() *o2operator.OpenObserveIncidentIntegration {
	off := false
	return &o2operator.OpenObserveIncidentIntegration{ObjectMeta: entMeta(incidentIntegrationFinalizer), Spec: o2operator.OpenObserveIncidentIntegrationSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "grafana", SourceType: "grafana", Enabled: &off,
		TokenSecretRef: &o2operator.IncidentTokenSecretRef{Name: "grafana-token"}}}
}

func TestIncidentIntegrationTokenGoesToAnOwnedSecretAndRotates(t *testing.T) {
	ii := newIntegration()
	ii.UID = "uid-1"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                                 answer(orgsBody),
		"POST /api/v2/default/incidents/integrations":            answer(`{"id":"I1","name":"grafana","token":"o2iat_one","enabled":true}`),
		"PATCH /api/v2/default/incidents/integrations/I1/enable": answer(`{}`),
		"PATCH /api/v2/default/incidents/integrations/I1":        answer(`{}`),
		"GET /api/v2/default/incidents/integrations/I1/senders":  answer(`{"senders":[]}`),
		"POST /api/v2/default/incidents/integrations/I1/rotate":  answer(`{"token":"o2iat_two"}`),
	}, ii)
	r := &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveIncidentIntegration{}
	if ready := reconcileOnce(t, k8s, r, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	if b := o2.find("POST", "/api/v2/default/incidents/integrations")[0].Body; b["source_type"] != "grafana" || fmt.Sprint(b["config"]) != "map[]" {
		t.Fatalf("create body = %v", b)
	}
	if en := o2.find("PATCH", "/api/v2/default/incidents/integrations/I1/enable"); len(en) != 1 || en[0].Body["enabled"] != false {
		t.Fatalf("enable = %+v", en)
	}
	sec := &corev1.Secret{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "grafana-token"}, sec); err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["token"]) != "o2iat_one" || string(sec.Data["url"]) != "/api/v2/default/incidents/events/o2iat_one" || !metav1.IsControlledBy(sec, got) {
		t.Fatalf("secret = %+v", sec)
	}
	if strings.Contains(fmt.Sprint(got.Status), "o2iat") {
		t.Fatal("the token must never reach the status")
	}
	got.Spec.RotateToken, got.Generation = 1, 2
	_ = k8s.Update(context.Background(), got)
	if ready := reconcileOnce(t, k8s, r, got); ready.Reason != "TokenRotated" || got.Status.TokenRotation != 1 {
		t.Fatalf("Ready = %+v, status %+v", ready, got.Status)
	}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "grafana-token"}, sec)
	if string(sec.Data["token"]) != "o2iat_two" {
		t.Fatalf("token after rotation = %q", sec.Data["token"])
	}
	if o2.count("GET", "/api/v2/default/incidents/integrations") != 0 {
		t.Fatal("the list creates the org's default integration, so it must not be read when the Secret is current")
	}
}

func TestIncidentIntegrationRefusesASecretItDoesNotOwn(t *testing.T) {
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-token", Namespace: "ns"}, Data: map[string][]byte{"token": []byte("keep")}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, newIntegration(), foreign)
	if ready := reconcileOnce(t, k8s, &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{}); ready.Reason != "SecretNotOwned" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations") != 0 {
		t.Fatal("no integration may be created whose token could not be stored")
	}
}

func TestReferrerOfAnEnterpriseRequiredResourceReportsIt(t *testing.T) {
	pattern := newRegexPattern()
	pattern.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "EnterpriseRequired", Message: "Regex patterns requires OpenObserve Enterprise"}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, newAssociation(), pattern)
	ready := reconcileOnce(t, k8s, &StreamPatternAssociationReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveStreamPatternAssociation{})
	if ready == nil || ready.Reason != "EnterpriseRequired" || !strings.Contains(ready.Message, "RegexPattern e1") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/streams/app/settings") != 0 {
		t.Fatal("nothing may be written")
	}
}

func TestIncidentIntegrationWithoutSecretWritesCreatesNothing(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                      answer(orgsBody),
		"POST /api/v2/default/incidents/integrations": answer(`{"id":"I1","name":"grafana","token":"o2iat_one"}`),
	}, newIntegration())
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "grafana-token", fmt.Errorf("RBAC"))
	denied := interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return forbidden
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	ready := reconcileOnce(t, denied, &IncidentIntegrationReconciler{Client: denied, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{})
	if ready == nil || ready.Reason != "SecretWriteForbidden" || !strings.Contains(ready.Message, "rbac.secretsWrite") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations") != 0 {
		t.Fatal("no integration may be created while its token could not be stored")
	}
}

// syncedIntegration is an integration synced as I1 at generation 1, now at generation 2, with its owned token Secret.
func syncedIntegration(data map[string][]byte) (*o2operator.OpenObserveIncidentIntegration, *corev1.Secret) {
	ii := newIntegration()
	ii.UID, ii.Generation = "uid-1", 2
	ii.Status = o2operator.OpenObserveIncidentIntegrationStatus{IntegrationID: "I1", Organization: "default", ObservedGeneration: 1, TokenSecret: "grafana-token"}
	yes := true
	owned := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-token", Namespace: "ns", Annotations: map[string]string{"openobserve.ai/integration-id": "I1"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: "IncidentIntegration", Name: "e1", UID: "uid-1", Controller: &yes}}},
		Data: data}
	return ii, owned
}

var syncedIntegrationAPI = map[string]http.HandlerFunc{
	"GET /api/organizations":                                 answer(orgsBody),
	"PATCH /api/v2/default/incidents/integrations/I1/enable": answer(`{}`),
	"PATCH /api/v2/default/incidents/integrations/I1":        answer(`{}`),
	"GET /api/v2/default/incidents/integrations/I1/senders":  answer(`{"senders":[]}`),
	"POST /api/v2/default/incidents/integrations/I1/rotate":  answer(`{"token":"o2iat_two"}`),
}

func TestIncidentTokenIsNotRotatedIntoAnImmutableSecret(t *testing.T) {
	ii, owned := syncedIntegration(map[string][]byte{"token": []byte("old"), "url": []byte("/api/v2/default/incidents/events/old")})
	ii.Spec.RotateToken = 1
	immutable := true
	owned.Immutable = &immutable
	k8s, o2 := driftFixture(t, syncedIntegrationAPI, ii, owned)
	ready := reconcileOnce(t, k8s, &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{})
	if ready == nil || ready.Reason != "SecretImmutable" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations/I1/rotate") != 0 {
		t.Fatal("a token whose Secret is immutable must not be rotated")
	}
}

func TestIncidentURLKeyChangeRewritesThePathWithoutRotating(t *testing.T) {
	ii, owned := syncedIntegration(map[string][]byte{"token": []byte("tok"), "url": []byte("/api/v2/default/incidents/events/tok")})
	ii.Spec.TokenSecretRef.URLKey = "path"
	k8s, o2 := driftFixture(t, syncedIntegrationAPI, ii, owned)
	if ready := reconcileOnce(t, k8s, &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{}); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %+v", ready)
	}
	sec := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "grafana-token"}, sec)
	if string(sec.Data["path"]) != "/api/v2/default/incidents/events/tok" || string(sec.Data["token"]) != "tok" {
		t.Fatalf("secret data = %q", sec.Data)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations/I1/rotate")+o2.count("GET", "/api/v2/default/incidents/integrations") != 0 {
		t.Fatal("a key change must reuse the stored token, not rotate or list")
	}
}

func TestIncidentTokenAndURLKeysMustDiffer(t *testing.T) {
	ii := newIntegration()
	ii.Spec.TokenSecretRef.URLKey = "token"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                      answer(orgsBody),
		"POST /api/v2/default/incidents/integrations": answer(`{"id":"I1","name":"grafana","token":"o2iat_one"}`),
	}, ii)
	ready := reconcileOnce(t, k8s, &IncidentIntegrationReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{})
	if ready == nil || ready.Status != metav1.ConditionFalse || !strings.Contains(ready.Message, "must differ") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations") != 0 {
		t.Fatal("no token may be issued whose Secret keys collide")
	}
}

func TestIncidentTokenIsNotRotatedWhenItsSecretCannotBeUpdated(t *testing.T) {
	ii := newIntegration()
	ii.UID, ii.Generation = "uid-1", 2
	ii.Spec.RotateToken = 1
	ii.Status = o2operator.OpenObserveIncidentIntegrationStatus{IntegrationID: "I1", Organization: "default", ObservedGeneration: 1, TokenSecret: "grafana-token"}
	yes := true
	owned := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "grafana-token", Namespace: "ns", Annotations: map[string]string{"openobserve.ai/integration-id": "I1"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: "IncidentIntegration", Name: "e1", UID: "uid-1", Controller: &yes}}},
		Data: map[string][]byte{"token": []byte("old")}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, ii, owned)
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "grafana-token", fmt.Errorf("RBAC"))
	denied := interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return forbidden
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	ready := reconcileOnce(t, denied, &IncidentIntegrationReconciler{Client: denied, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIncidentIntegration{})
	if ready == nil || ready.Reason != "SecretWriteForbidden" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/v2/default/incidents/integrations/I1/rotate") != 0 {
		t.Fatal("a token whose Secret cannot be updated must not be rotated")
	}
}
