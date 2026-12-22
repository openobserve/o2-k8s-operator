package openobserve

import (
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestSameCredentialOrigin(t *testing.T) {
	cases := []struct {
		file, server string
		want         bool
	}{
		{"https://u:" + SecretPlaceholder + "@h.example.com/a?x=1", "https://u:pw@h.example.com/b", true},
		{"https://H.Example.com:443/a", "https://h.example.com/a", true},
		{"http://h.example.com:80", "http://h.example.com", true},
		{"https://" + SecretPlaceholder + "@h.example.com", "https://tok@h.example.com", true},
		{"https://[::1]:8443/a", "https://[::1]:8443/b", true},
		{"https://${env:HOST}/a", "https://${env:HOST}/b", true},
		{"db.example.com:22", "DB.example.com:22", true},
		{"https://h.attacker.test", "https://h.example.com", false},
		{"https://h.example.com:8443", "https://h.example.com", false},
		{"http://h.example.com", "https://h.example.com", false},
		{"https://other:" + SecretPlaceholder + "@h.example.com", "https://u:pw@h.example.com", false},
		{"https://h.example.com", "https://u:pw@h.example.com", false},
		{"https://[::1]:9443", "https://[::1]:8443", false},
		{"db.example.com:2222", "db.example.com:22", false},
		{"https://h.example.com", "h.example.com", false},
	}
	for _, c := range cases {
		if got := SameCredentialOrigin(c.file, c.server); got != c.want {
			t.Errorf("SameCredentialOrigin(%q, %q) = %v, want %v", c.file, c.server, got, c.want)
		}
	}
	file, _ := parseFleetURL("https://u:" + SecretPlaceholder + "@h.attacker.test/a")
	server, _ := parseFleetURL("https://u:pw@h.example.com/a")
	if file.restore(server) || !IsSecretPlaceholder(file.String()) {
		t.Fatalf("a URL on another host must keep its placeholder: %s", file.String())
	}
}

func TestSameCredentialOriginKeepsReferencesExact(t *testing.T) {
	cases := []struct {
		file, server string
		want         bool
	}{
		{"https://${env:HOST}/a", "https://${env:host}/a", false},
		{"https://api.${env:REGION}.example.com", "https://API.${env:REGION}.Example.com", true},
		{"https://api.${env:REGION}.example.com", "https://api.${env:region}.example.com", false},
		{"https://h.example.com:${env:PORT}", "https://H.example.com:${env:PORT}", true},
		{"https://h.example.com:${env:PORT}", "https://h.example.com:${env:port}", false},
		{"https://h.example.com:${env:PORT}", "https://h.example.com", false},
		{"https://${env:HOST}:${env:PORT}/x", "https://${env:HOST}:${env:PORT}/y", true},
		{"https://${env:H:-Default.example.com}", "https://${env:H:-default.example.com}", false},
		{"https://${file:/run/a}/x", "https://${file:/run/b}/x", false},
		{"https://${env:USER}:" + SecretPlaceholder + "@h.example.com", "https://${env:user}:pw@h.example.com", false},
		{"${env:SCHEME}://H.example.com/a", "${env:SCHEME}://h.example.com/b", true},
		{"${env:SCHEME}://h.example.com", "${env:scheme}://h.example.com", false},
		{"${HOST}:4317", "${host}:4317", false},
		{"$HOST:4317", "$host:4317", false},
		{"${HOST}:4317", "${HOST}:4317 ", true},
		{"Kafka.${env:ZONE}.example.com:9092", "kafka.${env:ZONE}.EXAMPLE.com:9092", true},
		{"kafka.${env:ZONE}.example.com:9092", "kafka.${env:zone}.example.com:9092", false},
	}
	for _, c := range cases {
		if got := SameCredentialOrigin(c.file, c.server); got != c.want {
			t.Errorf("SameCredentialOrigin(%q, %q) = %v, want %v", c.file, c.server, got, c.want)
		}
	}
	pw := strings.Repeat("P", 10)
	server := "exporters:\n  otlphttp:\n    endpoint: https://u:" + pw + "@api.${env:REGION}.example.com:${env:PORT}/v1\n" +
		"  otlp:\n    endpoint: ${env:SCHEME}://u:" + pw + "@grpc.example.com\n"
	out, n, err := FleetConfigYAMLRedact(server)
	if err != nil || n != 2 || strings.Contains(out, pw) {
		t.Fatalf("a URL whose scheme or port is a reference still has its password withheld: %d %v\n%s", n, err, out)
	}
	if back, err := FleetConfigYAMLRestore(strings.Replace(out, "api.${env:REGION}.example.com", "API.${env:REGION}.Example.com", 1), server); err != nil ||
		strings.Count(back, pw) != 2 {
		t.Fatalf("literal host parts ignore case: %v\n%s", err, back)
	}
	user, _, err := FleetConfigYAMLRedact("endpoint: https://${env:USER}:" + pw + "@h.example.com\n")
	if err != nil || !strings.Contains(user, "https://${env:USER}:"+SecretPlaceholder+"@h.example.com") {
		t.Fatalf("a user name given by reference keeps its colon, and only the password is withheld: %v\n%s", err, user)
	}
	for name, edit := range map[string][2]string{
		"host reference":   {"${env:REGION}", "${env:region}"},
		"port reference":   {"${env:PORT}", "${env:port}"},
		"scheme reference": {"${env:SCHEME}", "${env:scheme}"},
	} {
		back, err := FleetConfigYAMLRestore(strings.Replace(out, edit[0], edit[1], 1), server)
		if err == nil || !strings.Contains(err.Error(), "differ") || strings.Contains(back+err.Error(), pw) {
			t.Fatalf("%s: another variable can resolve to another endpoint, so nothing is restored: %v\n%s", name, err, back)
		}
	}
}

func TestKeepDestinationSecretsRefusesAnotherEndpoint(t *testing.T) {
	pw, tok, hdr, meta := strings.Repeat("P", 10), strings.Repeat("T", 10), strings.Repeat("H", 10), strings.Repeat("M", 10)
	server := func() o2operator.OpenObserveDestinationSpec {
		return o2operator.OpenObserveDestinationSpec{Name: "hook", Type: "http", URL: "https://ops:" + pw + "@hooks.example.com:8443/in?token=" + tok + "&team=a",
			Headers: map[string]string{"Authorization": "Bearer " + hdr, "Content-Type": "application/json"}, Metadata: map[string]string{"api_key": meta}}
	}
	exported := func() o2operator.OpenObserveDestinationSpec {
		s := server()
		s.Headers = map[string]string{"Authorization": "Bearer " + hdr, "Content-Type": "application/json"}
		s.Metadata = map[string]string{"api_key": meta}
		_, notes, _ := DestinationSpecFromServer(map[string]interface{}{"name": s.Name, "type": s.Type, "url": s.URL,
			"headers": map[string]interface{}{"Authorization": s.Headers["Authorization"]}, "metadata": map[string]interface{}{"api_key": meta}}, false)
		RedactDestinationSecrets(&s, notes)
		return s
	}
	moved := map[string]func(*o2operator.OpenObserveDestinationSpec){
		"hostname": func(s *o2operator.OpenObserveDestinationSpec) {
			s.URL = strings.Replace(s.URL, "hooks.example.com", "hooks.attacker.test", 1)
		},
		"port": func(s *o2operator.OpenObserveDestinationSpec) { s.URL = strings.Replace(s.URL, ":8443", ":9443", 1) },
		"scheme": func(s *o2operator.OpenObserveDestinationSpec) {
			s.URL = strings.Replace(s.URL, "https://", "http://", 1)
		},
		"user name": func(s *o2operator.OpenObserveDestinationSpec) { s.URL = strings.Replace(s.URL, "ops:", "eve:", 1) },
		"header only": func(s *o2operator.OpenObserveDestinationSpec) {
			s.URL = "https://hooks.attacker.test:8443/in"
		},
		"sns topic": func(s *o2operator.OpenObserveDestinationSpec) {
			s.SNSTopicArn = "arn:aws:sns:us-east-1:000000000000:other"
		},
	}
	for name, edit := range moved {
		spec := exported()
		edit(&spec)
		err := KeepDestinationSecrets(&spec, server())
		got := spec.URL + spec.Headers["Authorization"] + spec.Metadata["api_key"]
		if err == nil || !strings.Contains(err.Error(), "spec.headers.Authorization") || !strings.Contains(err.Error(), "differs from the server's endpoint") {
			t.Fatalf("%s change: the server's credentials must not be kept: %v", name, err)
		}
		for _, secret := range []string{pw, tok, hdr, meta} {
			if strings.Contains(got+err.Error(), secret) {
				t.Fatalf("%s change copied a credential into %s", name, got)
			}
		}
	}
	spec := exported()
	if err := KeepDestinationSecrets(&spec, server()); err != nil || spec.URL != server().URL || spec.Headers["Authorization"] != "Bearer "+hdr || spec.Metadata["api_key"] != meta {
		t.Fatalf("an unedited export keeps the server's values exactly: %v %+v", err, spec)
	}
	spec = exported()
	spec.URL = strings.Replace(spec.URL, "/in?", "/v2?", 1)
	spec.URL = strings.Replace(spec.URL, "hooks.example.com:8443", "HOOKS.example.com:8443", 1)
	if err := KeepDestinationSecrets(&spec, server()); err != nil || !strings.Contains(spec.URL, "ops:"+pw+"@HOOKS.example.com:8443/v2?") ||
		!strings.Contains(spec.URL, "token="+tok) || !strings.Contains(spec.URL, "team=a") {
		t.Fatalf("another path on the same origin keeps the edit and fills the credentials: %v %s", err, spec.URL)
	}
	slack := o2operator.OpenObserveDestinationSpec{URL: "https://hooks.slack.com/services/" + strings.Repeat("S", 12)}
	file := o2operator.OpenObserveDestinationSpec{URL: "https://hooks.slack.com/" + SecretPlaceholder}
	if err := KeepDestinationSecrets(&file, slack); err != nil || file.URL != slack.URL {
		t.Fatalf("a webhook path secret is restored on the same host: %v %s", err, file.URL)
	}
	file = o2operator.OpenObserveDestinationSpec{URL: "https://h.example.com", Headers: map[string]string{"X-Key": SecretPlaceholder}}
	if err := KeepDestinationSecrets(&file, o2operator.OpenObserveDestinationSpec{URL: "https://h.example.com"}); err == nil ||
		!strings.Contains(err.Error(), "spec.headers.X-Key") || !strings.Contains(err.Error(), "no value to keep") {
		t.Fatalf("a header the server does not have must be refused, not blanked: %v", err)
	}
}

func TestDestinationURLInsideWhitespaceIsRedacted(t *testing.T) {
	pw, tok := strings.Repeat("P", 10), strings.Repeat("T", 10)
	for _, space := range [][2]string{{"", "\n"}, {"  ", " "}} {
		lead, trail := space[0], space[1]
		raw := lead + "https://ops:" + pw + "@hooks.example.com/in?token=" + tok + trail
		spec, notes, err := DestinationSpecFromServer(map[string]interface{}{"name": "hook", "type": "http", "url": raw}, false)
		if err != nil {
			t.Fatal(err)
		}
		RedactDestinationSecrets(&spec, notes)
		if strings.Contains(spec.URL, pw) || strings.Contains(spec.URL, tok) || !IsSecretPlaceholder(spec.URL) {
			t.Fatalf("a URL inside whitespace must lose its credentials on export: %q", spec.URL)
		}
		if !strings.HasPrefix(spec.URL, lead+"https://ops:") || !strings.HasSuffix(spec.URL, trail) {
			t.Fatalf("the surrounding whitespace is kept: %q", spec.URL)
		}
		server := o2operator.OpenObserveDestinationSpec{Name: "hook", Type: "http", URL: raw}
		edited := spec
		edited.URL = strings.Replace(edited.URL, "/in?", "/v2?", 1)
		if err := KeepDestinationSecrets(&edited, server); err != nil || !strings.Contains(edited.URL, "ops:"+pw+"@hooks.example.com/v2?token="+tok) {
			t.Fatalf("an edited path on the same origin is filled: %v %q", err, edited.URL)
		}
		if err := KeepDestinationSecrets(&spec, server); err != nil || spec.URL != raw {
			t.Fatalf("an unedited export keeps the server's URL exactly: %v %q", err, spec.URL)
		}
	}
}

func TestCanonicalEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://O2.example":            "https://o2.example",
		"https://o2.example/":           "https://o2.example",
		"https://o2.example:443":        "https://o2.example",
		"HTTPS://o2.example:443/":       "https://o2.example",
		"http://o2.example:80/base/":    "http://o2.example/base",
		"https://o2.example:5080":       "https://o2.example:5080",
		"http://o2.example:443":         "http://o2.example:443",
		"https://[::1]:443":             "https://[::1]",
		"https://[::1]:5080/":           "https://[::1]:5080",
		" https://o2.example/base/api/": "https://o2.example/base/api",
		"https://user:pass@o2.example/": "https://o2.example",
		"https://user@O2.example:5080":  "https://o2.example:5080",
		"user:pass@o2.example/base":     "o2.example/base",
		"https://u:p@[::1/":             "https://[::1",
	}
	for in, want := range cases {
		if got := CanonicalEndpoint(in); got != want {
			t.Errorf("CanonicalEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}
