package controller

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var folderKey = types.NamespacedName{Name: "f1", Namespace: "ns"}

func newFolder(adopt bool) *o2operator.OpenObserveFolder {
	return &o2operator.OpenObserveFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "f1", Namespace: "ns", Generation: 1, Finalizers: []string{folderFinalizer}},
		Spec: o2operator.OpenObserveFolderSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Type: "dashboards", Name: "Team", Description: "team dashboards", Adopt: adopt},
	}
}

func reconcileFolder(t *testing.T, k8s client.Client) (*o2operator.OpenObserveFolder, error) {
	t.Helper()
	r := &FolderReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: folderKey})
	got := &o2operator.OpenObserveFolder{}
	_ = k8s.Get(context.Background(), folderKey, got)
	return got, err
}

func TestFolderIsCreatedWhenAbsent(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"POST /api/v2/default/folders/dashboards": answer(`{"folderId":"F1","name":"Team","description":"team dashboards"}`),
	}, newFolder(false))
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.FolderID != "F1" || meta.FindStatusCondition(got.Status.Conditions, "Ready").Status != metav1.ConditionTrue {
		t.Fatalf("status = %+v", got.Status)
	}
	created := o2.find("POST", "/api/v2/default/folders/dashboards")
	if len(created) != 1 || created[0].Body["name"] != "Team" {
		t.Fatalf("create calls = %+v", created)
	}
	if _, sent := created[0].Body["icon"]; sent {
		t.Fatal("an unset icon must not be sent")
	}
}

func TestFolderWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/folders/dashboards/name/Team": answer(`{"folderId":"OLD","name":"Team"}`),
	}, newFolder(false))
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "FolderExists" || got.Status.FolderID != "" {
		t.Fatalf("want Ready=False FolderExists and no folder ID, got %+v %q", ready, got.Status.FolderID)
	}
	if o2.count("POST", "/api/v2/default/folders/dashboards") != 0 || o2.count("PUT", "/api/v2/default/folders/dashboards/OLD") != 0 {
		t.Fatal("an existing folder must not be created again or changed without spec.adopt")
	}
}

func TestFolderAdoptKeepsTheIconSetInTheUI(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/folders/dashboards/name/Team": answer(`{"folderId":"OLD","name":"Team","icon":"o2:redis"}`),
		"GET /api/v2/default/folders/dashboards/OLD":       answer(`{"folderId":"OLD","name":"Team","icon":"o2:redis"}`),
		"PUT /api/v2/default/folders/dashboards/OLD":       answer(`{}`),
	}, newFolder(true))
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.FolderID != "OLD" {
		t.Fatalf("adopt must take over the existing folder, got %q", got.Status.FolderID)
	}
	put := o2.find("PUT", "/api/v2/default/folders/dashboards/OLD")
	if len(put) != 1 || put[0].Body["icon"] != "o2:redis" || put[0].Body["description"] != "team dashboards" {
		t.Fatalf("the update must send the spec's description and keep the server's icon, got %+v", put)
	}
}

