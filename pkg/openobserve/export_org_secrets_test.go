package openobserve

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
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
	"      Content-Type: application/json",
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
	for _, secret := range []string{"t0kt0k", "pwpwpw", "YWJjYWJj", "kkkkkkkkkkkk", "ssssssssss", "iiiiiiii", strings.Repeat("d", 32), "acme"} {
		if strings.Contains(out, secret) {
			t.Fatalf("redacted YAML still holds %s:\n%s", secret, out)
		}
	}
	if n != 8 || !strings.Contains(out, "${file:/run/pw}") || !strings.Contains(out, "${env:API_TOKEN}") || !strings.Contains(out, "Content-Type: application/json") ||
		!strings.Contains(out, "username: collector") || strings.Count(out, fleetSecretComment) != 8 || !strings.Contains(out, `private_key: ""`) ||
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

// fleetEscapeYAML holds the credential shapes key names alone miss: partial references, any header, URLs, lists and anchors.
var fleetEscapeYAML = strings.Join([]string{
	"extensions:",
	"  basicauth/a:",
	"    client_auth:",
	"      password: lit" + strings.Repeat("P", 6) + "-${env:SUFFIX}",
	"  basicauth/b:",
	"    client_auth:",
	"      password: ${env:PW:-" + strings.Repeat("F", 6) + "}",
	"  basicauth/c:",
	"    client_auth:",
	"      password: ${env:PW}",
	"  headers_setter:",
	"    headers:",
	"      - key: X-Scope-OrgID",
	"        action: upsert",
	"        value: " + strings.Repeat("L", 8),
	"exporters:",
	"  otlphttp:",
	"    endpoint: https://user:" + strings.Repeat("U", 8) + "@example.com/v1?x=1&api_key=" + strings.Repeat("Q", 8) + "&team=t#frag",
	"    headers:",
	"      X-Auth: " + strings.Repeat("H", 8),
	"      Authorization: Bearer ${env:TOKEN}",
	"      organization: default",
	"  otlp/a:",
	"    endpoint: https://" + strings.Repeat("T", 8) + "@example.com",
	"  otlp/b:",
	"    endpoint: https://user:${env:PW}@example.com",
	"  otlp/c:",
	"    endpoint: https://example.com:4317",
	"  custom:",
	"    tokens:",
	"      - " + strings.Repeat("A", 8),
	"      - " + strings.Repeat("B", 8),
	"    api_keys:",
	"      - value: " + strings.Repeat("V", 8),
	"common:",
	"  shared: &pw " + strings.Repeat("S", 8),
	"  other: plain",
	"  list: &toks [" + strings.Repeat("C", 8) + ", " + strings.Repeat("D", 8) + "]",
	"  auth: &auth {user: u, pass: " + strings.Repeat("E", 8) + "}",
	"receivers:",
	"  r:",
	"    password: *pw",
	"    bearer_tokens: *toks",
	"    credentials:",
	"      - *auth",
	"",
}, "\n")

