package webhook

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// newConfigValidator returns a validator whose cluster holds the given secret data as "creds"
func newConfigValidator(t *testing.T, data map[string]string) *ConfigValidator {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, StringData: data, Data: map[string][]byte{}}
	for k, val := range data {
		secret.Data[k] = []byte(val)
	}
	return &ConfigValidator{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()}
}

func newTestConfig(endpoint, key string) *v1.OpenObserveConfig {
	return &v1.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{
			Endpoint:             endpoint,
			Organization:         "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds", Key: key},
		},
	}
}

// newBuildServer serves /config with buildType and accepts any credentials
func newBuildServer(t *testing.T, buildType string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"build_type":%q}`, buildType)
	})
	mux.HandleFunc("/api/organizations", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"identifier":"default"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestConfigWebhookSecretKeys(t *testing.T) {
	endpoint := newBuildServer(t, "cloud")
	userAccount := map[string]string{"username": "u@example.com", "password": "p"}
	serviceAccount := map[string]string{"username": "sa@example.com", "token": "t"}

	cases := []struct {
		name    string
		key     string
		data    map[string]string
		wantErr string
	}{
		{"empty key is a user account", "", userAccount, ""},
		{"key password is a user account", "password", userAccount, ""},
		{"key token is a service account", "token", serviceAccount, ""},
		{"service account needs a username", "token", map[string]string{"token": "t"}, "must contain 'username'"},
		{"user account needs a password", "", map[string]string{"username": "u@example.com"}, "does not contain 'password'"},
		{"service account token cannot be empty", "token", map[string]string{"username": "sa@example.com", "token": ""}, "key token is empty"},
		{"user account password cannot be empty", "", map[string]string{"username": "u@example.com", "password": ""}, "key password is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := newConfigValidator(t, tc.data).performValidation(context.Background(), newTestConfig(endpoint, tc.key))
			got := strings.Join(errs, "; ")
			if tc.wantErr == "" && len(errs) != 0 {
				t.Fatalf("expected no errors, got %v", errs)
			}
			if tc.wantErr != "" && !strings.Contains(got, tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, errs)
			}
		})
	}
}

func TestConfigWebhookRefusesCredentialsInTheEndpoint(t *testing.T) {
	// The endpoint is shown in status, conditions and logs, so credentials belong only in the Secret.
	endpoint := strings.Replace(newBuildServer(t, "enterprise"), "://", "://user:s3cret@", 1)
	errs := newConfigValidator(t, map[string]string{"username": "u@example.com", "password": "p"}).
		performValidation(context.Background(), newTestConfig(endpoint, ""))
	got := strings.Join(errs, "; ")
	if !strings.Contains(got, "user name or password") || strings.Contains(got, "s3cret") {
		t.Fatalf("an endpoint with credentials is refused without printing them: %v", errs)
	}
}

func TestConfigWebhookAcceptsEveryBuildType(t *testing.T) {
	creds := map[string]string{"username": "u@example.com", "password": "p"}
	for _, buildType := range []string{"enterprise", "cloud", "opensource"} {
		t.Run(buildType, func(t *testing.T) {
			errs := newConfigValidator(t, creds).performValidation(context.Background(), newTestConfig(newBuildServer(t, buildType), ""))
			if len(errs) != 0 {
				t.Fatalf("build_type %q must be accepted, got %v", buildType, errs)
			}
		})
	}
}

func TestConfigWebhookUnreachableIsWarningWithinTimeout(t *testing.T) {
	// An endpoint that never answers must not block the Config, and must give up well
	// before the API server's 10s webhook timeout
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(15 * time.Second):
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	start := time.Now()
	errs := newConfigValidator(t, map[string]string{"username": "u@example.com", "password": "p"}).
		performValidation(context.Background(), newTestConfig(srv.URL, ""))
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("validation took %v, too close to the 10s webhook timeout", elapsed)
	}
	if len(errs) != 0 {
		t.Fatalf("an unreachable endpoint should be a warning, got %v", errs)
	}
}

func TestConfigWebhookSendsNothingToEndpoint(t *testing.T) {
	// Admission must not send the Secret's credentials to an endpoint the Config author chose.
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		fmt.Fprint(w, `{"data":[{"identifier":"default"}]}`)
	}))
	t.Cleanup(srv.Close)

	v := newConfigValidator(t, map[string]string{"username": "sa@example.com", "token": "tok"})
	if errs := v.performValidation(context.Background(), newTestConfig(srv.URL, "token")); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("the Config webhook contacted the endpoint %d times", n)
	}
}

func TestConfigWebhookSlowAfterConfigStaysWithinTimeout(t *testing.T) {
	// Worst case: /config answers (so the build check passes) and every later request hangs
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"build_type":"cloud"}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-time.After(15 * time.Second):
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { close(release); srv.Close() })

	start := time.Now()
	errs := newConfigValidator(t, map[string]string{"username": "u@example.com", "password": "p"}).
		performValidation(context.Background(), newTestConfig(srv.URL, ""))
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("validation took %v, too close to the 10s webhook timeout", elapsed)
	}
	if len(errs) != 0 {
		t.Fatalf("a slow endpoint should be a warning, got %v", errs)
	}
}
