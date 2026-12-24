package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func splunkDestination(format string) *v1.OpenObserveDestination {
	return &v1.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "splunk", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "splunk", Org: "default",
			Type: "http", DestinationTypeName: "splunk", URL: "https://splunk.example.com:8088/services/collector/event",
			Method: "post", Headers: map[string]string{"Authorization": "Splunk t"}, OutputFormat: format},
		Status: v1.OpenObserveDestinationStatus{ObservedGeneration: 1},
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
		Status: v1.OpenObserveDestinationStatus{ObservedGeneration: 1},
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
		Status: v1.OpenObserveDestinationStatus{ObservedGeneration: 1},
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

func TestDestinationDeleteRefusedWhilePipelineUsesIt(t *testing.T) {
	dest := splunkDestination("nestedevent")
	pipeline := func(destination string, meta metav1.ObjectMeta) *v1.OpenObservePipeline {
		raw := []byte(`{}`)
		if destination != "" {
			raw = []byte(`{"destination_name":"` + destination + `"}`)
		}
		return &v1.OpenObservePipeline{ObjectMeta: meta, Spec: v1.OpenObservePipelineSpec{ConfigRef: v1.ConfigReference{Name: "o2"},
			Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out", Config: &runtime.RawExtension{Raw: raw}}}}}
	}
	live := metav1.ObjectMeta{Name: "p", Namespace: "tenant"}
	for _, tc := range []struct {
		name     string
		p        *v1.OpenObservePipeline
		server   string
		org      string
		recorded bool
		want     bool
	}{
		{"recorded on its server and org", pipeline("splunk", live), "", "default", true, false},
		{"another destination", pipeline("other", live), "", "default", true, true},
		{"recorded on another server", pipeline("splunk", live), "https://other.example.com", "default", true, true},
		{"recorded in another org", pipeline("splunk", live), "", "team", true, true},
		{"being deleted", pipeline("splunk", deletingMeta("p", "openobserve.ai/pipeline-finalizer")), "", "default", true, true},
		{"never written", pipeline("splunk", live), "", "", false, true},
	} {
		c := inUseFixture(t, tc.p)
		if tc.recorded {
			recordPipeline(t, c, tc.p, tc.server, tc.org)
		}
		v := &DestinationValidator{Client: c}
		resp := v.validateDeletion(context.Background(), dest)
		if resp.Allowed != tc.want {
			t.Fatalf("%s: allowed = %v, want %v (%v)", tc.name, resp.Allowed, tc.want, resp.Result)
		}
		if !resp.Allowed {
			msg := resp.Result.Message
			if !strings.Contains(msg, "1 pipeline(s)") || strings.Contains(msg, "tenant") || strings.Contains(msg, "'p'") {
				t.Fatalf("%s: the refusal gives the count only, never the Pipeline or its namespace: %s", tc.name, msg)
			}
		}
	}
	unnamed := &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "o", Namespace: "ns"},
		Spec: v1.OpenObserveDestinationSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "openobserve", Org: "default",
			Type: "http", DestinationTypeName: "openobserve", URL: "https://o2.example.com/api/default/s/_json"},
		Status: v1.OpenObserveDestinationStatus{ObservedGeneration: 1}}
	p := pipeline("", live)
	c := inUseFixture(t, p)
	recordPipeline(t, c, p, "", "default")
	if resp := (&DestinationValidator{Client: c}).validateDeletion(context.Background(), unnamed); resp.Allowed {
		t.Fatal("a remote_stream node without destination_name sends to openobserve, so that destination must not be deletable")
	}
}

func TestDestinationDeleteIgnoresPipelinesWhoseConfigCannotBeRead(t *testing.T) {
	// #41: a Pipeline in another namespace whose Config is missing has written nothing here, so it cannot block the delete.
	p := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "tenant"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "missing"}, Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}}}
	v := &DestinationValidator{Client: inUseFixture(t, p)}
	if resp := v.validateDeletion(context.Background(), splunkDestination("nestedevent")); !resp.Allowed {
		t.Fatalf("an unwritten Pipeline with an unreadable Config must not refuse the delete: %v", resp.Result)
	}
}

// recordPipeline stores p's status as last written to org on server, or on the Config o2's server when server is empty.
func recordPipeline(t *testing.T, c client.Client, p *v1.OpenObservePipeline, server, org string) {
	t.Helper()
	if server == "" {
		cfg := &v1.OpenObserveConfig{}
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "o2"}, cfg); err != nil {
			t.Fatal(err)
		}
		server = cfg.Spec.Endpoint
	}
	stored := &v1.OpenObservePipeline{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(p), stored); err != nil {
		t.Fatal(err)
	}
	stored.Status = v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: org, Endpoint: server}
	if err := c.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
}

