package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// driftCall is one request the fake OpenObserve received
type driftCall struct {
	Method, Path, Query string
	Body                map[string]interface{}
}

// driftO2 answers from handlers keyed by "METHOD /path" and records every call
type driftO2 struct {
	mu    sync.Mutex
	calls []driftCall
}

func (f *driftO2) count(method, path string) int {
	return len(f.find(method, path))
}

func (f *driftO2) find(method, path string) []driftCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []driftCall
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

// driftServer starts a fake OpenObserve that answers from handlers and records every call
func driftServer(t *testing.T, handlers map[string]http.HandlerFunc) (*driftO2, string) {
	t.Helper()
	o2 := &driftO2{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		o2.mu.Lock()
		o2.calls = append(o2.calls, driftCall{r.Method, r.URL.Path, r.URL.RawQuery, body})
		o2.mu.Unlock()
		if h, ok := handlers[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return o2, srv.URL
}

// driftFixture builds a fake cluster with a Ready Config pointing at a fake OpenObserve
func driftFixture(t *testing.T, handlers map[string]http.HandlerFunc, objs ...client.Object) (client.Client, *driftO2) {
	t.Helper()
	o2, url := driftServer(t, handlers)

	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = o2operator.AddToScheme(scheme)
	config := &o2operator.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: o2operator.OpenObserveConfigSpec{
			Endpoint:             url,
			Organization:         "default",
			CredentialsSecretRef: o2operator.SecretReference{Name: "creds"},
		},
		Status: o2operator.OpenObserveConfigStatus{Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, Reason: "Connected",
		}}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data:       map[string][]byte{"username": []byte("u"), "password": []byte("p")},
	}
	objs = append(objs, config, secret)
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithStatusSubresource(objs...).Build()
	return k8s, o2
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }
}

const orgsBody = `{"data":[{"identifier":"default","name":"default"}]}`

func syncedAlert(folderName string) *o2operator.OpenObserveAlert {
	return &o2operator.OpenObserveAlert{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns", Generation: 2, Finalizers: []string{alertFinalizer}},
		Spec: o2operator.OpenObserveAlertSpec{
			ConfigRef:      o2operator.ConfigReference{Name: "o2"},
			Name:           "a1",
			StreamName:     "app",
			StreamType:     "logs",
			Enabled:        true,
			Destinations:   []string{"d1"},
			FolderName:     folderName,
			QueryCondition: o2operator.QueryCondition{Type: "sql", SQL: "select count(*) from app"},
			TriggerCondition: o2operator.TriggerCondition{
				Frequency: 5, FrequencyType: "minutes", Period: 5, Operator: ">=", Threshold: 1,
			},
		},
		Status: o2operator.OpenObserveAlertStatus{OpenObserveID: "A1", Organization: "default", ObservedGeneration: 1},
	}
}

func TestAlertFolderChangeMovesInsteadOfRecreating(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/v2/default/folders/alerts": answer(`{"list":[{"folderId":"fA","name":"teamA"}]}`),
		"GET /api/v2/default/alerts": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("folder") == "fA" {
				fmt.Fprint(w, `{"list":[]}`)
				return
			}
			fmt.Fprint(w, `{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`)
		},
		"PATCH /api/v2/default/alerts/move": answer(`{}`),
		"GET /api/v2/default/alerts/A1":     answer(`{"id":"A1","name":"a1","runbook_url":"https://rb"}`),
		"PUT /api/v2/default/alerts/A1":     answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, syncedAlert("teamA"))
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	moves := o2.find("PATCH", "/api/v2/default/alerts/move")
	if len(moves) != 1 {
		t.Fatalf("expected one move call, got %d", len(moves))
	}
	if moves[0].Body["dst_folder_id"] != "fA" || fmt.Sprint(moves[0].Body["alert_ids"]) != "[A1]" {
		t.Fatalf("move body = %v", moves[0].Body)
	}
	puts := o2.find("PUT", "/api/v2/default/alerts/A1")
	if len(puts) != 1 || puts[0].Body["runbook_url"] != "https://rb" {
		t.Fatalf("expected one PUT keeping runbook_url, got %+v", puts)
	}
	if n := o2.count("DELETE", "/api/v2/default/alerts/A1"); n != 0 {
		t.Fatalf("folder change must not delete the alert (%d deletes)", n)
	}
	if n := o2.count("POST", "/api/v2/default/alerts"); n != 0 {
		t.Fatalf("folder change must not recreate the alert (%d creates)", n)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if got.Status.OpenObserveID != "A1" {
		t.Fatalf("alert ID must be kept, got %q", got.Status.OpenObserveID)
	}
}

