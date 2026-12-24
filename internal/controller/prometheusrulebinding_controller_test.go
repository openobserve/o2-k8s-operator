package controller

import (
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

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/promrule"
)

const testUser = "operator@example.com"

// fakeO2 is an in-memory stand-in for the OpenObserve alert API.
type fakeO2 struct {
	mu sync.Mutex
	// legacy simulates a server that silently drops tags and pending_period_sec.
	legacy      bool
	failFolders bool
	// refuseAlertList answers the alert list with 403.
	refuseAlertList bool
	folderCreates   int
	streams         []string
	alerts          map[string]map[string]interface{}
	nextID          int
	calls           []string
}

func newFakeO2() *fakeO2 {
	return &fakeO2{streams: []string{"zo_node_up"}, alerts: map[string]map[string]interface{}{}}
}

func (f *fakeO2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	body, _ := io.ReadAll(r.Body)
	path := r.URL.Path
	switch {
	case path == "/api/default/streams":
		list := []map[string]string{}
		for _, s := range f.streams {
			list = append(list, map[string]string{"name": s, "stream_type": "metrics"})
		}
		writeJSON(w, map[string]interface{}{"list": list})
	case path == "/api/v2/default/alerts" && r.Method == http.MethodGet && f.refuseAlertList:
		http.Error(w, `{"message":"denied"}`, http.StatusForbidden)
	case path == "/api/v2/default/alerts" && r.Method == http.MethodGet:
		f.list(w, r)
	case path == "/api/v2/default/alerts" && r.Method == http.MethodPost:
		f.nextID++
		id := fmt.Sprintf("id%03d", f.nextID)
		a := map[string]interface{}{}
		_ = json.Unmarshal(body, &a)
		a["alert_id"] = id
		a["folder_id"] = r.URL.Query().Get("folder")
		a["owner"] = testUser
		if f.legacy {
			delete(a, "tags")
			delete(a, "pending_period_sec")
		}
		f.alerts[id] = a
		writeJSON(w, map[string]string{"id": id})
	case path == "/api/v2/default/folders/alerts" && r.Method == http.MethodGet:
		if f.failFolders {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]interface{}{"list": []interface{}{}})
	case path == "/api/v2/default/folders/alerts":
		f.folderCreates++
		writeJSON(w, map[string]string{"folderId": "f1", "name": "Team"})
	case path == "/api/v2/default/alerts/move":
		var req struct {
			AlertIDs []string `json:"alert_ids"`
			Dst      string   `json:"dst_folder_id"`
		}
		_ = json.Unmarshal(body, &req)
		for _, id := range req.AlertIDs {
			f.alerts[id]["folder_id"] = req.Dst
		}
		writeJSON(w, map[string]string{})
	case strings.HasPrefix(path, "/api/v2/default/alerts/"):
		id := strings.TrimPrefix(path, "/api/v2/default/alerts/")
		prev, ok := f.alerts[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodDelete {
			delete(f.alerts, id)
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, prev)
			return
		}
		a := map[string]interface{}{}
		_ = json.Unmarshal(body, &a)
		a["alert_id"], a["folder_id"], a["owner"] = id, prev["folder_id"], prev["owner"]
		f.alerts[id] = a
		writeJSON(w, map[string]string{})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeO2) list(w http.ResponseWriter, r *http.Request) {
	var want []string
	if q := r.URL.Query().Get("tags"); q != "" {
		want = strings.Split(q, ",")
	}
	out := []map[string]interface{}{}
	for _, a := range f.alerts {
		if hasTags(a, want) {
			out = append(out, a)
		}
	}
	writeJSON(w, map[string]interface{}{"list": out})
}

func (f *fakeO2) add(a map[string]interface{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("id%03d", f.nextID)
	a["alert_id"] = id
	f.alerts[id] = a
}

func (f *fakeO2) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, method+" /api/v2/default/alerts") {
			n++
		}
	}
	return n
}

