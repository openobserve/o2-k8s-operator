package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestEmailDestinationAdmissionWritesNothingToOpenObserve(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mu.Lock()
			writes = append(writes, r.Method+" "+r.URL.Path)
			mu.Unlock()
		}
		switch r.URL.Path {
		case "/api/organizations":
			_, _ = w.Write([]byte(`{"data":[{"identifier":"default","name":"default"}]}`))
		case "/api/default/alerts/templates/prebuilt_email":
			_, _ = w.Write([]byte(`{"name":"prebuilt_email","body":"x"}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := &DestinationValidator{Client: newFakeClient(config, secret)}
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	dest := &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "mail", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "mail", Type: "email",
			Emails: []string{"ops@example.com"}, Template: "prebuilt_email"}}
	for _, dryRun := range []bool{true, false} {
		req := identityRequest(t, admissionv1.Create, dest, nil)
		req.DryRun = &dryRun
		resp := v.Handle(context.Background(), req)
		mu.Lock()
		got := append([]string(nil), writes...)
		mu.Unlock()
		if len(got) != 0 || !resp.Allowed {
			t.Fatalf("dryRun=%v: admission declares sideEffects None, want allowed with no writes: sent %v, allowed=%v %v", dryRun, got, resp.Allowed, resp.Result)
		}
	}
}