// A failed folder lookup must not record the new folder as synced while the alert stays in the old one.
func TestAlertFolderLookupFailureRetriesInsteadOfSkippingMove(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/v2/default/folders/alerts": answer(`{"list":[{"folderId":"fA","name":"teamA"}]}`),
		"GET /api/v2/default/alerts": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"temporarily unavailable"}`, http.StatusInternalServerError)
		},
		"PATCH /api/v2/default/alerts/move": answer(`{}`),
		"GET /api/v2/default/alerts/A1":     answer(`{"id":"A1","name":"a1"}`),
		"PUT /api/v2/default/alerts/A1":     answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, syncedAlert("teamA"))
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err == nil {
		t.Fatal("reconcile must fail so the move is retried")
	}
	if n := o2.count("PUT", "/api/v2/default/alerts/A1"); n != 0 {
		t.Fatalf("alert must not be updated before its folder is known (%d PUTs)", n)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if got.Status.FolderID == "fA" {
		t.Fatal("status must not record the target folder before the alert is moved")
	}
	if got.Status.ObservedGeneration == got.Generation {
		t.Fatal("generation must not be marked synced")
	}
}

func TestAlertUpdateUsesStatusIDNotName(t *testing.T) {
	// Another folder holds an alert with the same name; the update must target the status ID only.
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/v2/default/alerts": answer(`{"list":[{"alert_id":"OTHER","name":"a1","folder_id":"elsewhere"},
			{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/default/alerts/A1": answer(`{"id":"A1","name":"a1"}`),
		"PUT /api/v2/default/alerts/A1": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, syncedAlert(""))
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := o2.count("PATCH", "/api/v2/default/alerts/move"); n != 0 {
		t.Fatalf("an alert already in its folder must not move (%d moves)", n)
	}
	if n := o2.count("PUT", "/api/v2/default/alerts/A1"); n != 1 {
		t.Fatalf("expected one PUT to the status ID, got %d", n)
	}
	if n := o2.count("PUT", "/api/v2/default/alerts/OTHER"); n != 0 {
		t.Fatal("the same-name alert in another folder must not be touched")
	}
}

func syncedDashboard(folderName string) *o2operator.OpenObserveDashboard {
	return &o2operator.OpenObserveDashboard{
		ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 2, Finalizers: []string{dashboardFinalizer}},
		Spec: o2operator.OpenObserveDashboardSpec{
			ConfigRef:  o2operator.ConfigReference{Name: "o2"},
			Title:      "T",
			FolderName: folderName,
			Dashboard:  runtime.RawExtension{Raw: []byte(`{"version":8,"tabs":[]}`)},
		},
		Status: o2operator.OpenObserveDashboardStatus{DashboardID: "D1", FolderID: "default", Organization: "default", ObservedGeneration: 1},
	}
}

const dashboardEnvelope = `{"v8":{"dashboardId":"D1","title":"T"},"version":8,"hash":"h1"}`