// folderAPI lists no folder named Team until the POST, which answers with createBody, then lists it as F1.
func folderAPI(createBody string) map[string]http.HandlerFunc {
	var created atomic.Bool
	return map[string]http.HandlerFunc{
		"GET /api/v2/default/folders/dashboards/name/Team": func(w http.ResponseWriter, r *http.Request) {
			if !created.Load() {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"folderId":"F1","name":"Team"}`)
		},
		"POST /api/v2/default/folders/dashboards": func(w http.ResponseWriter, r *http.Request) {
			created.Store(true)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, createBody)
		},
		"GET /api/v2/default/folders/dashboards/F1": answer(`{"folderId":"F1","name":"Team"}`),
		"PUT /api/v2/default/folders/dashboards/F1": answer(`{}`),
	}
}

func TestFolderCreatedWithAnEmptyResponseRecordsItsID(t *testing.T) {
	k8s, _ := driftFixture(t, folderAPI(""), newFolder(false))
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); got.Status.FolderID != "F1" || ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("an empty create response must be resolved to the new folder's ID: %q %+v", got.Status.FolderID, ready)
	}
	got.Generation = 2
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got, _ = reconcileFolder(t, k8s)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("the folder the operator created must stay its own: %+v", ready)
	}
}

func TestFolderCreatedDuringAStatusRaceStaysOwned(t *testing.T) {
	k8s, o2 := driftFixture(t, folderAPI(`{"folderId":"F1","name":"Team"}`), newFolder(false))
	racy := statusRace(k8s, 1, nil)
	if _, err := (&FolderReconciler{Client: racy, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: folderKey}); err != nil {
		t.Fatal(err)
	}
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); got.Status.FolderID != "F1" || ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("the folder the operator created must stay its own: %q %+v", got.Status.FolderID, ready)
	}
	if o2.count("POST", "/api/v2/default/folders/dashboards") != 1 {
		t.Fatal("the folder is created once")
	}
}

func TestRecoveredFolderClearsItsConfigErrorWithResyncOff(t *testing.T) {
	f := newFolder(false)
	f.Status = o2operator.OpenObserveFolderStatus{FolderID: "F1", Organization: "default", ObservedGeneration: 1,
		Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ConfigError", Message: "not ready",
			LastTransitionTime: metav1.Now()}}}
	k8s, _ := driftFixture(t, folderAPI(""), f)
	got, err := reconcileFolder(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("a recovered Config must clear the folder's failure, got %+v", ready)
	}
}

func deletingFolder() *o2operator.OpenObserveFolder {
	f := newFolder(false)
	now := metav1.Now()
	f.DeletionTimestamp = &now
	f.Status.FolderID = "F1"
	return f
}

func TestNonEmptyFolderIsNotDeleted(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/dashboards": answer(`{"dashboards":[{"dashboard_id":"D1","title":"x"}]}`),
	}, deletingFolder())
	got, _ := reconcileFolder(t, k8s)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "FolderNotEmpty" {
		t.Fatalf("want Ready=False FolderNotEmpty, got %+v", ready)
	}
	if o2.count("DELETE", "/api/v2/default/folders/dashboards/F1") != 0 {
		t.Fatal("a folder holding dashboards must not be deleted")
	}
	if len(got.Finalizers) != 1 {
		t.Fatal("the finalizer must stay while the folder is not empty")
	}
}

func TestEmptyFolderIsDeleted(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/dashboards":                  answer(`{"dashboards":[]}`),
		"DELETE /api/v2/default/folders/dashboards/F1": answer(`{}`),
	}, deletingFolder())
	if _, err := reconcileFolder(t, k8s); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/v2/default/folders/dashboards/F1") != 1 {
		t.Fatal("an empty folder must be deleted")
	}
}

func TestResyncDue(t *testing.T) {
	old := &metav1.Time{Time: time.Now().Add(-time.Hour)}
	recent := &metav1.Time{Time: time.Now()}
	cases := []struct {
		last     *metav1.Time
		interval time.Duration
		want     bool
	}{
		{old, 10 * time.Minute, true},
		{recent, 10 * time.Minute, false},
		{old, 0, false},
		{nil, 10 * time.Minute, false},
	}
	for _, c := range cases {
		if got := resyncDue(c.last, c.interval); got != c.want {
			t.Errorf("resyncDue(%v, %v) = %v, want %v", c.last, c.interval, got, c.want)
		}
	}
	if r := resyncResult(10 * time.Minute); r.RequeueAfter < 10*time.Minute || r.RequeueAfter > 11*time.Minute {
		t.Errorf("requeue = %v, want 10 to 11 minutes", r.RequeueAfter)
	}
	if r := resyncResult(0); r.RequeueAfter != 0 {
		t.Errorf("resync off must not requeue, got %v", r.RequeueAfter)
	}
}

func TestSyncedTemplateIsWrittenAgainAfterTheResyncInterval(t *testing.T) {
	tpl := &o2operator.OpenObserveAlertTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns", Generation: 1, Finalizers: []string{alertTemplateFinalizer}},
		Spec: o2operator.OpenObserveAlertTemplateSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name: "t1", Title: "t", Body: "{}", Type: "http"},
		Status: o2operator.OpenObserveAlertTemplateStatus{ObservedGeneration: 1,
			LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Hour)}},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/templates/t1": answer(`{"name":"t1","body":"changed in the UI","type":"http"}`),
		"PUT /api/default/alerts/templates/t1": answer(`{}`),
	}, tpl)
	r := &AlertTemplateReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "t1", Namespace: "ns"}})
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("PUT", "/api/default/alerts/templates/t1") != 1 {
		t.Fatal("a template unchanged in Kubernetes for longer than the resync interval must be written again")
	}
	if res.RequeueAfter < 10*time.Minute {
		t.Fatalf("requeue = %v, want the next drift check", res.RequeueAfter)
	}
	r.ResyncInterval = 0
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "t1", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	if o2.count("PUT", "/api/default/alerts/templates/t1") != 1 {
		t.Fatal("with RESYNC_INTERVAL_SECONDS=0 an unchanged template must not be written")
	}
}