func hasTags(a map[string]interface{}, want []string) bool {
	raw, _ := a["tags"].([]interface{})
	have := map[string]bool{}
	for _, t := range raw {
		have[fmt.Sprint(t)] = true
	}
	for _, t := range want {
		if !have[t] {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type harness struct {
	t       *testing.T
	o2      *fakeO2
	srv     *httptest.Server
	k8s     client.Client
	r       *PrometheusRuleBindingReconciler
	binding types.NamespacedName
}

func newHarness(t *testing.T, rules ...*unstructured.Unstructured) *harness {
	t.Helper()
	o2 := newFakeO2()
	srv := httptest.NewServer(o2)
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = o2operator.AddToScheme(scheme)
	scheme.AddKnownTypeWithName(PrometheusRuleGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(PrometheusRuleGVK.GroupVersion().WithKind("PrometheusRuleList"), &unstructured.UnstructuredList{})

	config := &o2operator.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "observability"},
		Spec: o2operator.OpenObserveConfigSpec{
			Endpoint:             srv.URL,
			Organization:         "default",
			CredentialsSecretRef: o2operator.SecretReference{Name: "creds"},
		},
		Status: o2operator.OpenObserveConfigStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "ok"}}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "observability"},
		Data:       map[string][]byte{"username": []byte(testUser), "password": []byte("pw")},
	}
	binding := &o2operator.PrometheusRuleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "platform", Namespace: "observability"},
		Spec: o2operator.PrometheusRuleBindingSpec{
			ConfigRef:    o2operator.ConfigReference{Name: "o2"},
			RuleSelector: metav1.LabelSelector{MatchLabels: map[string]string{"openobserve.io/sync": "true"}},
			Destinations: []string{"hook"},
		},
	}
	objs := []client.Object{config, secret, binding}
	for _, r := range rules {
		objs = append(objs, r)
	}
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&o2operator.PrometheusRuleBinding{}, &o2operator.OpenObserveConfig{}).Build()

	disc := &discoveryfake.FakeDiscovery{Fake: &clienttesting.Fake{}}
	disc.Resources = []*metav1.APIResourceList{{
		GroupVersion: PrometheusRuleGVK.GroupVersion().String(),
		APIResources: []metav1.APIResource{{Name: "prometheusrules", Kind: "PrometheusRule", Namespaced: true}},
	}}

	r := &PrometheusRuleBindingReconciler{
		Client:    k8s,
		APIReader: k8s,
		Scheme:    scheme,
		Recorder:  record.NewFakeRecorder(1000),
		Discovery: disc,
		ClusterID: "test",
	}
	return &harness{t: t, o2: o2, srv: srv, k8s: k8s, r: r, binding: types.NamespacedName{Namespace: "observability", Name: "platform"}}
}

func (h *harness) reconcile() *o2operator.PrometheusRuleBinding {
	h.t.Helper()
	if _, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding}); err != nil {
		h.t.Fatalf("reconcile: %v", err)
	}
	b := &o2operator.PrometheusRuleBinding{}
	if err := h.k8s.Get(context.Background(), h.binding, b); err != nil {
		h.t.Fatalf("get binding: %v", err)
	}
	return b
}

func (h *harness) alerts() []map[string]interface{} {
	h.o2.mu.Lock()
	defer h.o2.mu.Unlock()
	out := []map[string]interface{}{}
	for _, a := range h.o2.alerts {
		out = append(out, a)
	}
	return out
}

func promRule(name string, labels map[string]string, rules ...map[string]interface{}) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(PrometheusRuleGVK)
	u.SetName(name)
	u.SetNamespace("observability")
	u.SetLabels(labels)
	rs := make([]interface{}, 0, len(rules))
	for _, r := range rules {
		rs = append(rs, r)
	}
	u.Object["spec"] = map[string]interface{}{"groups": []interface{}{map[string]interface{}{"name": "g", "interval": "1m", "rules": rs}}}
	return u
}

var syncLabels = map[string]string{"openobserve.io/sync": "true"}

func nodeDown() map[string]interface{} {
	return map[string]interface{}{"alert": "NodeDown", "expr": "min by (host_name) (zo_node_up) < 1", "for": "2m"}
}

func TestBindingCreatesThenIsIdempotent(t *testing.T) {
	rule := promRule("r", syncLabels, nodeDown())
	h := newHarness(t, rule)
	b := h.reconcile()
	if got := h.alerts(); len(got) != 1 || got[0]["name"] != "NodeDown" || got[0]["stream_name"] != "zo_node_up" {
		t.Fatalf("alerts after first sync: %v", got)
	}
	if b.Status.ManagedAlerts != 1 || b.Status.AlertingRules != 1 {
		t.Errorf("status %+v", b.Status)
	}
	puts, posts := h.o2.count("PUT"), h.o2.count("POST")
	h.reconcile()
	if h.o2.count("PUT") != puts || h.o2.count("POST") != posts {
		t.Errorf("an unchanged rule must cause no writes")
	}

	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(PrometheusRuleGVK)
	if err := h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, stored); err != nil {
		t.Fatal(err)
	}
	if stored.GetResourceVersion() != rule.GetResourceVersion() && rule.GetResourceVersion() != "" {
		t.Errorf("the PrometheusRule must never be written")
	}
	if len(stored.GetFinalizers()) != 0 || len(stored.GetAnnotations()) != 0 {
		t.Errorf("the PrometheusRule must not gain finalizers or annotations: %v %v", stored.GetFinalizers(), stored.GetAnnotations())
	}
}