func TestFleetConfigYAMLRedactCatchesWhatKeyNamesMiss(t *testing.T) {
	out, n, err := FleetConfigYAMLRedact(fleetEscapeYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"PPPPPP", "FFFFFF", "LLLLLLLL", "UUUUUUUU", "QQQQQQQQ", "HHHHHHHH", "TTTTTTTT", "AAAAAAAA", "BBBBBBBB", "VVVVVVVV", "SSSSSSSS", "CCCCCCCC", "DDDDDDDD", "EEEEEEEE"} {
		if strings.Contains(out, secret) {
			t.Fatalf("redacted YAML still holds %s:\n%s", secret, out)
		}
	}
	for _, kept := range []string{"password: ${env:PW}\n", "Authorization: Bearer ${env:TOKEN}", "organization: default", "key: X-Scope-OrgID", "action: upsert",
		"https://user:" + SecretPlaceholder + "@example.com/v1?x=1&api_key=" + SecretPlaceholder + "&team=t#frag", "https://" + SecretPlaceholder + "@example.com",
		"https://user:${env:PW}@example.com", "endpoint: https://example.com:4317", "other: plain", "password: *pw", "bearer_tokens: *toks", "- *auth"} {
		if !strings.Contains(out, kept) {
			t.Fatalf("redacted YAML lost %q:\n%s", kept, out)
		}
	}
	if n != 14 {
		t.Fatalf("redacted %d values, want 14:\n%s", n, out)
	}
	back, err := FleetConfigYAMLRestore(out, fleetEscapeYAML)
	if err != nil {
		t.Fatal(err)
	}
	var want, got interface{}
	_ = yaml.Unmarshal([]byte(fleetEscapeYAML), &want)
	_ = yaml.Unmarshal([]byte(back), &got)
	if !equalYAML(want, got) || strings.Contains(back, fleetSecretComment) {
		t.Fatalf("restore lost values:\n%s", back)
	}
	if _, _, err := FleetConfigYAMLRedact("tokens: &self [x, *self]\n"); err != nil && !strings.Contains(err.Error(), "parse") {
		t.Fatalf("a self-referencing anchor: %v", err)
	}
	noPassword := strings.Replace(fleetEscapeYAML, "https://user:"+strings.Repeat("U", 8)+"@", "https://", 1)
	if _, err := FleetConfigYAMLRestore(out, noPassword); err == nil || !strings.Contains(err.Error(), "exporters.otlphttp.endpoint") {
		t.Fatalf("a URL password the server does not have must be refused: %v", err)
	}
}

