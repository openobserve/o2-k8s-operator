package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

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
