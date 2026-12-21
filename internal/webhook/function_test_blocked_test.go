package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// testedFunction is a function with one test event in org default.
func testedFunction() *v1.OpenObserveFunction {
	return &v1.OpenObserveFunction{
		ObjectMeta: metav1.ObjectMeta{Name: "fn", Namespace: "ns"},
		Spec: v1.OpenObserveFunctionSpec{
			ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "fn", Function: ".a = 1\n.",
			Test: &v1.FunctionTest{Enabled: true, Events: []runtime.RawExtension{{Raw: []byte(`{"level":"info"}`)}}},
		},
	}
}

// functionTestServer answers the function test API with status and body.
func functionTestServer(t *testing.T, status int, body string) *openobserve.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/functions/test") {
			w.WriteHeader(status)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return openobserve.NewClient(srv.URL, "u", "p", "", true)
}

func TestFunctionWebhookAdmitsWithWarningWhenTestAPIIsBlocked(t *testing.T) {
	c := functionTestServer(t, http.StatusForbidden, `{"error":"Access to this endpoint is blocked"}`)
	var warnings []string
	errs := (&FunctionValidator{}).performComprehensiveValidation(context.Background(), testedFunction(), c, "default", &warnings)
	if len(errs) != 0 {
		t.Fatalf("a blocked test API must not reject the function, got %v", errs)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "does not allow function test runs") {
		t.Fatalf("want one warning that the test was not run, got %v", warnings)
	}
}

func TestFunctionWebhookStillRejectsAFailingTest(t *testing.T) {
	c := functionTestServer(t, http.StatusBadRequest, `{"message":"function error: unexpected token"}`)
	var warnings []string
	errs := (&FunctionValidator{}).performComprehensiveValidation(context.Background(), testedFunction(), c, "default", &warnings)
	if len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "FUNCTION TEST FAILED") {
		t.Fatalf("a failing test must still reject the function, got %v (warnings %v)", errs, warnings)
	}
}

func TestFunctionWebhookRunsTheTestWhenOnlyTheTestChanges(t *testing.T) {
	var testRuns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/functions/test") {
			testRuns.Add(1)
			w.WriteHeader(http.StatusBadRequest)
		}
		_, _ = w.Write([]byte(`{"message":"function error: unexpected token"}`))
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := &FunctionValidator{Client: newFakeClient(config, secret)}
	_ = v.InjectDecoder(admission.NewDecoder(scheme))

	old := testedFunction()
	old.Spec.Test.Enabled = false
	resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Update, testedFunction(), old))
	if resp.Allowed || testRuns.Load() != 1 {
		t.Fatalf("enabling a failing test must run it and deny the update, allowed=%v test runs=%d", resp.Allowed, testRuns.Load())
	}
	resp = v.Handle(context.Background(), identityRequest(t, admissionv1.Update, testedFunction(), testedFunction()))
	if !resp.Allowed || testRuns.Load() != 1 {
		t.Fatalf("an unchanged spec must be admitted without a test run, allowed=%v test runs=%d", resp.Allowed, testRuns.Load())
	}
}
