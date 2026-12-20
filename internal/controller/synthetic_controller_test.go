package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var syntheticKey = types.NamespacedName{Name: "syn1", Namespace: "ns"}

func newSynthetic(adopt bool) *o2operator.OpenObserveSynthetic {
	return &o2operator.OpenObserveSynthetic{
		ObjectMeta: metav1.ObjectMeta{Name: "syn1", Namespace: "ns", Generation: 1, Finalizers: []string{syntheticFinalizer}},
		Spec: o2operator.OpenObserveSyntheticSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "homepage", Type: "http", Target: "https://example.com/",
			Config:    &runtime.RawExtension{Raw: []byte(`{"method":"GET"}`)},
			Locations: []string{"aws-us-east-1"}, Frequency: o2operator.SyntheticFrequency{Type: "minutes", Interval: 10},
			Auth: &o2operator.SyntheticAuth{Type: "basic", SecretRef: &o2operator.SyntheticAuthSecretRef{Name: "probe"}},
			Variables: []o2operator.SyntheticVariable{
				{Name: "ENV", Value: "staging"},
				{Name: "KEY", Secure: true, ValueFrom: &o2operator.SyntheticSecretKeyRef{Name: "probe", Key: "api-key"}},
			},
			Adopt: adopt,
		},
	}
}

func probeSecret() *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("bob"), "password": []byte("pw-1"), "api-key": []byte("k-1")}}
}

func reconcileSynthetic(t *testing.T, k8s client.Client) (*o2operator.OpenObserveSynthetic, error) {
	t.Helper()
	r := &SyntheticReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: syntheticKey})
	got := &o2operator.OpenObserveSynthetic{}
	_ = k8s.Get(context.Background(), syntheticKey, got)
	return got, err
}

func TestSyntheticIsCreatedWithCredentialsFromItsSecret(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/synthetics":  answer(`{"checks":[{"id":"X","name":"other"}],"total":1}`),
		"POST /api/default/synthetics": answer(`{"id":"SYN1","name":"homepage"}`),
	}, newSynthetic(false), probeSecret())
	got, err := reconcileSynthetic(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	post := o2.find("POST", "/api/default/synthetics")
	if len(post) != 1 || post[0].Query != "folder=default" {
		t.Fatalf("create calls = %+v", post)
	}
	b := post[0].Body
	auth := b["auth"].(map[string]interface{})
	vars := b["variables"].([]interface{})
	if b["type"] != "http" || b["target"] != "https://example.com/" || b["enabled"] != false ||
		b["config"].(map[string]interface{})["method"] != "GET" || b["frequency"].(map[string]interface{})["interval"] != 10.0 ||
		b["wait_before_retry_secs"] != 5.0 || b["alert_if_fails"] != 1.0 || b["folder_id"] != "default" {
		t.Fatalf("create body = %v", b)
	}
	if auth["type"] != "basic" || auth["username"] != "bob" || auth["password"] != "pw-1" {
		t.Fatalf("auth = %v", auth)
	}
	if len(vars) != 2 || vars[1].(map[string]interface{})["value"] != "k-1" || vars[1].(map[string]interface{})["secure"] != true {
		t.Fatalf("variables = %v", vars)
	}
	if got.Status.SyntheticID != "SYN1" || meta.FindStatusCondition(got.Status.Conditions, "Ready").Status != metav1.ConditionTrue {
		t.Fatalf("status = %+v", got.Status)
	}
}

func TestSyntheticWithAMissingSecretKeyIsNotWrittenAndKeepsValuesOutOfStatus(t *testing.T) {
	s := probeSecret()
	delete(s.Data, "api-key")
	k8s, o2 := driftFixture(t, nil, newSynthetic(false), s)
	got, err := reconcileSynthetic(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	r := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if r == nil || r.Reason != "SecretError" || !strings.Contains(r.Message, `has no key "api-key"`) {
		t.Fatalf("want Ready=False SecretError naming the key, got %+v", got.Status.Conditions)
	}
	if strings.Contains(r.Message, "pw-1") || strings.Contains(r.Message, "bob") {
		t.Fatal("a Secret's values must never reach the status")
	}
	if o2.count("POST", "/api/default/synthetics") != 0 {
		t.Fatal("nothing may be written without every credential")
	}
}

func TestSyntheticWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/synthetics": answer(`{"checks":[{"id":"OLD","name":"homepage","folder_id":"default"}],"total":1}`),
	}, newSynthetic(false), probeSecret())
	got, err := reconcileSynthetic(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SyntheticExists" {
		t.Fatalf("want Ready=False SyntheticExists, got %+v", got.Status.Conditions)
	}
	if o2.count("POST", "/api/default/synthetics") != 0 || o2.count("PUT", "/api/default/synthetics/OLD") != 0 {
		t.Fatal("an existing check must not be changed without spec.adopt")
	}
}

func TestSyntheticAdoptMovesThenUpdatesInItsNewFolder(t *testing.T) {
	syn := newSynthetic(true)
	syn.Spec.FolderID = "F2"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/synthetics":           answer(`{"checks":[{"id":"OLD","name":"homepage","folder_id":"default"}],"total":1}`),
		"GET /api/default/synthetics/OLD":       answer(`{"id":"OLD","name":"homepage","folder_id":"default"}`),
		"PATCH /api/v2/default/synthetics/move": answer(`{}`),
		"PUT /api/default/synthetics/OLD":       answer(`{"id":"OLD"}`),
	}, syn, probeSecret())
	got, err := reconcileSynthetic(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	move := o2.find("PATCH", "/api/v2/default/synthetics/move")
	if len(move) != 1 || move[0].Query != "folder=default" || move[0].Body["dst_folder_id"] != "F2" {
		t.Fatalf("move calls = %+v", move)
	}
	put := o2.find("PUT", "/api/default/synthetics/OLD")
	if len(put) != 1 || put[0].Query != "folder=F2" || put[0].Body["folder_id"] != "F2" || put[0].Body["id"] != "OLD" || got.Status.SyntheticID != "OLD" {
		t.Fatalf("update calls = %+v", put)
	}
}

func TestSyntheticsSwitchedOffAreReported(t *testing.T) {
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/synthetics": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "404 page not found", http.StatusNotFound) },
	}, newSynthetic(false), probeSecret())
	got, _ := reconcileSynthetic(t, k8s)
	if r := meta.FindStatusCondition(got.Status.Conditions, "Ready"); r == nil || r.Reason != "SyntheticsDisabled" {
		t.Fatalf("want Ready=False SyntheticsDisabled, got %+v", got.Status.Conditions)
	}
}

func TestSyntheticIsDeletedWithTheResource(t *testing.T) {
	syn := newSynthetic(false)
	now := metav1.Now()
	syn.DeletionTimestamp = &now
	syn.Status = o2operator.OpenObserveSyntheticStatus{SyntheticID: "SYN1", Organization: "default", FolderID: "F1"}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"DELETE /api/default/synthetics/SYN1": answer(`{}`)}, syn)
	if _, err := reconcileSynthetic(t, k8s); err != nil {
		t.Fatal(err)
	}
	if del := o2.find("DELETE", "/api/default/synthetics/SYN1"); len(del) != 1 || del[0].Query != "folder=F1" {
		t.Fatalf("delete calls = %+v", del)
	}
}