func TestDashboardEditUpdatesInPlace(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":         answer(orgsBody),
		"GET /api/default/dashboards/D1": answer(dashboardEnvelope),
		"GET /api/default/dashboards":    answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"T"}]}`),
		"PUT /api/default/dashboards/D1": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, syncedDashboard(""))
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	puts := o2.find("PUT", "/api/default/dashboards/D1")
	if len(puts) != 1 || puts[0].Query != "hash=h1" {
		t.Fatalf("expected one PUT with the envelope hash, got %+v", puts)
	}
	if n := o2.count("DELETE", "/api/default/dashboards/D1"); n != 0 {
		t.Fatalf("an edit must not delete the dashboard (%d deletes)", n)
	}
	if n := o2.count("POST", "/api/default/dashboards"); n != 0 {
		t.Fatalf("an edit must not recreate the dashboard (%d creates)", n)
	}
	got := &o2operator.OpenObserveDashboard{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "d1", Namespace: "ns"}, got)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("expected Ready=True, got %+v", ready)
	}
}

func TestDashboardFolderChangeMoves(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":                 answer(orgsBody),
		"GET /api/v2/default/folders/dashboards": answer(`{"list":[{"folderId":"fB","name":"teamB"}]}`),
		"GET /api/default/dashboards/D1":         answer(dashboardEnvelope),
		"GET /api/default/dashboards":            answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"T"}]}`),
		"PUT /api/default/folders/dashboards/D1": answer(`{}`),
		"PUT /api/default/dashboards/D1":         answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, syncedDashboard("teamB"))
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	moves := o2.find("PUT", "/api/default/folders/dashboards/D1")
	if len(moves) != 1 || moves[0].Body["from"] != "default" || moves[0].Body["to"] != "fB" {
		t.Fatalf("expected one move default->fB, got %+v", moves)
	}
	if n := o2.count("DELETE", "/api/default/dashboards/D1"); n != 0 {
		t.Fatalf("a folder change must not delete the dashboard (%d deletes)", n)
	}
	if n := o2.count("POST", "/api/default/dashboards"); n != 0 {
		t.Fatalf("a folder change must not recreate the dashboard (%d creates)", n)
	}
	got := &o2operator.OpenObserveDashboard{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "d1", Namespace: "ns"}, got)
	if got.Status.DashboardID != "D1" || got.Status.FolderID != "fB" {
		t.Fatalf("status = %+v, want D1 in fB", got.Status)
	}
}

func TestDashboardReadErrorDoesNotRecreate(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/default/dashboards/D1": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		},
	}
	k8s, o2 := driftFixture(t, handlers, syncedDashboard(""))
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err == nil {
		t.Fatal("expected the read error to be returned")
	}
	if n := o2.count("POST", "/api/default/dashboards"); n != 0 {
		t.Fatalf("a failed read must not create a duplicate (%d creates)", n)
	}
}

