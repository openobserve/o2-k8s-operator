package webhook

import (
	"context"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func splunkDestination(format string) *v1.OpenObserveDestination {
	return &v1.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "splunk", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "splunk", Org: "default",
			Type: "http", DestinationTypeName: "splunk", URL: "https://splunk.example.com:8088/services/collector/event",
			Method: "post", Headers: map[string]string{"Authorization": "Splunk t"}, OutputFormat: format},
	}
}

func handleDestination(t *testing.T, c client.Client, req admission.Request) admission.Response {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := &DestinationValidator{Client: c}
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	return v.Handle(context.Background(), req)
}

func TestDestinationUpdateOfOnlyOutputFormatIsValidated(t *testing.T) {
	c := inUseFixture(t)
	old := splunkDestination("nestedevent")
	if resp := handleDestination(t, c, identityRequest(t, admissionv1.Update, splunkDestination("json"), old)); resp.Allowed {
		t.Fatal("a Splunk destination changed to outputFormat json must be denied")
	}
	if resp := handleDestination(t, c, identityRequest(t, admissionv1.Update, splunkDestination("nestedevent"), old)); !resp.Allowed {
		t.Fatalf("an unchanged spec must be admitted, got %v", resp.Result)
	}
}

func TestDestinationDeleteSeesRecoveryAndWarningReferences(t *testing.T) {
	dest := &v1.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "dest",
			Type: "http", URL: "https://example.com", Template: "tmpl"},
	}
	refs := []string{"dest"}
	for name, set := range map[string]func(*v1.OpenObserveAlertSpec){
		"recovery": func(s *v1.OpenObserveAlertSpec) { s.RecoveryDestinations = &refs },
		"warning":  func(s *v1.OpenObserveAlertSpec) { s.WarningDestinations = &refs },
	} {
		alert := &v1.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
			Spec: v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Destinations: []string{"primary"}}}
		set(&alert.Spec)
		v := &DestinationValidator{Client: inUseFixture(t, alert)}
		if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
			t.Fatalf("destination used as a %s destination by a live alert must not be deletable", name)
		}
	}
}

func TestDestinationDeleteIgnoresAlertsOnAnotherServer(t *testing.T) {
	dest := &v1.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "dest",
			Type: "http", URL: "https://example.com", Template: "tmpl"},
	}
	other := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: "https://other.example.com", Organization: "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	alert := func(config string) *v1.OpenObserveAlert {
		return &v1.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
			Spec: v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: config}, Destinations: []string{"dest"}}}
	}
	v := &DestinationValidator{Client: inUseFixture(t, other, alert("other"))}
	if resp := v.validateDeletion(context.Background(), dest); !resp.Allowed {
		t.Fatalf("an alert on another OpenObserve server must not block deletion, got %v", resp.Result)
	}
	v = &DestinationValidator{Client: inUseFixture(t, other, alert("o2"))}
	if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
		t.Fatal("an alert on the same server and org must block deletion")
	}
}

func TestSameServer(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"https://o2.example.com", "https://O2.example.com/", true},
		{"https://o2.example.com:443", "https://o2.example.com", true},
		{"http://o2:5080", "http://o2:5080/", true},
		{"https://a.example.com", "https://b.example.com", false},
		{"http://o2:5080", "http://o2:5081", false},
		{"https://o2.example.com/a", "https://o2.example.com/b", false},
	} {
		if got := sameServer(tc.a, tc.b); got != tc.want {
			t.Fatalf("sameServer(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
