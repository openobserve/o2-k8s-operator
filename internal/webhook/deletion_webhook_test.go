package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func newFakeClient(objs ...client.Object) client.Client {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func newAlertRef(name, ns, refName, refNS string) *v1.OpenObserveAlert {
	return &v1.OpenObserveAlert{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: refName, Namespace: refNS}},
	}
}

func TestConfigDeleteDependencies(t *testing.T) {
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "a"}}

	cases := []struct {
		name    string
		alert   *v1.OpenObserveAlert
		blocked bool
	}{
		{"same namespace, implicit ref", newAlertRef("x", "a", "o2", ""), true},
		{"other namespace, explicit ref", newAlertRef("x", "b", "o2", "a"), true},
		{"other namespace, implicit ref points at its own namespace", newAlertRef("x", "b", "o2", ""), false},
		{"different config name", newAlertRef("x", "a", "other", ""), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := &ConfigValidator{Client: newFakeClient(tc.alert)}
			errs := v.checkDependencies(context.Background(), config)
			if blocked := len(errs) > 0; blocked != tc.blocked {
				t.Fatalf("blocked = %v, want %v; errs = %v", blocked, tc.blocked, errs)
			}
		})
	}

	t.Run("dependent already being deleted does not block", func(t *testing.T) {
		now := metav1.Now()
		alert := newAlertRef("x", "a", "o2", "")
		alert.DeletionTimestamp = &now
		alert.Finalizers = []string{"openobserve.ai/alert-finalizer"}
		v := &ConfigValidator{Client: newFakeClient(alert)}
		if errs := v.checkDependencies(context.Background(), config); len(errs) != 0 {
			t.Fatalf("expected no blocking dependents, got %v", errs)
		}
	})
}

func TestFunctionDeleteWhenOpenObserveRejectsCredentials(t *testing.T) {
	// OpenObserve answers every call with 401 (for example the Config has bad credentials)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Unauthorized Access", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds"}},
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	v := &FunctionValidator{Client: newFakeClient(config, secret)}
	fn := func(syncedID string) *v1.OpenObserveFunction {
		return &v1.OpenObserveFunction{
			ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns"},
			Spec:       v1.OpenObserveFunctionSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "fn", Function: "."},
			Status:     v1.OpenObserveFunctionStatus{OpenObserveFunctionID: syncedID},
		}
	}

	if err := v.validateDeletion(context.Background(), fn("")); err != nil {
		t.Fatalf("never-synced function should be deletable, got %v", err)
	}
	if err := v.validateDeletion(context.Background(), fn("fn")); err == nil {
		t.Fatal("synced function whose state cannot be verified should still be protected")
	}
}

// inUseFixture returns a cluster with a Config pointing at a fake OpenObserve in which the
// destination "dest" exists, plus the given objects
func inUseFixture(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"dest","type":"http","url":"https://example.com"}`))
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds"}},
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	return newFakeClient(append(objs, config, secret)...)
}

func deletingMeta(name, finalizer string) metav1.ObjectMeta {
	now := metav1.Now()
	return metav1.ObjectMeta{Name: name, Namespace: "ns", DeletionTimestamp: &now, Finalizers: []string{finalizer}}
}

func TestDestinationDeleteIgnoresAlertsBeingDeleted(t *testing.T) {
	dest := &v1.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "dest",
			Type: "http", URL: "https://example.com", Template: "tmpl"},
		Status: v1.OpenObserveDestinationStatus{ObservedGeneration: 1},
	}
	alert := func(meta metav1.ObjectMeta) *v1.OpenObserveAlert {
		return &v1.OpenObserveAlert{ObjectMeta: meta,
			Spec: v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Destinations: []string{"dest"}}}
	}

	live := &DestinationValidator{Client: inUseFixture(t, alert(metav1.ObjectMeta{Name: "a", Namespace: "ns"}))}
	if resp := live.validateDeletion(context.Background(), dest); resp.Allowed {
		t.Fatal("destination used by a live alert should not be deletable")
	}
	deleting := &DestinationValidator{Client: inUseFixture(t, alert(deletingMeta("a", "openobserve.ai/alert-finalizer")))}
	if resp := deleting.validateDeletion(context.Background(), dest); !resp.Allowed {
		t.Fatalf("destination used only by an alert being deleted should be deletable, got %v", resp.Result)
	}
}

func TestAlertTemplateDeleteIgnoresDestinationsBeingDeleted(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	tmpl := &v1.OpenObserveAlertTemplate{
		TypeMeta:   metav1.TypeMeta{APIVersion: "openobserve.ai/v1alpha1", Kind: "AlertTemplate"},
		ObjectMeta: metav1.ObjectMeta{Name: "tmpl", Namespace: "ns"},
		Spec:       v1.OpenObserveAlertTemplateSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "tmpl"},
	}
	raw, err := json.Marshal(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: admissionv1.Delete, Name: "tmpl", Namespace: "ns", OldObject: runtime.RawExtension{Raw: raw}}}
	dest := func(meta metav1.ObjectMeta) *v1.OpenObserveDestination {
		return &v1.OpenObserveDestination{ObjectMeta: meta,
			Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "dest", Type: "http", Template: "tmpl"}}
	}

	for _, tc := range []struct {
		name    string
		meta    metav1.ObjectMeta
		allowed bool
	}{
		{"used by a live destination", metav1.ObjectMeta{Name: "d", Namespace: "ns"}, false},
		{"used only by a destination being deleted", deletingMeta("d", "openobserve.ai/destination-finalizer"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &AlertTemplateValidator{Client: newFakeClient(dest(tc.meta))}
			_ = v.InjectDecoder(admission.NewDecoder(scheme))
			if resp := v.Handle(context.Background(), req); resp.Allowed != tc.allowed {
				t.Fatalf("allowed = %v, want %v (%v)", resp.Allowed, tc.allowed, resp.Result)
			}
		})
	}
}

func TestFunctionDeleteCheckStaysWithinWebhookTimeout(t *testing.T) {
	// OpenObserve accepts the connection but never answers
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(30 * time.Second):
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	config := &v1.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds"}},
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	v := &FunctionValidator{Client: newFakeClient(config, secret)}
	fn := &v1.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns"},
		Spec:       v1.OpenObserveFunctionSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "fn", Function: "."},
		Status:     v1.OpenObserveFunctionStatus{OpenObserveFunctionID: "fn"},
	}

	start := time.Now()
	_ = v.validateDeletion(context.Background(), fn)
	if elapsed := time.Since(start); elapsed > 9*time.Second {
		t.Fatalf("deletion check took %v, past the 10s webhook timeout", elapsed)
	}
}
