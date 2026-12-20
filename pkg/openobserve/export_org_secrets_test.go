package openobserve

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fleetSecretYAML is a collector config with credentials in every shape the redaction knows, built so no literal looks like a real one.
var fleetSecretYAML = strings.Join([]string{
	"extensions:",
	"  bearertokenauth:",
	"    token: " + strings.Repeat("t0k", 6),
	"  basicauth/client:",
	"    client_auth:",
	"      username: collector",
	"      password: " + strings.Repeat("pw", 6),
	"      passwordFile: ${file:/run/pw}",
	"exporters:",
	"  otlphttp:",
	"    endpoint: https://example.com",
	"    headers:",
	"      Authorization: Basic " + strings.Repeat("YWJj", 4),
	"      X-Scope-Org-Key: " + strings.Repeat("k", 12),
	"      x-tenant: acme",
	"      X-Api-Token: ${env:API_TOKEN}",
	"  datadog:",
	"    api:",
	"      key: " + strings.Repeat("d", 32),
	"      site: datadoghq.com",
	"      API_KEY_ID: " + strings.Repeat("i", 8),
	"    tls:",
	"      key_file: /etc/tls/key.pem",
	"processors:",
	"  attributes:",
	"    actions:",
	"      - key: http.method",
	"        action: delete",
	"    Client_Secret: " + strings.Repeat("s", 10),
	"    private_key: \"\"",
	"",
}, "\n")

func TestFleetConfigYAMLRedactAndRestore(t *testing.T) {
	out, n, err := FleetConfigYAMLRedact(fleetSecretYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"t0kt0k", "pwpwpw", "YWJjYWJj", "kkkkkkkkkkkk", "ssssssssss", "iiiiiiii", strings.Repeat("d", 32)} {
		if strings.Contains(out, secret) {
			t.Fatalf("redacted YAML still holds %s:\n%s", secret, out)
		}
	}
	if n != 7 || !strings.Contains(out, "${file:/run/pw}") || !strings.Contains(out, "${env:API_TOKEN}") || !strings.Contains(out, "x-tenant: acme") ||
		!strings.Contains(out, "username: collector") || strings.Count(out, fleetSecretComment) != 7 || !strings.Contains(out, `private_key: ""`) ||
		!strings.Contains(out, "key: http.method") || !strings.Contains(out, "key_file: /etc/tls/key.pem") || !strings.Contains(out, "site: datadoghq.com") {
		t.Fatalf("redacted %d values:\n%s", n, out)
	}
	back, err := FleetConfigYAMLRestore(out, fleetSecretYAML)
	if err != nil {
		t.Fatal(err)
	}
	var want, got interface{}
	_ = yaml.Unmarshal([]byte(fleetSecretYAML), &want)
	_ = yaml.Unmarshal([]byte(back), &got)
	if !equalYAML(want, got) || strings.Contains(back, fleetSecretComment) {
		t.Fatalf("restore lost values:\n%s", back)
	}
	if _, err := FleetConfigYAMLRestore(out, "exporters: {}\n"); err == nil || !strings.Contains(err.Error(), "extensions.bearertokenauth.token") {
		t.Fatalf("a placeholder without a server value must be refused: %v", err)
	}
	plain := "receivers: {}  # mine\n"
	if same, n, err := FleetConfigYAMLRedact(plain); err != nil || n != 0 || same != plain {
		t.Fatalf("YAML without credentials is returned as it is: %q %d %v", same, n, err)
	}
	if same, err := FleetConfigYAMLRestore(plain, fleetSecretYAML); err != nil || same != plain {
		t.Fatalf("a file without placeholders is returned as it is: %q %v", same, err)
	}
	if _, _, err := FleetConfigYAMLRedact("a: [unclosed\n"); err == nil {
		t.Fatal("YAML that does not parse cannot be redacted")
	}
}

func TestFleetConfigSpecFromServerRedacts(t *testing.T) {
	spec, notes, err := FleetConfigSpecFromServer(FleetConfigDetail{FleetConfigSummary: FleetConfigSummary{ID: "c", LatestVersion: 1}}, fleetSecretYAML)
	if err != nil || strings.Contains(spec.YAML, "t0kt0k") || !strings.Contains(spec.YAML, SecretPlaceholder) || len(notes) != 2 || !notes[1].Secret {
		t.Fatalf("spec %+v notes %+v %v", spec, notes, err)
	}
	if _, _, err := FleetConfigSpecFromServer(FleetConfigDetail{}, "a: [unclosed"); err == nil {
		t.Fatal("unparsable YAML must not be exported in clear")
	}
	if !FleetConfigSecretPath([]string{"exporters", "x", "headers", "X-Org-Key"}) || FleetConfigSecretPath([]string{"exporters", "x", "X-Org-Key"}) {
		t.Fatal("-key counts only under headers")
	}
	for _, p := range [][]string{{"exporters", "datadog", "api", "key"}, {"exporters", "otlp", "tls", "key_pem"}, {"exporters", "otlp", "TLS", "Key"},
		{"exporters", "azuremonitor", "connection_string"}, {"exporters", "azuremonitor", "instrumentation_key"}} {
		if !FleetConfigSecretPath(p) {
			t.Fatalf("%v names a credential", p)
		}
	}
	for _, p := range [][]string{{"processors", "attributes", "actions", "0", "key"}, {"exporters", "otlp", "tls", "key_file"}, {"exporters", "datadog", "api", "site"}} {
		if FleetConfigSecretPath(p) {
			t.Fatalf("%v is not a credential", p)
		}
	}
}

func equalYAML(a, b interface{}) bool {
	x, _ := yaml.Marshal(a)
	y, _ := yaml.Marshal(b)
	return string(x) == string(y)
}