func TestFleetConfigSecretValueAndPlaceholderPaths(t *testing.T) {
	cases := []struct {
		path  []string
		value string
		want  bool
	}{
		{[]string{"a", "password"}, "x${env:Y}", true},
		{[]string{"a", "password"}, " ${file:/run/pw} ", false},
		{[]string{"a", "headers", "X-Anything"}, "v", true},
		{[]string{"a", "headers", "Accept"}, "v", false},
		{[]string{"a", "tokens", "3"}, "v", true},
		{[]string{"a", "tokens", "3", "0"}, "v", true},
		{[]string{"a", "headers", "0", "value"}, "v", true},
		{[]string{"a", "headers", "0", "key"}, "Authorization", false},
		{[]string{"a", "endpoint"}, "amqp://u:p@host/vhost", true},
		{[]string{"a", "endpoint"}, "https://host/?sig=abc", true},
		{[]string{"a", "endpoint"}, "https://host/?q=abc", false},
		{[]string{"a", "endpoint"}, "not a url", false},
	}
	for _, c := range cases {
		if got := FleetConfigSecretValue(c.path, c.value); got != c.want {
			t.Errorf("FleetConfigSecretValue(%v, %q) = %v, want %v", c.path, c.value, got, c.want)
		}
	}
	spec := o2operator.OpenObserveFleetConfigSpec{Description: SecretPlaceholder, YAML: "a:\n  - b: x\n    password: " + SecretPlaceholder + "\nurl: https://u:" + SecretPlaceholder + "@h\n"}
	if got := strings.Join(FleetConfigPlaceholderPaths(spec), " "); got != "spec.description spec.yaml:a.0.password spec.yaml:url" {
		t.Fatalf("paths = %s", got)
	}
	if got := FleetConfigPlaceholderPaths(o2operator.OpenObserveFleetConfigSpec{YAML: "a: [" + SecretPlaceholder}); len(got) != 1 || got[0] != "spec.yaml" {
		t.Fatalf("unparsable yaml paths = %v", got)
	}
	if got := FleetConfigPlaceholderPaths(o2operator.OpenObserveFleetConfigSpec{YAML: "a: b\n"}); len(got) != 0 {
		t.Fatalf("clean yaml paths = %v", got)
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

// fleetEndpointYAML sends a URL credential, a header and an extension token to one exporter endpoint, built so no literal looks real.
var fleetEndpointYAML = strings.Join([]string{
	"extensions:",
	"  bearertokenauth:",
	"    token: " + strings.Repeat("X", 10),
	"exporters:",
	"  otlphttp:",
	"    endpoint: https://ingest:" + strings.Repeat("P", 10) + "@ingest.example.com:4318/v1?api_key=" + strings.Repeat("Q", 10),
	"    headers:",
	"      Authorization: Bearer " + strings.Repeat("H", 10),
	"    auth:",
	"      authenticator: bearertokenauth",
	"",
}, "\n")

func TestFleetConfigYAMLRestoreRefusesAnotherEndpoint(t *testing.T) {
	out, _, err := FleetConfigYAMLRedact(fleetEndpointYAML)
	if err != nil {
		t.Fatal(err)
	}
	moved := map[string][2]string{
		"hostname":  {"@ingest.example.com:4318", "@ingest.attacker.test:4318"},
		"port":      {"@ingest.example.com:4318", "@ingest.example.com:9999"},
		"scheme":    {"endpoint: https://", "endpoint: http://"},
		"user name": {"https://ingest:", "https://other:"},
	}
	for name, edit := range moved {
		file := strings.Replace(out, edit[0], edit[1], 1)
		if file == out {
			t.Fatalf("%s: the edit did not apply", name)
		}
		back, err := FleetConfigYAMLRestore(file, fleetEndpointYAML)
		if err == nil || !strings.Contains(err.Error(), "exporters.otlphttp.endpoint") || !strings.Contains(err.Error(), "put the real credentials") {
			t.Fatalf("%s change: the server's credentials must not be restored into another endpoint: %v\n%s", name, err, back)
		}
		for _, secret := range []string{"XXXXXXXXXX", "PPPPPPPPPP", "QQQQQQQQQQ", "HHHHHHHHHH"} {
			if strings.Contains(back+err.Error(), secret) {
				t.Fatalf("%s change leaked %s", name, secret)
			}
		}
	}
	// A header and a shared authenticator's token go wherever the exporter's endpoint points, even with no credential in the URL itself.
	plain := strings.Replace(fleetEndpointYAML, "ingest:"+strings.Repeat("P", 10)+"@", "", 1)
	plain = strings.Replace(plain, "?api_key="+strings.Repeat("Q", 10), "", 1)
	pout, _, err := FleetConfigYAMLRedact(plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FleetConfigYAMLRestore(strings.Replace(pout, "ingest.example.com", "ingest.attacker.test", 1), plain); err == nil ||
		!strings.Contains(err.Error(), "exporters.otlphttp.headers.Authorization") || !strings.Contains(err.Error(), "extensions.bearertokenauth.token") {
		t.Fatalf("a header and token must not follow a moved endpoint: %v", err)
	}
	added := pout + "  otlp/new:\n    endpoint: https://ingest.attacker.test\n    auth:\n      authenticator: bearertokenauth\n"
	if _, err := FleetConfigYAMLRestore(added, plain); err == nil || !strings.Contains(err.Error(), "exporters.otlp/new.endpoint") {
		t.Fatalf("a new exporter using the server's authenticator must be refused: %v", err)
	}
	removed := strings.Replace(pout, "    endpoint: https://ingest.example.com:4318/v1\n", "", 1)
	if _, err := FleetConfigYAMLRestore(removed, plain); err == nil || !strings.Contains(err.Error(), "exporters.otlphttp.endpoint differs") {
		t.Fatalf("an exporter whose endpoint is removed falls back to a default one, so its credentials are not restored: %v", err)
	}
	other := pout + "  otlp/other:\n    endpoint: https://other.example.com\n"
	otherServer := plain + "  otlp/other:\n    endpoint: https://other.example.com\n"
	if back, err := FleetConfigYAMLRestore(pout, otherServer); err != nil || !strings.Contains(back, strings.Repeat("X", 10)) {
		t.Fatalf("an exporter removed whole sends nothing, so the others' credentials are restored: %v", err)
	}
	if _, err := FleetConfigYAMLRestore(other, otherServer); err != nil {
		t.Fatalf("unchanged endpoints restore: %v", err)
	}
	// The same origin with another path, explicit default port or host case keeps restoring.
	same := strings.Replace(out, "/v1?", "/v2?", 1)
	same = strings.Replace(same, "ingest.example.com", "INGEST.example.com", 1)
	back, err := FleetConfigYAMLRestore(same, fleetEndpointYAML)
	if err != nil || !strings.Contains(back, "@INGEST.example.com:4318/v2?api_key="+strings.Repeat("Q", 10)) || !strings.Contains(back, strings.Repeat("X", 10)) ||
		!strings.Contains(back, "Bearer "+strings.Repeat("H", 10)) || !strings.Contains(back, "ingest:"+strings.Repeat("P", 10)+"@") {
		t.Fatalf("an unchanged origin must restore every credential: %v\n%s", err, back)
	}
	port := strings.Replace(plain, "ingest.example.com:4318", "ingest.example.com", 1)
	pport, _, _ := FleetConfigYAMLRedact(port)
	if _, err := FleetConfigYAMLRestore(strings.Replace(pport, "ingest.example.com", "ingest.example.com:443", 1), port); err != nil {
		t.Fatalf("https's default port is the same origin: %v", err)
	}
}

func TestFleetConfigYAMLCredentialInALaterDocument(t *testing.T) {
	second := "receivers:\n  otlp: {}\n---\nexporters:\n  x:\n    token: " + strings.Repeat("Z", 10) + "\n"
	out, n, err := FleetConfigYAMLRedact(second)
	if err != nil || n != 1 || strings.Contains(out, strings.Repeat("Z", 10)) || !strings.Contains(out, "otlp: {}") || strings.Count(out, "---") != 1 {
		t.Fatalf("a credential in document 2 must be withheld and both documents kept: %d %v\n%s", n, err, out)
	}
	paths := FleetConfigPlaceholderPaths(o2operator.OpenObserveFleetConfigSpec{YAML: out})
	if strings.Join(paths, " ") != "spec.yaml:exporters.x.token (document 2)" {
		t.Fatalf("the webhook and controller must see document 2's placeholder: %v", paths)
	}
	if got := FleetConfigPlaceholderPaths(o2operator.OpenObserveFleetConfigSpec{YAML: SecretPlaceholder + ": x\n"}); strings.Join(got, " ") != "spec.yaml" {
		t.Fatalf("a placeholder outside any value must still be refused: %v", got)
	}
	if _, err := FleetConfigYAMLRestore(SecretPlaceholder+": x\n", "a: b\n"); err == nil || !strings.Contains(err.Error(), "outside any value") {
		t.Fatalf("a placeholder outside any value must never be published: %v", err)
	}
}

func TestFleetConfigYAMLRedactKeepsLaterDocuments(t *testing.T) {
	three := "exporters:\n  x:\n    token: " + strings.Repeat("A", 10) + "\n---\nprocessors:\n  batch: {}\n---\nextensions:\n  y:\n    password: " +
		strings.Repeat("B", 10) + "\n"
	out, n, err := FleetConfigYAMLRedact(three)
	if err != nil || n != 2 || strings.Contains(out, strings.Repeat("A", 10)) || strings.Contains(out, strings.Repeat("B", 10)) ||
		!strings.Contains(out, "batch: {}") || strings.Count(out, "---") != 2 {
		t.Fatalf("a redacted first document must not drop or leak the later ones: %d %v\n%s", n, err, out)
	}
	back, err := FleetConfigYAMLRestore(out, three)
	if err != nil || back != three {
		t.Fatalf("restore must fill every document in order: %v\n%s", err, back)
	}
	if _, err := FleetConfigYAMLRestore(out, "exporters:\n  x:\n    token: "+strings.Repeat("A", 10)+"\n"); err == nil ||
		!strings.Contains(err.Error(), "extensions.y.password (document 3)") {
		t.Fatalf("a document the server does not have cannot be filled in: %v", err)
	}
}

// fleetBlockScalarYAML puts URL credentials in every block scalar style and inside surrounding spaces, built so no literal looks real.
var fleetBlockScalarYAML = strings.Join([]string{
	"exporters:",
	"  otlphttp/literal:",
	"    endpoint: |",
	"      https://u:" + strings.Repeat("A", 10) + "@a.example.com/v1?api_key=" + strings.Repeat("K", 10),
	"  otlphttp/folded:",
	"    endpoint: >",
	"      https://u:" + strings.Repeat("B", 10) + "@b.example.com",
	"  otlphttp/keep:",
	"    endpoint: |+",
	"      https://" + strings.Repeat("C", 10) + "@c.example.com",
	"",
	"  otlphttp/strip:",
	"    endpoint: |-",
	"      https://u:" + strings.Repeat("D", 10) + "@d.example.com",
	"  otlphttp/spaces:",
	"    endpoint: \"  https://u:" + strings.Repeat("E", 10) + "@e.example.com \\t\"",
	"",
}, "\n")

func TestFleetConfigYAMLRedactURLInsideWhitespace(t *testing.T) {
	out, n, err := FleetConfigYAMLRedact(fleetBlockScalarYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"AAAAAAAAAA", "KKKKKKKKKK", "BBBBBBBBBB", "CCCCCCCCCC", "DDDDDDDDDD", "EEEEEEEEEE"} {
		if strings.Contains(out, secret) {
			t.Fatalf("redacted YAML still holds %s:\n%s", secret, out)
		}
	}
	if n != 5 {
		t.Fatalf("redacted %d values, want 5:\n%s", n, out)
	}
	var got map[string]map[string]map[string]string
	if err := yaml.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"otlphttp/literal": "https://u:" + SecretPlaceholder + "@a.example.com/v1?api_key=" + SecretPlaceholder + "\n",
		"otlphttp/folded":  "https://u:" + SecretPlaceholder + "@b.example.com\n",
		"otlphttp/keep":    "https://" + SecretPlaceholder + "@c.example.com\n\n",
		"otlphttp/strip":   "https://u:" + SecretPlaceholder + "@d.example.com",
		"otlphttp/spaces":  "  https://u:" + SecretPlaceholder + "@e.example.com \t",
	}
	for k, v := range want {
		if got["exporters"][k]["endpoint"] != v {
			t.Errorf("%s endpoint = %q, want %q", k, got["exporters"][k]["endpoint"], v)
		}
	}
	back, err := FleetConfigYAMLRestore(out, fleetBlockScalarYAML)
	if err != nil {
		t.Fatal(err)
	}
	var w, b interface{}
	_ = yaml.Unmarshal([]byte(fleetBlockScalarYAML), &w)
	_ = yaml.Unmarshal([]byte(back), &b)
	if !equalYAML(w, b) {
		t.Fatalf("restore must give back every value, whitespace included:\n%s", back)
	}
	moved := strings.Replace(out, "@a.example.com", "@a.attacker.test", 1)
	if back, err := FleetConfigYAMLRestore(moved, fleetBlockScalarYAML); err == nil || !strings.Contains(err.Error(), "exporters.otlphttp/literal.endpoint") ||
		strings.Contains(back+err.Error(), "AAAAAAAAAA") {
		t.Fatalf("a block scalar endpoint moved to another host must not be filled: %v", err)
	}
	for _, v := range []string{"https://u:p@h.example.com\n", "  https://u:p@h.example.com", "\thttps://h.example.com/?token=t\n\n"} {
		if !FleetConfigSecretValue([]string{"exporters", "x", "endpoint"}, v) {
			t.Errorf("FleetConfigSecretValue(endpoint, %q) = false, want true", v)
		}
	}
	if !SameCredentialOrigin("https://h.example.com\n", " https://h.example.com:443") || SameCredentialOrigin("https://h.example.com\n", "https://g.example.com\n") {
		t.Fatal("an origin is compared without the value's surrounding whitespace")
	}
}

func equalYAML(a, b interface{}) bool {
	x, _ := yaml.Marshal(a)
	y, _ := yaml.Marshal(b)
	return string(x) == string(y)
}
