package openobserve

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newBuildTypeServer serves /config with the given build_type and a "default" org
func newBuildTypeServer(t *testing.T, buildType string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"build_type":%q,"commit_hash":"abc","sso_enabled":true}`, buildType)
	})
	mux.HandleFunc("/api/organizations", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"identifier":"default","name":"default"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestClientsShareOneLimiterPerEndpoint(t *testing.T) {
	a := NewClient("https://shared.example.com/", "u", "p", "", true)
	b := NewClient("https://shared.example.com", "v", "", "tok", false)
	other := NewClient("https://other.example.com", "u", "p", "", true)
	if a.RateLimiter != b.RateLimiter {
		t.Fatal("clients for the same endpoint must share one rate limiter")
	}
	if a.RateLimiter == other.RateLimiter {
		t.Fatal("clients for different endpoints must not share a rate limiter")
	}
}

func TestValidateConnectionAcceptsEveryBuildType(t *testing.T) {
	for _, buildType := range []string{"enterprise", "cloud", "opensource", ""} {
		t.Run(buildType, func(t *testing.T) {
			srv := newBuildTypeServer(t, buildType)
			c := NewClient(srv.URL, "user@example.com", "", "token", true)
			if err := c.ValidateConnection("default"); err != nil {
				t.Fatalf("expected no error for build_type %q, got %v", buildType, err)
			}
		})
	}
}

func TestValidateConnectionRejectsAResponseThatIsNotAnOrganizationList(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"html sign-in page", `<html><body>Sign in</body></html>`, false},
		{"object without data", `{"status":"ok"}`, false},
		{"data is not a list", `{"data":"x"}`, false},
		{"empty organization list", `{"data":[]}`, true},
		{"organization list", `{"data":[{"identifier":"default","name":"default"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			err := NewClient(srv.URL, "user@example.com", "pass", "", true).ValidateConnection("default")
			if (err == nil) != tc.ok {
				t.Fatalf("ValidateConnection on %s: err = %v, want ok=%v", tc.body, err, tc.ok)
			}
		})
	}
}

func TestValidateConnectionConfigUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	err := NewClient(srv.URL, "user@example.com", "pass", "", true).ValidateConnection("default")
	if err == nil {
		t.Fatal("expected error when the server fails every request")
	}
}
