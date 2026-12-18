package webhook

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

func TestAlertWebhookRefusesUngrantedConfigRef(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	config := newTestConfig("https://o2.example.com", "")
	v := &AlertValidator{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(config).Build()}
	alert := &v1.OpenObserveAlert{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "team"},
		Spec:       v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: "o2", Namespace: "ns"}},
	}
	if _, err := v.resolveConfig(context.Background(), alert); !configref.IsNotPermitted(err) {
		t.Fatalf("expected a not-permitted error, got %v", err)
	}
}

func TestConfigWebhookEndpointPolicy(t *testing.T) {
	creds := map[string]string{"username": "u@example.com", "password": "p"}
	insecure := false
	cases := []struct {
		name, endpoint, allowInsecure, allowed, wantErr string
		tlsVerify                                       *bool
	}{
		{"no allowlist refuses", "https://o2.example.com", "false", "", "O2_ALLOWED_ENDPOINTS", nil},
		{"https passes", "https://o2.example.com", "false", "https://o2.example.com", "", nil},
		{"plain http refused", "http://o2.example.com", "false", "http://o2.example.com", "plain http", nil},
		{"tlsVerify false refused", "https://o2.example.com", "false", "https://o2.example.com", "tlsVerify: false", &insecure},
		{"insecure allowed by the admin", "http://o2.example.com", "true", "http://o2.example.com", "", &insecure},
		{"outside the allowlist", "https://evil.example.com", "false", "https://o2.example.com", "O2_ALLOWED_ENDPOINTS", nil},
		{"inside the allowlist", "https://o2.example.com/api", "false", "https://o2.example.com", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(configref.EnvAllowInsecure, tc.allowInsecure)
			t.Setenv(configref.EnvAllowedEndpoints, tc.allowed)
			t.Setenv(configref.EnvAllowAny, "false")
			config := newTestConfig(tc.endpoint, "")
			config.Spec.TLSVerify = tc.tlsVerify
			got := strings.Join(newConfigValidator(t, creds).performValidation(context.Background(), config), "; ")
			if tc.wantErr == "" && got != "" {
				t.Fatalf("unexpected errors: %s", got)
			}
			if tc.wantErr != "" && !strings.Contains(got, tc.wantErr) {
				t.Fatalf("expected %q, got %q", tc.wantErr, got)
			}
		})
	}
}

func TestConfigWebhookChecksGrantsAndCABundle(t *testing.T) {
	creds := map[string]string{"username": "u@example.com", "password": "p"}
	config := newTestConfig("https://o2.example.com", "")
	config.Spec.AllowedNamespaces = []string{"team-a", "*", "Not_A_Namespace"}
	config.Spec.CABundleSecretRef = &v1.SecretKeySelector{Name: "missing-ca"}
	got := strings.Join(newConfigValidator(t, creds).performValidation(context.Background(), config), "; ")
	if !strings.Contains(got, `"Not_A_Namespace"`) || strings.Contains(got, `"team-a"`) {
		t.Fatalf("expected only the invalid namespace entry to be rejected, got %q", got)
	}
	if !strings.Contains(got, "CA bundle secret missing-ca") {
		t.Fatalf("expected the missing CA Secret to be rejected, got %q", got)
	}
}