func TestBindingUpdatesPreservingEnabled(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	for _, a := range h.alerts() {
		a["enabled"] = false
	}
	rule := &unstructured.Unstructured{}
	rule.SetGroupVersionKind(PrometheusRuleGVK)
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, rule)
	changed := nodeDown()
	changed["for"] = "5m"
	rule.Object["spec"] = promRule("r", syncLabels, changed).Object["spec"]
	if err := h.k8s.Update(context.Background(), rule); err != nil {
		t.Fatal(err)
	}
	h.reconcile()
	a := h.alerts()[0]
	if a["pending_period_sec"] != float64(300) {
		t.Errorf("update not applied: %v", a["pending_period_sec"])
	}
	if a["enabled"] != false {
		t.Errorf("a human pause must survive an update")
	}
}

func TestBindingPrunesRemovedRuleOnly(t *testing.T) {
	keep := nodeDown()
	gone := map[string]interface{}{"alert": "Gone", "expr": "up == 0"}
	h := newHarness(t, promRule("r", syncLabels, keep, gone))
	h.reconcile()
	if len(h.alerts()) != 2 {
		t.Fatalf("want 2 alerts, got %d", len(h.alerts()))
	}
	rule := &unstructured.Unstructured{}
	rule.SetGroupVersionKind(PrometheusRuleGVK)
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, rule)
	bad := nodeDown()
	bad["for"] = "not-a-duration"
	rule.Object["spec"] = promRule("r", syncLabels, bad).Object["spec"]
	_ = h.k8s.Update(context.Background(), rule)
	b := h.reconcile()

	names := map[string]bool{}
	for _, a := range h.alerts() {
		names[fmt.Sprint(a["name"])] = true
	}
	if !names["NodeDown"] || names["Gone"] {
		t.Errorf("a failing rule must keep its alert and a removed rule must lose it: %v", names)
	}
	if b.Status.FailedRules != 1 || len(b.Status.Failures) != 1 {
		t.Errorf("failure not reported: %+v", b.Status)
	}
}

func TestBindingNeverTouchesForeignAlerts(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.o2.add(map[string]interface{}{"name": "NodeDown", "owner": "human@example.com", "folder_id": "default"})
	h.reconcile()
	clone := h.alerts()
	var ours map[string]interface{}
	for _, a := range clone {
		if a["owner"] == testUser {
			ours = a
		}
	}
	if ours == nil {
		t.Fatalf("operator alert missing")
	}
	// The server's clone keeps owner and tags and only changes the name.
	h.o2.add(map[string]interface{}{"name": "NodeDown_copy", "owner": testUser, "folder_id": "default", "tags": ours["tags"]})
	// A same-name copy is indistinguishable from a crash duplicate, so it must be reported, never deleted.
	h.o2.add(map[string]interface{}{"name": "NodeDown", "owner": testUser, "folder_id": "default", "tags": ours["tags"]})
	h.reconcile()
	if len(h.alerts()) != 4 {
		t.Fatalf("clones and duplicates must survive a sync: %d alerts", len(h.alerts()))
	}

	rule := &unstructured.Unstructured{}
	rule.SetGroupVersionKind(PrometheusRuleGVK)
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, rule)
	rule.Object["spec"] = promRule("r", syncLabels, map[string]interface{}{"alert": "Other", "expr": "up == 0"}).Object["spec"]
	_ = h.k8s.Update(context.Background(), rule)
	h.reconcile()

	left := map[string]int{}
	for _, a := range h.alerts() {
		left[fmt.Sprint(a["name"])]++
	}
	if left["NodeDown_copy"] != 1 || left["Other"] != 1 || left["NodeDown"] != 3 {
		t.Errorf("a renamed clone and both same-name copies must survive their rule's removal: %v", left)
	}
}

