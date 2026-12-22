package configref

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func fakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func secret(ns, name string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func config(ns, endpoint string, allowed ...string) *v1.OpenObserveConfig {
	return &v1.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: ns},
		Spec: v1.OpenObserveConfigSpec{
			Endpoint: endpoint, Organization: "default",
			CredentialsSecretRef: v1.SecretReference{Name: "creds"},
			AllowedNamespaces:    allowed,
		},
	}
}

func TestPolicyCheck(t *testing.T) {
	strict := Policy{AllowAny: true}
	insecure := Policy{AllowAny: true, AllowInsecure: true}
	listed := Policy{AllowedEndpoints: []string{"https://o2.example.com", "https://gw.example.com:8443/o2"}}
	cases := []struct {
		name      string
		policy    Policy
		endpoint  string
		tlsVerify bool
		ok        bool
	}{
		{"https is fine", strict, "https://o2.example.com", true, true},
		{"plain http refused", strict, "http://o2.example.com", true, false},
		{"tlsVerify false refused", strict, "https://o2.example.com", false, false},
		{"insecure allowed by the admin", insecure, "http://o2.example.com", false, true},
		{"not a URL", strict, "o2.example.com", true, false},
		{"no allowlist refuses everything", Policy{}, "https://o2.example.com", true, false},
		{"listed host", listed, "https://o2.example.com/api", true, true},
		{"listed host with its default port", listed, "https://o2.example.com:443", true, true},
		{"listed host, other port", listed, "https://o2.example.com:8443", true, false},
		{"other scheme", Policy{AllowInsecure: true, AllowedEndpoints: listed.AllowedEndpoints}, "http://o2.example.com", true, false},
		{"unlisted host", listed, "https://evil.example.com", true, false},
		{"userinfo trick", listed, "https://o2.example.com@evil.example.com", true, false},
		{"user name and password", strict, "https://user:s3cret@o2.example.com", true, false},
		{"user name only", strict, "https://user@o2.example.com", true, false},
		{"suffix trick", listed, "https://o2.example.com.evil.example.com", true, false},
		{"path prefix", listed, "https://gw.example.com:8443/o2/api", true, true},
		{"path prefix not on a segment", listed, "https://gw.example.com:8443/o2evil", true, false},
		{"path outside the prefix", listed, "https://gw.example.com:8443/other", true, false},
	}
	for _, tc := range cases {
		err := tc.policy.Check(tc.endpoint, tc.tlsVerify)
		if (err == nil) != tc.ok {
			t.Errorf("%s: Check(%q, %v) = %v, want ok=%v", tc.name, tc.endpoint, tc.tlsVerify, err, tc.ok)
		}
		if err != nil && !errors.Is(err, ErrEndpointRefused) {
			t.Errorf("%s: error must wrap ErrEndpointRefused: %v", tc.name, err)
		}
	}
}

func TestPolicyCheckNeverPrintsCredentials(t *testing.T) {
	// A refused endpoint is shown in conditions and logs, so a user name or password in it must never be printed.
	for _, tc := range []struct {
		policy   Policy
		endpoint string
	}{
		{Policy{AllowAny: true}, "https://user:s3cret@o2.example.com"},
		{Policy{AllowAny: true}, "http://user:s3cret@o2.example.com"},
		{Policy{AllowedEndpoints: []string{"https://other.example.com"}}, "https://user:s3cret@o2.example.com"},
		{Policy{AllowAny: true}, "ftp://user:s3cret@o2.example.com"},
	} {
		err := tc.policy.Check(tc.endpoint, true)
		if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "user:") {
			t.Errorf("Check(%q) = %v; want a refusal without the credentials", tc.endpoint, err)
		}
	}
}

func TestPolicyFromEnv(t *testing.T) {
	t.Setenv(EnvAllowedEndpoints, " https://a.example.com , ,https://b.example.com")
	t.Setenv(EnvAllowInsecure, "TRUE")
	t.Setenv(EnvAllowAny, "true")
	p := PolicyFromEnv()
	if !p.AllowInsecure || !p.AllowAny || strings.Join(p.AllowedEndpoints, "|") != "https://a.example.com|https://b.example.com" {
		t.Fatalf("PolicyFromEnv = %+v", p)
	}
	t.Setenv(EnvAllowInsecure, "")
	t.Setenv(EnvAllowAny, "")
	t.Setenv(EnvAllowedEndpoints, "")
	p = PolicyFromEnv()
	if p.AllowInsecure || p.AllowAny {
		t.Fatal("insecure and unrestricted endpoints must be off by default")
	}
	err := p.Check("https://o2.example.com", true)
	if !errors.Is(err, ErrEndpointRefused) || !strings.Contains(err.Error(), "openobserve-operator-config") || !strings.Contains(err.Error(), "config.allowedEndpoints") {
		t.Fatalf("an unset allowlist must refuse and tell the admin what to set, got %v", err)
	}
}

func TestGetEnforcesNamespaceGrant(t *testing.T) {
	ctx := context.Background()
	c := fakeClient(t, config("ops", "https://o2.example.com", "team-b"))
	ref := v1.ConfigReference{Name: "o2", Namespace: "ops"}

	if _, err := Get(ctx, c, ref, "ops"); err != nil {
		t.Fatalf("same namespace must be allowed: %v", err)
	}
	if _, err := Get(ctx, c, ref, "team-b"); err != nil {
		t.Fatalf("a granted namespace must be allowed: %v", err)
	}
	_, err := Get(ctx, c, ref, "team-a")
	if !IsNotPermitted(err) || !strings.Contains(err.Error(), "allowedNamespaces") {
		t.Fatalf("an ungranted namespace must be refused, got %v", err)
	}

	open := fakeClient(t, config("ops", "https://o2.example.com", "*"))
	if _, err := Get(ctx, open, ref, "anything"); err != nil {
		t.Fatalf(`"*" must allow every namespace: %v`, err)
	}
}