func TestDashboardAdoptionThatFailsToUpdateIsRetried(t *testing.T) {
	d := syncedDashboard("")
	d.Status = o2operator.OpenObserveDashboardStatus{Organization: "default", AppliedOrg: "default"}
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":         answer(orgsBody),
		"GET /api/default/dashboards":    answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"T","hash":"h1"}]}`),
		"GET /api/default/dashboards/D1": answer(dashboardEnvelope),
		"PUT /api/default/dashboards/D1": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"code":409,"message":"conflict"}`, http.StatusConflict)
		},
	}
	k8s, o2 := driftFixture(t, handlers, d)
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "d1", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("a failed adoption update must be returned for a retry")
	}
	if n := o2.count("PUT", "/api/default/dashboards/D1"); n != 1 {
		t.Fatalf("expected one adoption PUT, got %d", n)
	}
	got := &o2operator.OpenObserveDashboard{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.ObservedGeneration == got.Generation || meta.IsStatusConditionTrue(got.Status.Conditions, "Synced") {
		t.Fatalf("a failed adoption must not mark the generation synced: status = %+v", got.Status)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionFalse {
		t.Fatalf("expected Ready=False, got %+v", ready)
	}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if n := o2.count("PUT", "/api/default/dashboards/D1"); n != 2 {
		t.Fatalf("the next pass must try the update again, got %d PUTs", n)
	}
}

func TestSyncOrg(t *testing.T) {
	cases := []struct {
		name                                  string
		statusOrg, appliedOrg, orgName, found string
		wantOrg                               string
		wantMoved                             bool
	}{
		{"first sync", "", "", "team", "idA", "idA", false},
		{"unchanged", "idA", "team", "team", "idA", "idA", false},
		{"upgrade: same name resolves elsewhere", "idB", "", "team", "idA", "idB", false},
		{"resolver drift: same name resolves elsewhere", "idB", "team", "team", "idA", "idB", false},
		{"spec org changed", "idB", "team", "other", "idA", "idA", true},
	}
	for _, tc := range cases {
		org, moved := syncOrg(tc.statusOrg, tc.appliedOrg, tc.orgName, tc.found)
		if org != tc.wantOrg || moved != tc.wantMoved {
			t.Errorf("%s: got %s/%v, want %s/%v", tc.name, org, moved, tc.wantOrg, tc.wantMoved)
		}
	}
}

// orgPair lists org A whose identifier is "team" and org B whose display name is "team"
const orgPair = `{"data":[{"identifier":"team","name":"Org A"},{"identifier":"orgb","name":"team"}]}`

func TestAlertNotDeletedWhenOnlyResolutionChanged(t *testing.T) {
	alert := syncedAlert("")
	alert.Spec.Org = "team"
	alert.Status.Organization = "team" // synced by a release that resolved the identifier first
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":     answer(orgPair),
		"GET /api/v2/team/alerts":    answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/team/alerts/A1": answer(`{"id":"A1","name":"a1"}`),
		"PUT /api/v2/team/alerts/A1": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	for _, c := range o2.calls {
		if c.Method == "DELETE" || c.Method == "POST" || strings.Contains(c.Path, "/orgb/") {
			t.Fatalf("a resolution change alone must not move the alert, got %s %s", c.Method, c.Path)
		}
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if got.Status.Organization != "team" || got.Status.AppliedOrg != "team" || got.Status.OpenObserveID != "A1" {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestAlertOrgChangeDeletesWithStatusFolderID(t *testing.T) {
	alert := syncedAlert("")
	alert.Spec.Org = "default"
	alert.Status.Organization = "orgb"
	alert.Status.AppliedOrg = "team"
	alert.Status.FolderID = "fOld"
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":        answer(orgsBody),
		"DELETE /api/v2/orgb/alerts/A1": answer(`{}`),
		"GET /api/v2/default/alerts":    answer(`{"list":[]}`),
		"POST /api/v2/default/alerts":   answer(`{"id":"NEW"}`),
	}
	k8s, o2 := driftFixture(t, handlers, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	dels := o2.find("DELETE", "/api/v2/orgb/alerts/A1")
	if len(dels) != 1 || dels[0].Query != "folder=fOld" {
		t.Fatalf("expected one delete in the old org with the status folder ID, got %+v", dels)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}, got)
	if got.Status.OpenObserveID != "NEW" || got.Status.Organization != "default" || got.Status.AppliedOrg != "default" ||
		got.Status.FolderID != "default" {
		t.Fatalf("status after the org move = %+v", got.Status)
	}
}

func TestAdoptedAlertUpdateFailureIsRetried(t *testing.T) {
	alert := syncedAlert("")
	alert.Status = o2operator.OpenObserveAlertStatus{}
	failPut := true
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":        answer(orgsBody),
		"GET /api/v2/default/alerts":    answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/default/alerts/A1": answer(`{"id":"A1","name":"a1"}`),
		"PUT /api/v2/default/alerts/A1": func(w http.ResponseWriter, r *http.Request) {
			if failPut {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{}`)
		},
	}
	k8s, _ := driftFixture(t, handlers, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	key := types.NamespacedName{Name: "a1", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("expected the failed adoption update to be returned")
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.OpenObserveID != "" || got.Status.ObservedGeneration == got.Generation {
		t.Fatalf("a failed adoption must neither record the ID nor mark the generation observed: %+v", got.Status)
	}

	failPut = false
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.OpenObserveID != "A1" || got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("the retried adoption must record the ID and mark the generation observed: %+v", got.Status)
	}
}

func TestDashboardNotDeletedWhenOnlyResolutionChanged(t *testing.T) {
	dash := syncedDashboard("")
	dash.Spec.Org = "team"
	dash.Status.Organization = "team"
	handlers := map[string]http.HandlerFunc{
		"GET /api/organizations":      answer(orgPair),
		"GET /api/team/dashboards/D1": answer(dashboardEnvelope),
		"GET /api/team/dashboards":    answer(`{"dashboards":[{"dashboard_id":"D1","folder_id":"default","title":"T"}]}`),
		"PUT /api/team/dashboards/D1": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, dash)
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	for _, c := range o2.calls {
		if c.Method == "DELETE" || c.Method == "POST" || strings.Contains(c.Path, "/orgb/") {
			t.Fatalf("a resolution change alone must not move the dashboard, got %s %s", c.Method, c.Path)
		}
	}
	if n := o2.count("PUT", "/api/team/dashboards/D1"); n != 1 {
		t.Fatalf("expected the update in the synced org, got %d", n)
	}
}

func deletingDashboard(id string) *o2operator.OpenObserveDashboard {
	dash := syncedDashboard("")
	now := metav1.Now()
	dash.DeletionTimestamp = &now
	dash.Status.DashboardID = id
	return dash
}

func TestDashboardDeleteRemovesOnlyItsOwnDashboard(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET /api/default/dashboards": answer(`{"dashboards":[{"dashboard_id":"D2","folder_id":"default","title":"T"},
			{"dashboard_id":"D1","folder_id":"default","title":"T"}]}`),
		"DELETE /api/default/dashboards/D1": answer(`{}`),
		"DELETE /api/default/dashboards/D2": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, deletingDashboard("D1"))
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := o2.count("DELETE", "/api/default/dashboards/D1"); n != 1 {
		t.Fatalf("expected the status dashboard deleted once, got %d", n)
	}
	if n := o2.count("DELETE", "/api/default/dashboards/D2"); n != 0 {
		t.Fatal("a same-title dashboard the operator did not create must not be deleted")
	}
}

func TestNeverCreatedDashboardDeletesNothing(t *testing.T) {
	k8s, o2 := driftFixture(t, nil, deletingDashboard(""))
	r := &DashboardReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d1", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(o2.calls) != 0 {
		t.Fatalf("expected no OpenObserve calls, got %+v", o2.calls)
	}
	if err := k8s.Get(context.Background(), types.NamespacedName{Name: "d1", Namespace: "ns"}, &o2operator.OpenObserveDashboard{}); err == nil {
		t.Fatal("finalizer not removed")
	}
}

func TestPipelineIDToDelete(t *testing.T) {
	list := []openobserve.PipelineListItem{
		{PipelineID: "P1", Name: "dup"}, {PipelineID: "P2", Name: "dup"}, {PipelineID: "P3", Name: "solo"},
	}
	cases := []struct{ statusID, name, want string }{
		{"P2", "dup", "P2"},
		{"dup", "dup", ""},
		{"solo", "solo", "P3"},
		{"GONE", "solo", ""},
	}
	for _, tc := range cases {
		if got := pipelineIDToDelete(list, tc.statusID, tc.name); got != tc.want {
			t.Errorf("status %q name %q: got %q, want %q", tc.statusID, tc.name, got, tc.want)
		}
	}
}

func TestPipelineDeleteRemovesOnlyItsOwnPipeline(t *testing.T) {
	now := metav1.Now()
	pipeline := &o2operator.OpenObservePipeline{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", DeletionTimestamp: &now, Finalizers: []string{pipelineFinalizer}},
		Spec: o2operator.OpenObservePipelineSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "dup",
			Source: o2operator.PipelineSource{StreamName: "app", StreamType: "logs"}},
		Status: o2operator.OpenObservePipelineStatus{OpenObservePipelineID: "P2", Organization: "default"},
	}
	handlers := map[string]http.HandlerFunc{
		"GET /api/default/pipelines":       answer(`{"list":[{"pipeline_id":"P1","name":"dup"},{"pipeline_id":"P2","name":"dup"}]}`),
		"DELETE /api/default/pipelines/P1": answer(`{}`),
		"DELETE /api/default/pipelines/P2": answer(`{}`),
	}
	k8s, o2 := driftFixture(t, handlers, pipeline)
	r := &PipelineReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "p", Namespace: "ns"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if o2.count("DELETE", "/api/default/pipelines/P2") != 1 || o2.count("DELETE", "/api/default/pipelines/P1") != 0 {
		t.Fatalf("expected only P2 deleted, calls %+v", o2.calls)
	}
}

func TestPipelineDeleteKeepsTheFinalizerWhenTheListFails(t *testing.T) {
	now := metav1.Now()
	pipeline := &o2operator.OpenObservePipeline{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", DeletionTimestamp: &now, Finalizers: []string{pipelineFinalizer}},
		Spec: o2operator.OpenObservePipelineSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "p1",
			Source: o2operator.PipelineSource{StreamName: "app", StreamType: "logs"}},
		Status: o2operator.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default"},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/pipelines": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		},
		"DELETE /api/default/pipelines/P1": answer(`{}`),
	}, pipeline)
	r := &PipelineReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: record.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "p", Namespace: "ns"}
	if res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); res.RequeueAfter != deleteTemporaryRetry {
		t.Fatalf("a failed pipeline list is retried after %v: %+v", deleteTemporaryRetry, res)
	}
	got := &o2operator.OpenObservePipeline{}
	if err := k8s.Get(context.Background(), key, got); err != nil || len(got.Finalizers) != 1 {
		t.Fatalf("the finalizer must stay until the pipeline is known to be gone: %v %v", err, got.Finalizers)
	}
	if o2.count("DELETE", "/api/default/pipelines/P1") != 0 {
		t.Fatal("nothing is deleted while the pipeline cannot be found")
	}
}