func TestBindingDeletionWaitsForUnreadyConfig(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	config := &o2operator.OpenObserveConfig{}
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "o2"}, config)
	config.Status.Conditions[0].Status = metav1.ConditionFalse
	if err := h.k8s.Status().Update(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	b := &o2operator.PrometheusRuleBinding{}
	_ = h.k8s.Get(context.Background(), h.binding, b)
	_ = h.k8s.Delete(context.Background(), b)
	if res, _ := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding}); res.RequeueAfter != deleteTemporaryRetry {
		t.Errorf("deletion must retry while the Config is not ready: %+v", res)
	}
	if len(h.alerts()) != 1 {
		t.Errorf("alerts must stay until they can be cleaned up")
	}
	if err := h.k8s.Get(context.Background(), h.binding, b); err != nil || len(b.Finalizers) == 0 {
		t.Errorf("the finalizer must stay: %v", err)
	}
}

func TestFolderLookupFailureDoesNotCreateFolders(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	b := &o2operator.PrometheusRuleBinding{}
	_ = h.k8s.Get(context.Background(), h.binding, b)
	b.Spec.Folder = "Team"
	_ = h.k8s.Update(context.Background(), b)
	h.o2.failFolders = true
	if got := h.reconcile(); got.Status.Conditions[0].Reason != "RulesUnavailable" {
		t.Errorf("a failed folder lookup must fail the sync: %+v", got.Status.Conditions)
	}
	if h.o2.count("POST") != 0 || len(h.alerts()) != 0 || h.o2.folderCreates != 0 {
		t.Errorf("nothing may be created after a failed folder lookup")
	}
}

func TestBindingKeepsAlertsWhenSelectorMatchesNothing(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	rule := &unstructured.Unstructured{}
	rule.SetGroupVersionKind(PrometheusRuleGVK)
	_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "r"}, rule)
	rule.SetLabels(nil)
	_ = h.k8s.Update(context.Background(), rule)
	h.reconcile()
	if len(h.alerts()) != 1 {
		t.Errorf("a selector matching nothing must not prune")
	}
}

func TestBindingDeletionRemovesItsAlerts(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.o2.add(map[string]interface{}{"name": "Human", "owner": "human@example.com", "folder_id": "default"})
	h.reconcile()
	ours := h.alerts()
	for _, a := range ours {
		if a["owner"] == testUser {
			h.o2.add(map[string]interface{}{"name": "NodeDown_copy", "owner": testUser, "folder_id": "default", "tags": a["tags"]})
		}
	}
	b := &o2operator.PrometheusRuleBinding{}
	_ = h.k8s.Get(context.Background(), h.binding, b)
	if err := h.k8s.Delete(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if _, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding}); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, a := range h.alerts() {
		names[fmt.Sprint(a["name"])] = true
	}
	if len(names) != 2 || !names["Human"] || !names["NodeDown_copy"] {
		t.Errorf("deleting the binding must remove only its own alerts, never a tagged clone: %v", names)
	}
}

func TestBindingRefusesServerThatDropsFields(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown(), map[string]interface{}{"alert": "Second", "expr": "up == 0"}))
	h.o2.legacy = true
	b := h.reconcile()
	if len(h.alerts()) != 0 || b.Status.Conditions[0].Reason != "ServerUnsupported" {
		t.Errorf("a server dropping tags must be refused and its test alert removed: %v %+v", h.alerts(), b.Status.Conditions)
	}
	posts := h.o2.count("POST")
	h.reconcile()
	if len(h.alerts()) != 0 || h.o2.count("POST") != posts {
		t.Errorf("a refused server must not be probed again on every reconcile")
	}
}

func TestBindingReportsMissingCRD(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.r.Discovery.(*discoveryfake.FakeDiscovery).Resources = nil
	b := h.reconcile()
	if len(h.alerts()) != 0 || b.Status.Conditions[0].Reason != "PrometheusRuleCRDMissing" {
		t.Errorf("missing CRD must be reported without changes: %+v", b.Status.Conditions)
	}
}

func TestBindingMovesFolder(t *testing.T) {
	h := newHarness(t, promRule("r", syncLabels, nodeDown()))
	h.reconcile()
	for _, a := range h.alerts() {
		a["folder_id"] = "elsewhere"
	}
	h.reconcile()
	a := h.alerts()
	if len(a) != 1 || a[0]["folder_id"] != "default" || h.o2.count("DELETE") != 0 {
		t.Errorf("a misplaced alert must be moved, not recreated: %v", a)
	}
}

func TestBindingIDIsTagSafe(t *testing.T) {
	r := &PrometheusRuleBindingReconciler{ClusterID: "Prod Cluster"}
	b := &o2operator.PrometheusRuleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "b"}}
	id := r.bindingID(b)
	if id != "prod_cluster/ns/b" || promrule.NormalizeTag(promrule.TagBindingPrefix+id) != promrule.TagBindingPrefix+id {
		t.Errorf("binding id %q must already be in stored tag form", id)
	}
}