func TestDestinationDeleteChecksPipelinesWhateverTheSpecsCategory(t *testing.T) {
	user := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}}}
	// The synced pipeline destination was edited into an alert destination, and that edit is not written yet.
	dest := splunkDestination("nestedevent")
	dest.Spec.DestinationTypeName, dest.Spec.OutputFormat, dest.Spec.Template = "", nil, "tmpl"
	c := inUseFixture(t, user)
	recordPipeline(t, c, user, "", "default")
	v := &DestinationValidator{Client: c}
	if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
		t.Fatal("the server still has the pipeline destination a live Pipeline uses, so the delete must be refused")
	}
}

func TestDestinationDeleteChecksUsersWhenTheLookupFails(t *testing.T) {
	user := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}}}
	// A lookup that fails says nothing about the destination, so its users are still checked.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":503,"message":"busy"}`, http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	user.Status = v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default", Endpoint: srv.URL}
	v := &DestinationValidator{Client: newFakeClient(config, secret, user)}
	if resp := v.validateDeletion(context.Background(), splunkDestination("nestedevent")); resp.Allowed {
		t.Fatal("a failed lookup must not admit the delete of a destination a live Pipeline uses")
	}
}

func TestDestinationDeleteChecksUsersAfterABare404(t *testing.T) {
	// DP-24: a proxy or a missing route answers the destination lookup with a bare 404, which proves nothing.
	user := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			_, _ = w.Write([]byte(`{"data":[{"identifier":"default","name":"default"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	user.Status = v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default", Endpoint: srv.URL}
	v := &DestinationValidator{Client: newFakeClient(config, secret, user)}
	if resp := v.validateDeletion(context.Background(), splunkDestination("nestedevent")); resp.Allowed {
		t.Fatal("a bare 404 must not admit the delete of a destination a live Pipeline uses")
	}
}

func TestDestinationDeleteChecksWhereAUserWasLastWritten(t *testing.T) {
	url, _ := orgServer(t, `{"data":[{"identifier":"default","name":"default"},{"identifier":"other_id","name":"Other"}]}`)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	config := func(name, org string) *v1.OpenObserveConfig {
		return &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"},
			Spec: v1.OpenObserveConfigSpec{Endpoint: url, Organization: org, CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	}
	// The user was written to default on this server; its Config now names Other, and it has not synced there yet.
	pipeline := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "moved"}, Name: "p1", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}},
		Status: v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default", Endpoint: url}}
	alert := &v1.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"},
		Spec:   v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: "moved"}, Destinations: []string{"splunk"}},
		Status: v1.OpenObserveAlertStatus{OpenObserveID: "A1", Organization: "default", Endpoint: url}}
	for name, user := range map[string]client.Object{"pipeline": pipeline, "alert": alert} {
		dest := splunkDestination("nestedevent")
		dest.Status = v1.OpenObserveDestinationStatus{ObservedGeneration: 1, Organization: "default", Endpoint: url}
		v := &DestinationValidator{Client: newFakeClient(config("o2", "default"), config("moved", "Other"), secret, user)}
		if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
			t.Fatalf("%s: its object in default still uses splunk until it syncs to Other, so the delete must be refused", name)
		}
	}
	// A user with no remote object yet holds nothing in default.
	pipeline.Status = v1.OpenObservePipelineStatus{}
	dest := splunkDestination("nestedevent")
	dest.Status = v1.OpenObserveDestinationStatus{ObservedGeneration: 1, Organization: "default", Endpoint: url}
	v := &DestinationValidator{Client: newFakeClient(config("o2", "default"), config("moved", "Other"), secret, pipeline)}
	if resp := v.validateDeletion(context.Background(), dest); !resp.Allowed {
		t.Fatalf("a pipeline never written and now meant for Other does not hold the destination: %v", resp.Result)
	}
}

func TestDestinationDeleteComparesResolvedOrganizations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			_, _ = w.Write([]byte(`{"data":[{"identifier":"team_a_id","name":"Team A"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"splunk","type":"http","url":"https://example.com"}`))
	}))
	t.Cleanup(srv.Close)
	config := func(org string) *v1.OpenObserveConfig {
		return &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
			Spec: v1.OpenObserveConfigSpec{Endpoint: srv.URL, Organization: org, CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	pipeline := func(org string) *v1.OpenObservePipeline {
		return &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
			ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "p", Org: org, Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
				Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}},
			Status: v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "team_a_id", Endpoint: srv.URL}}
	}
	alert := func(org string) *v1.OpenObserveAlert {
		return &v1.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
			Spec: v1.OpenObserveAlertSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Org: org, Destinations: []string{"splunk"}}}
	}
	for _, tc := range []struct {
		name, configOrg, destOrg string
		user                     client.Object
		alertDestination         bool
	}{
		{"pipeline by identifier, destination by name", "default", "Team A", pipeline("team_a_id"), false},
		{"pipeline by name, destination by identifier", "default", "team_a_id", pipeline("Team A"), false},
		{"pipeline from the Config's organization", "Team A", "team_a_id", pipeline(""), false},
		{"alert by identifier, destination by name", "default", "Team A", alert("team_a_id"), true},
	} {
		dest := splunkDestination("nestedevent")
		dest.Spec.Org = tc.destOrg
		if tc.alertDestination {
			dest.Spec.DestinationTypeName, dest.Spec.OutputFormat, dest.Spec.Template = "", nil, "tmpl"
		}
		v := &DestinationValidator{Client: newFakeClient(config(tc.configOrg), secret, tc.user)}
		if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
			t.Fatalf("%s: both resolve to team_a_id on the same server, so the delete must be refused", tc.name)
		}
	}
}

// orgServer is a fake OpenObserve with the organizations orgs that records the path of every request but the organization list.
func orgServer(t *testing.T, orgs string) (string, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			_, _ = w.Write([]byte(orgs))
			return
		}
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte(`{"name":"splunk","type":"http","url":"https://example.com"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &paths
}

func TestDestinationDeleteChecksWhereTheFinalizerDeletes(t *testing.T) {
	url, paths := orgServer(t, `{"data":[{"identifier":"default","name":"default"},{"identifier":"new_id","name":"new"}]}`)
	config := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: url, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	p := &v1.OpenObservePipeline{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: v1.OpenObservePipelineSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "p", Nodes: []v1.PipelineNode{{ID: "out", Type: "remote_stream", Name: "out",
			Config: &runtime.RawExtension{Raw: []byte(`{"destination_name":"splunk"}`)}}}},
		Status: v1.OpenObservePipelineStatus{OpenObservePipelineID: "P1", Organization: "default", Endpoint: url}}
	// Written to default, then moved to new before that write succeeded: the finalizer still deletes from default.
	dest := splunkDestination("nestedevent")
	dest.Spec.Org = "new"
	dest.Status = v1.OpenObserveDestinationStatus{ObservedGeneration: 1, Organization: "default", Endpoint: url}
	v := &DestinationValidator{Client: newFakeClient(config, secret, p)}
	if resp := v.validateDeletion(context.Background(), dest); resp.Allowed {
		t.Fatalf("a Pipeline in default uses the destination the finalizer deletes from default; checked %v", *paths)
	}
	// The spec's org new resolves to new_id, so the denial above can only come from the recorded org default.
	for _, path := range *paths {
		if strings.HasPrefix(path, "/api/new_id/") {
			t.Fatalf("nothing is read from the org the destination was not written to, got %v", *paths)
		}
	}
	// Nothing is deleted from a server the destination was not written to, or for a destination never written.
	for name, status := range map[string]v1.OpenObserveDestinationStatus{
		"another server": {ObservedGeneration: 1, Organization: "default", Endpoint: "https://other.example.com"},
		"never synced":   {},
	} {
		dest.Status = status
		if resp := v.validateDeletion(context.Background(), dest); !resp.Allowed {
			t.Fatalf("%s: the finalizer deletes nothing, so nothing can be in use: %v", name, resp.Result)
		}
	}
}

func TestDestinationDeleteResolvesAUsersOrganizationByNameFirst(t *testing.T) {
	url, _ := orgServer(t, `{"data":[{"identifier":"team_a_id","name":"Team A"},{"identifier":"team_b_id","name":"team_a_id"}]}`)
	o2 := openobserve.NewClient(url, "u", "p", "", true)
	if same, err := sameOrg(context.Background(), o2, "team_a_id", "team_a_id"); err != nil || same {
		t.Fatalf("org team_a_id is the name of team_b_id, which the controller resolves it to: same = %v, %v", same, err)
	}
	if same, err := sameOrg(context.Background(), o2, "team_a_id", "Team A"); err != nil || !same {
		t.Fatalf("Team A is team_a_id: same = %v, %v", same, err)
	}
	if same, err := sameOrg(context.Background(), o2, "default", "default"); err != nil || !same {
		t.Fatalf("default is default: same = %v, %v", same, err)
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
