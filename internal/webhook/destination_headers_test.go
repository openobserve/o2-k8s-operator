package webhook

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func secretHeader(name string) v1.HeaderFromSecret {
	return v1.HeaderFromSecret{Name: name, ValueFrom: v1.SecretKeyRef{Name: "creds", Key: "token"}}
}

func validateOffline(dest *v1.OpenObserveDestination) string {
	return strings.Join((&DestinationValidator{}).performComprehensiveValidation(context.Background(), dest, nil, "default", ""), "\n")
}

func TestDestinationHeadersFromAdmission(t *testing.T) {
	pipeline := func(typeName string, headers map[string]string, from ...v1.HeaderFromSecret) *v1.OpenObserveDestination {
		return &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"},
			Spec: v1.OpenObserveDestinationSpec{Name: "d", Type: "http", DestinationTypeName: typeName, URL: "https://x.example.com",
				Method: "post", OutputFormat: "json", Headers: headers, HeadersFrom: from, Metadata: map[string]string{"ddsource": "o2", "ddtags": "a:b"}}}
	}
	for typeName, header := range map[string]string{"openobserve": "Authorization", "dynatrace": "Authorization", "datadog": "DD-API-KEY", "newrelic": "Api-Key"} {
		if errs := validateOffline(pipeline(typeName, nil, secretHeader(header))); errs != "" {
			t.Fatalf("%s takes its required %s from headersFrom: %s", typeName, header, errs)
		}
		if errs := validateOffline(pipeline(typeName, nil)); !strings.Contains(errs, header) {
			t.Fatalf("%s without %s is still refused: %s", typeName, header, errs)
		}
		// R08 (round 2): an unrelated reference does not stand in for the required header.
		if errs := validateOffline(pipeline(typeName, nil, secretHeader("X-Region"))); !strings.Contains(errs, header) {
			t.Fatalf("%s with only X-Region from a Secret is still refused for %s: %s", typeName, header, errs)
		}
	}
	splunk := pipeline("splunk", nil, secretHeader("authorization"))
	splunk.Spec.OutputFormat = "nestedevent"
	if errs := validateOffline(splunk); errs != "" {
		t.Fatalf("splunk's Authorization may come from headersFrom in any case: %s", errs)
	}
	// R08 (round 3): the required header may follow an unrelated one, in any letter case.
	splunk.Spec.HeadersFrom = []v1.HeaderFromSecret{secretHeader("X-Region"), secretHeader("AUTHORIZATION")}
	if errs := validateOffline(splunk); errs != "" {
		t.Fatalf("splunk's Authorization may come second: %s", errs)
	}
	for typeName, header := range map[string]string{"openobserve": "authorization", "datadog": "dd-api-key", "newrelic": "API-KEY"} {
		if errs := validateOffline(pipeline(typeName, nil, secretHeader("X-Region"), secretHeader(header))); errs != "" {
			t.Fatalf("%s takes %s second: %s", typeName, header, errs)
		}
	}
	splunk.Spec.HeadersFrom = []v1.HeaderFromSecret{secretHeader("X-Region")}
	if errs := validateOffline(splunk); !strings.Contains(errs, "Splunk destination requires Authorization header") {
		t.Fatalf("splunk with only X-Region from a Secret is refused: %s", errs)
	}

	email := &v1.OpenObserveDestination{Spec: v1.OpenObserveDestinationSpec{Name: "e", Type: "email", Emails: []string{"a@example.com"},
		Template: "t", HeadersFrom: []v1.HeaderFromSecret{secretHeader("X-Key")}}}
	if errs := validateOffline(email); !strings.Contains(errs, "only for http") {
		t.Fatalf("headersFrom on an email destination is refused: %s", errs)
	}
	sns := &v1.OpenObserveDestination{Spec: v1.OpenObserveDestinationSpec{Name: "s", Type: "sns", ActionID: "a", AWSRegion: "us-east-1",
		SNSTopicArn: "arn:aws:sns:us-east-1:123456789012:t", Template: "t", HeadersFrom: []v1.HeaderFromSecret{secretHeader("X-Key")}}}
	if errs := validateOffline(sns); !strings.Contains(errs, "only for http") {
		t.Fatalf("headersFrom on an SNS destination is refused: %s", errs)
	}
	for name, dest := range map[string]*v1.OpenObserveDestination{
		"listed twice":       pipeline("custom", nil, secretHeader("X-Key"), secretHeader("X-KEY")),
		"in headers as well": pipeline("custom", map[string]string{"x-key": "v"}, secretHeader("X-Key")),
		"not a token":        pipeline("custom", nil, secretHeader("X Key")),
	} {
		if errs := validateOffline(dest); errs == "" || !strings.Contains(errs, "headersFrom[") {
			t.Fatalf("%s is refused: %s", name, errs)
		}
	}
}

func TestDestinationHeadersFromAdmissionDropsServerReplies(t *testing.T) {
	// Round 5: for a destination with headersFrom, admission tells no reply text in its denial or its logs.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"HOSTILE-REPLY stored X-Api-Key tok-0001-abc"}`)
	}))
	defer srv.Close()
	o2 := openobserve.NewClient(srv.URL, "u", "p", "", true)
	run := func(from []v1.HeaderFromSecret) string {
		var lines []string
		ctx := log.IntoContext(context.Background(), funcr.New(func(p, a string) { lines = append(lines, p+" "+a) }, funcr.Options{Verbosity: 10}))
		dest := &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}, Spec: v1.OpenObserveDestinationSpec{
			Name: "d", Type: "http", URL: "https://x.example.com", Template: "t", HeadersFrom: from}}
		errs := (&DestinationValidator{}).performComprehensiveValidation(ctx, dest, o2, "default", "default")
		return strings.Join(append(errs, lines...), "\n")
	}
	if out := run([]v1.HeaderFromSecret{secretHeader("X-Api-Key")}); strings.Contains(out, "HOSTILE") || strings.Contains(out, "tok-0001-abc") ||
		!strings.Contains(out, "status 500") {
		t.Fatalf("the reply is dropped: %s", out)
	}
	if out := run(nil); !strings.Contains(out, "HOSTILE") {
		t.Fatalf("a destination without headersFrom is as on main: %s", out)
	}
}

func TestDestinationHeadersFromAdmissionKeepsLocalConfigErrors(t *testing.T) {
	// R05, F23 (round 6): building the client sends no request, so its error, such as a missing credentials Secret, is kept.
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: "https://o2.example.com", Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	dest := &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}, Spec: v1.OpenObserveDestinationSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "d", Type: "http", URL: "https://x.example.com", Template: "t",
		HeadersFrom: []v1.HeaderFromSecret{secretHeader("X-Api-Key")}}}
	resp := handleDestination(t, newFakeClient(config), identityRequest(t, admissionv1.Create, dest, nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "creds") {
		t.Fatalf("the missing credentials Secret is named: %+v", resp.Result)
	}
}