func TestReadCredentialsUsesConfigNamespace(t *testing.T) {
	cfg := config("ops", "https://o2.example.com")
	c := fakeClient(t, secret("team", "creds", map[string]string{"username": "x", "password": "stolen"}))
	if _, err := ReadCredentials(context.Background(), c, cfg); err == nil {
		t.Fatal("a Secret outside the Config's namespace must never be read")
	}
	c = fakeClient(t, secret("ops", "creds", map[string]string{"username": "u", "password": "p"}))
	creds, err := ReadCredentials(context.Background(), c, cfg)
	if err != nil || creds.Username != "u" || creds.Password != "p" {
		t.Fatalf("ReadCredentials = %+v, %v", creds, err)
	}
}

func TestReadCredentialsRefusesAnExportPlaceholder(t *testing.T) {
	cfg := config("ops", "https://o2.example.com")
	for _, tc := range []struct {
		name, keys string
		data       map[string]string
		token      bool
	}{
		{"password", "key password", map[string]string{"username": "u", "password": openobserve.SecretPlaceholder}, false},
		{"username and password", "keys username, password", map[string]string{"username": openobserve.SecretPlaceholder, "password": "x" + openobserve.SecretPlaceholder}, false},
		{"token", "key token", map[string]string{"username": "sa@example.com", "token": openobserve.SecretPlaceholder}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Spec.CredentialsSecretRef.Key = map[bool]string{true: "token"}[tc.token]
			_, err := ReadCredentials(context.Background(), fakeClient(t, secret("ops", "creds", tc.data)), cfg)
			if !IsUnresolvedCredentials(err) || !strings.Contains(err.Error(), "credentialsSecretRef: Secret creds, "+tc.keys+" still holds") ||
				strings.Contains(err.Error(), "sa@example.com") {
				t.Fatalf("ReadCredentials error = %v", err)
			}
		})
	}
}

func TestReadCredentialsRefusesEmptyValues(t *testing.T) {
	cfg := config("ops", "https://o2.example.com")
	for _, tc := range []struct {
		name, keys string
		data       map[string]string
		token      bool
	}{
		{"empty token", "key token is", map[string]string{"username": "sa@example.com", "token": ""}, true},
		{"empty username with a token", "key username is", map[string]string{"username": "", "token": "t"}, true},
		{"empty password", "key password is", map[string]string{"username": "u", "password": ""}, false},
		{"empty username and password", "keys username, password are", map[string]string{"username": "", "password": ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Spec.CredentialsSecretRef.Key = map[bool]string{true: "token"}[tc.token]
			_, err := ReadCredentials(context.Background(), fakeClient(t, secret("ops", "creds", tc.data)), cfg)
			if !IsEmptyCredentials(err) || !strings.Contains(err.Error(), "credentialsSecretRef: Secret creds, "+tc.keys+" empty") ||
				strings.Contains(err.Error(), "sa@example.com") {
				t.Fatalf("ReadCredentials error = %v", err)
			}
		})
	}
}

func TestNewClientRefusedEndpointNeverReadsSecret(t *testing.T) {
	t.Setenv(EnvAllowInsecure, "false")
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	t.Cleanup(srv.Close)

	// No Secret exists: a refused endpoint must fail on policy before the Secret is even looked up.
	_, err := NewClient(context.Background(), fakeClient(t), config("ops", srv.URL))
	if !errors.Is(err, ErrEndpointRefused) {
		t.Fatalf("expected the policy refusal, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("refused endpoint was contacted %d times", calls)
	}
}

func TestNewClientTrustsCABundle(t *testing.T) {
	t.Setenv(EnvAllowInsecure, "false")
	t.Setenv(EnvAllowAny, "true")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"build_type":"opensource"}`)
	}))
	t.Cleanup(srv.Close)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	cfg := config("ops", srv.URL)
	creds := secret("ops", "creds", map[string]string{"username": "u", "password": "p"})
	ctx := context.Background()

	withoutCA, err := NewClient(ctx, fakeClient(t, cfg, creds), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withoutCA.GetConfigInfoForOrg(ctx, "default"); err == nil {
		t.Fatal("a private CA must not be trusted without caBundleSecretRef")
	}

	cfg.Spec.CABundleSecretRef = &v1.SecretKeySelector{Name: "ca"}
	withCA, err := NewClient(ctx, fakeClient(t, cfg, creds, secret("ops", "ca", map[string]string{"ca.crt": string(caPEM)})), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := withCA.GetConfigInfoForOrg(ctx, "default"); err != nil {
		t.Fatalf("the CA bundle must be trusted: %v", err)
	}

	cfg.Spec.CABundleSecretRef = &v1.SecretKeySelector{Name: "ca", Key: "missing"}
	_, err = NewClient(ctx, fakeClient(t, cfg, creds, secret("ops", "ca", map[string]string{"ca.crt": string(caPEM)})), cfg)
	if err == nil || !strings.Contains(err.Error(), `no key "missing"`) {
		t.Fatalf("expected a missing CA key error, got %v", err)
	}
}
