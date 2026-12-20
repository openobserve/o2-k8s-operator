package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var sloKey = types.NamespacedName{Name: "s1", Namespace: "ns"}

func newSLO(sli o2operator.SLOIndicator) *o2operator.OpenObserveSLO {
	return &o2operator.OpenObserveSLO{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "ns", Generation: 1, Finalizers: []string{sloFinalizer}},
		Spec: o2operator.OpenObserveSLOSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "checkout",
			Target: 99.5, WindowSecs: 2592000, SliceIntervalSecs: 300, SLI: sli},
	}
}

func singleQuerySLI() o2operator.SLOIndicator {
	return o2operator.SLOIndicator{Count: &o2operator.SLOCountIndicator{SingleQuery: &o2operator.SLOSingleQuery{
		Stream: "app", StreamType: "logs", GoodExpr: "status < 500"}}}
}

func reconcileSLO(t *testing.T, k8s client.Client) (*o2operator.OpenObserveSLO, error) {
	t.Helper()
	r := &SLOReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: sloKey})
	got := &o2operator.OpenObserveSLO{}
	_ = k8s.Get(context.Background(), sloKey, got)
	return got, err
}

func TestSLOIsCreatedWithItsIndicator(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos":    answer(`{"list":[{"id":"S9","name":"checkout","folder_id":"other"}]}`),
		"POST /api/default/slos":   answer(`{"code":200,"message":"SLO saved","id":"S1","name":"checkout"}`),
		"GET /api/default/slos/S1": answer(`{"id":"S1","name":"checkout","sli_type":"count","definition_generation":1}`),
	}, newSLO(singleQuerySLI()))
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	list := o2.find("GET", "/api/default/slos")
	if len(list) != 1 || list[0].Query != "folder=default" {
		t.Fatalf("an existing SLO is looked up in the target folder only, got %+v", list)
	}
	post := o2.find("POST", "/api/default/slos")
	if len(post) != 1 {
		t.Fatalf("create calls = %+v", post)
	}
	b := post[0].Body
	src := b["config"].(map[string]interface{})["source"].(map[string]interface{})
	q := src["query"].(map[string]interface{})
	if b["sli_type"] != "count" || src["mode"] != "single_query" || q["good_expr"] != "status < 500" || q["stream_type"] != "logs" ||
		b["target"] != 99.5 || b["window_secs"] != 2592000.0 || b["slice_interval_secs"] != 300.0 || b["folder_id"] != "default" || b["enabled"] != false {
		t.Fatalf("create body = %v", b)
	}
	if _, sent := q["scope"]; sent {
		t.Fatal("an unset scope must be left out, which counts every row")
	}
	if got.Status.SloID != "S1" || got.Status.SliType != "count" || got.Status.DefinitionGeneration != 1 {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestSLOIndicatorShapesOnTheWire(t *testing.T) {
	cases := map[string]struct {
		sli  o2operator.SLOIndicator
		want string
	}{
		"dual query": {o2operator.SLOIndicator{Count: &o2operator.SLOCountIndicator{DualQuery: &o2operator.SLODualQuery{
			Good:  o2operator.SLOCountQuery{Stream: "a", StreamType: "logs", SQL: "g"},
			Total: o2operator.SLOCountQuery{Stream: "b", StreamType: "logs", SQL: "t"}}}},
			`{"source":{"mode":"dual_query","query":{"good":{"stream":"a","stream_type":"logs","sql":"g"},"total":{"stream":"b","stream_type":"logs","sql":"t"}}}}`},
		"promql": {o2operator.SLOIndicator{Count: &o2operator.SLOCountIndicator{PromQL: &o2operator.SLOPromQLQuery{Good: "g", Total: "t"}}},
			`{"source":{"mode":"prom_ql","query":{"good":"g","total":"t"}}}`},
		"time slice": {o2operator.SLOIndicator{TimeSlice: &o2operator.SLOTimeSliceIndicator{Stream: "a", StreamType: "logs",
			QueryLanguage: "sql", Query: "avg(x)", Comparator: "<", Threshold: 500, AbsentIsBad: true}},
			`{"stream":"a","stream_type":"logs","query_language":"sql","query":"avg(x)","comparator":"<","threshold":500,"absent_is_bad":true}`},
		"alert by id": {o2operator.SLOIndicator{Alert: &o2operator.SLOAlertIndicator{AlertID: "K1"}}, `{"alert_id":"K1"}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
				"GET /api/default/slos":  answer(`{"list":[]}`),
				"POST /api/default/slos": answer(`{"id":"S1"}`),
			}, newSLO(tc.sli))
			if _, err := reconcileSLO(t, k8s); err != nil {
				t.Fatal(err)
			}
			post := o2.find("POST", "/api/default/slos")
			if len(post) != 1 {
				t.Fatalf("create calls = %+v", post)
			}
			var want interface{}
			_ = json.Unmarshal([]byte(tc.want), &want)
			if got := mustJSON(t, post[0].Body["config"]); got != mustJSON(t, want) {
				t.Fatalf("config = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSLOAlertIndicatorWaitsForItsAlert(t *testing.T) {
	k8s, o2 := driftFixture(t, nil, newSLO(o2operator.SLOIndicator{Alert: &o2operator.SLOAlertIndicator{AlertRef: "a1"}}))
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "AlertNotReady" {
		t.Fatalf("want Ready=False AlertNotReady, got %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/default/slos") != 0 {
		t.Fatal("nothing may be written before the source alert has an ID")
	}
}

func TestSLOWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": answer(`{"list":[{"id":"OLD","name":"checkout","folder_id":"default"}]}`),
	}, newSLO(singleQuerySLI()))
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SLOExists" {
		t.Fatalf("want Ready=False SLOExists, got %+v", got.Status.Conditions)
	}
	if o2.count("PUT", "/api/default/slos/OLD") != 0 || o2.count("POST", "/api/default/slos") != 0 {
		t.Fatal("an existing SLO must not be changed without spec.adopt")
	}
}

func TestSLODeletedInTheUIIsCreatedAgain(t *testing.T) {
	slo := newSLO(singleQuerySLI())
	slo.Status = o2operator.OpenObserveSLOStatus{SloID: "GONE", Organization: "default"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/slos": answer(`{"id":"NEW"}`),
	}, slo)
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.SloID != "NEW" || o2.count("PUT", "/api/default/slos/GONE") != 0 {
		t.Fatalf("want a new SLO without updating the missing one, got %q", got.Status.SloID)
	}
}

func TestSLOUpdateKeepsTheID(t *testing.T) {
	slo := newSLO(singleQuerySLI())
	slo.Generation = 2
	slo.Spec.FolderID = "F2"
	slo.Status = o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default", ObservedGeneration: 1}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos/S1": answer(`{"id":"S1","name":"checkout","folder_id":"default"}`),
		"PUT /api/default/slos/S1": answer(`{}`),
	}, slo)
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	put := o2.find("PUT", "/api/default/slos/S1")
	if len(put) != 1 || put[0].Query != "folder=default" || put[0].Body["id"] != "S1" || put[0].Body["folder_id"] != "F2" || got.Status.SloID != "S1" {
		t.Fatalf("an update moves by folder_id and keeps the ID, got %+v", put)
	}
}

func TestSLOIsDeletedWithTheResource(t *testing.T) {
	slo := newSLO(singleQuerySLI())
	now := metav1.Now()
	slo.DeletionTimestamp = &now
	slo.Status = o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default", FolderID: "F1"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		// Enterprise authorizes an SLO as an alert of the folder the request names, so a moved SLO answers 403.
		"GET /api/default/slos/S1": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Unauthorized Access", http.StatusForbidden)
		},
		"GET /api/default/slos":       answer(`{"list":[{"id":"S1","name":"checkout","folder_id":"F2"}]}`),
		"DELETE /api/default/slos/S1": answer(`{}`),
	}, slo)
	if _, err := reconcileSLO(t, k8s); err != nil {
		t.Fatal(err)
	}
	if get := o2.find("GET", "/api/default/slos/S1"); len(get) != 1 || get[0].Query != "folder=F1" {
		t.Fatalf("the SLO is read in its last known folder, got %+v", get)
	}
	if del := o2.find("DELETE", "/api/default/slos/S1"); len(del) != 1 || del[0].Query != "folder=F2" {
		t.Fatalf("the SLO must be deleted in the folder it is in now, got %+v", del)
	}
}

func TestSLOAlertResolvesSloRef(t *testing.T) {
	alert := syncedAlert("")
	alert.Spec.QueryCondition = o2operator.QueryCondition{Type: "slo", SloCondition: &o2operator.SloCondition{
		SloRef: "s1", Kind: "error_budget", Operator: ">=", Critical: 50}}
	alert.Spec.TriggerCondition.Operator, alert.Spec.TriggerCondition.Threshold = "", 0
	slo := newSLO(singleQuerySLI())
	slo.Status = o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts":    answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/default/alerts/A1": answer(`{"id":"A1","name":"a1","query_condition":{"type":"slo"}}`),
		"PUT /api/v2/default/alerts/A1": answer(`{}`),
	}, alert, slo)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	put := o2.find("PUT", "/api/v2/default/alerts/A1")
	if len(put) != 1 {
		t.Fatalf("update calls = %+v", put)
	}
	qc := put[0].Body["query_condition"].(map[string]interface{})
	tc := put[0].Body["trigger_condition"].(map[string]interface{})
	if qc["slo_condition"].(map[string]interface{})["slo_id"] != "S1" || tc["operator"] != "=" || tc["threshold"] != 0.0 {
		t.Fatalf("query_condition = %v, trigger_condition = %v", qc, tc)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if got.Status.SloID != "S1" || got.Spec.QueryCondition.SloCondition.SloID != "" {
		t.Fatalf("the resolved ID goes to status only; status %q, spec %q", got.Status.SloID, got.Spec.QueryCondition.SloCondition.SloID)
	}
}

func TestSLOAlertWaitsForItsSLO(t *testing.T) {
	alert := syncedAlert("")
	alert.Spec.QueryCondition = o2operator.QueryCondition{Type: "slo", SloCondition: &o2operator.SloCondition{
		SloRef: "s1", Kind: "error_budget", Operator: ">=", Critical: 50}}
	k8s, o2 := driftFixture(t, nil, alert, newSLO(singleQuerySLI()))
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SloNotReady" {
		t.Fatalf("want Ready=False SloNotReady, got %+v", got.Status.Conditions)
	}
	if o2.count("PUT", "/api/v2/default/alerts/A1") != 0 {
		t.Fatal("nothing may be written before the SLO has an ID")
	}
	reqs := r.alertsReferencing(context.Background(), newSLO(singleQuerySLI()))
	if len(reqs) != 1 || reqs[0].Name != "a1" {
		t.Fatalf("an SLO change must requeue the alerts that reference it, got %+v", reqs)
	}
}

// mustJSON is v marshalled compactly, with keys in the order encoding/json gives a map.
func mustJSON(t *testing.T, v interface{}) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSLOIsNotCreatedWhenTheAccountCouldNotDeleteIt(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": answer(`{"list":[]}`),
		"GET /api/default/slos/o2-operator-access-check": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Unauthorized Access", http.StatusForbidden)
		},
	}, newSLO(singleQuerySLI()))
	got, err := reconcileSLO(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SLOAccessDenied" {
		t.Fatalf("want Ready=False SLOAccessDenied, got %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/default/slos") != 0 {
		t.Fatal("an SLO the account could not delete must not be created")
	}
}
