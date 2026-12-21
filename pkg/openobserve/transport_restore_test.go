package openobserve

import (
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// fleetTLSYAML is a collector config whose credentials travel under TLS settings, built so no literal looks like a real one.
var fleetTLSYAML = strings.Join([]string{
	"extensions:",
	"  bearertokenauth:",
	"    token: " + strings.Repeat("T", 10),
	"exporters:",
	"  otlphttp:",
	"    endpoint: https://ingest.example.com:4318",
	"    headers:",
	"      Authorization: Bearer " + strings.Repeat("H", 10),
	"    tls:",
	"      insecure: false",
	"      ca_file: /etc/ssl/ingest-ca.pem",
	"  otlp/peer:",
	"    endpoint: peer.example.com:4317",
	"    tls:",
	"      insecure: false",
	"  postgres:",
	"    datasource_url: postgresql://app:" + strings.Repeat("P", 10) + "@db.example.com:5432/logs?sslmode=verify-full",
	"",
}, "\n")

// fleetTLSSecrets are the credentials of fleetTLSYAML, none of which may appear in a refused restore.
var fleetTLSSecrets = []string{strings.Repeat("T", 10), strings.Repeat("H", 10), strings.Repeat("P", 10)}

// namesField reports whether err lists field among the changed ones, not merely a longer path that starts with it.
func namesField(err error, field string) bool {
	return err != nil && (strings.Contains(err.Error(), field+", ") || strings.Contains(err.Error(), field+" differ"))
}

func TestFleetConfigYAMLRestoreRefusesWeakerTLS(t *testing.T) {
	out, n, err := FleetConfigYAMLRedact(fleetTLSYAML)
	if err != nil || n != 3 {
		t.Fatalf("every credential must be withheld: %d %v\n%s", n, err, out)
	}
	weaker := []struct {
		name, from, to, field string
	}{
		{"insecure turned on", "      insecure: false\n      ca_file", "      insecure: true\n      ca_file", "exporters.otlphttp.tls.insecure"},
		{"insecure_skip_verify added", "      ca_file:", "      insecure_skip_verify: true\n      ca_file:", "exporters.otlphttp.tls.insecure_skip_verify"},
		{"insecure from a reference", "      insecure: false\n      ca_file", "      insecure: ${env:INSECURE}\n      ca_file", "exporters.otlphttp.tls.insecure"},
		{"tls block removed", "    tls:\n      insecure: false\n      ca_file: /etc/ssl/ingest-ca.pem\n", "", "exporters.otlphttp.tls"},
		{"tls block emptied", "    tls:\n      insecure: false\n      ca_file: /etc/ssl/ingest-ca.pem\n", "    tls: {}\n", "exporters.otlphttp.tls"},
		{"tls replaced by a scalar", "    tls:\n      insecure: false\n      ca_file: /etc/ssl/ingest-ca.pem\n", "    tls: false\n", "exporters.otlphttp.tls"},
		{"ca_file changed", "/etc/ssl/ingest-ca.pem", "/tmp/other-ca.pem", "exporters.otlphttp.tls.ca_file"},
		{"ca_file removed", "      ca_file: /etc/ssl/ingest-ca.pem\n", "", "exporters.otlphttp.tls.ca_file"},
		{"server_name_override added", "      ca_file:", "      server_name_override: ingest.attacker.test\n      ca_file:", "exporters.otlphttp.tls.server_name_override"},
		{"ca_pem added", "      ca_file:", "      ca_pem: x\n      ca_file:", "exporters.otlphttp.tls.ca_pem"},
		{"min_version lowered", "      ca_file:", "      min_version: \"1.0\"\n      ca_file:", "exporters.otlphttp.tls.min_version"},
		{"sslmode disabled", "sslmode=verify-full", "sslmode=disable", "exporters.postgres.datasource_url?sslmode"},
		{"sslmode lowered to require", "sslmode=verify-full", "sslmode=require", "exporters.postgres.datasource_url?sslmode"},
		{"sslmode removed", "?sslmode=verify-full", "", "exporters.postgres.datasource_url?sslmode"},
		{"ssl=false added", "sslmode=verify-full", "sslmode=verify-full&ssl=false", "exporters.postgres.datasource_url?ssl"},
		// The credential sits in otlphttp, but a shared authenticator can be wired to any exporter, so the whole document is compared.
		{"another component's insecure", "    tls:\n      insecure: false\n  postgres", "    tls:\n      insecure: true\n  postgres", "exporters.otlp/peer.tls.insecure"},
	}
	for _, c := range weaker {
		file := strings.Replace(out, c.from, c.to, 1)
		if file == out {
			t.Fatalf("%s: the edit did not apply", c.name)
		}
		back, err := FleetConfigYAMLRestore(file, fleetTLSYAML)
		if !namesField(err, c.field) || !strings.Contains(err.Error(), "put the real credentials in the file") ||
			!strings.Contains(err.Error(), "exporters.otlphttp.headers.Authorization") {
			t.Errorf("%s: the server's credentials must not be restored over weaker TLS: %v", c.name, err)
			continue
		}
		for _, secret := range fleetTLSSecrets {
			if strings.Contains(back+err.Error(), secret) {
				t.Errorf("%s leaked a credential", c.name)
			}
		}
	}
	if back, err := FleetConfigYAMLRestore(out, fleetTLSYAML); err != nil || !strings.Contains(back, strings.Repeat("H", 10)) {
		t.Fatalf("unchanged TLS restores: %v", err)
	}
}

func TestFleetConfigYAMLRestoreComparesTrustAndReferencesExactly(t *testing.T) {
	server := strings.Replace(fleetTLSYAML, "      insecure: false\n", "      insecure: ${env:TLS_FLAG}\n", 1)
	out, _, err := FleetConfigYAMLRedact(server)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, from, to, field string }{
		{"ca_file hyphen dropped", "/etc/ssl/ingest-ca.pem", "/etc/ssl/ingestca.pem", "exporters.otlphttp.tls.ca_file"},
		{"ca_file case changed", "/etc/ssl/ingest-ca.pem", "/etc/ssl/Ingest-CA.pem", "exporters.otlphttp.tls.ca_file"},
		{"ca_file hyphen to underscore", "/etc/ssl/ingest-ca.pem", "/etc/ssl/ingest_ca.pem", "exporters.otlphttp.tls.ca_file"},
		{"insecure reference case changed", "${env:TLS_FLAG}", "${env:tls_flag}", "exporters.otlphttp.tls.insecure"},
		{"insecure reference renamed", "${env:TLS_FLAG}", "${env:TLSFLAG}", "exporters.otlphttp.tls.insecure"},
	}
	for _, c := range cases {
		file := strings.Replace(out, c.from, c.to, 1)
		if file == out {
			t.Fatalf("%s: the edit did not apply", c.name)
		}
		back, err := FleetConfigYAMLRestore(file, server)
		if !namesField(err, c.field) {
			t.Errorf("%s: the server's credentials must not be restored: %v", c.name, err)
			continue
		}
		for _, secret := range fleetTLSSecrets {
			if strings.Contains(back+err.Error(), secret) {
				t.Errorf("%s leaked a credential", c.name)
			}
		}
	}
	if back, err := FleetConfigYAMLRestore(out, server); err != nil || !strings.Contains(back, strings.Repeat("H", 10)) {
		t.Fatalf("an unchanged reference and CA path restore: %v", err)
	}
}

func TestFleetConfigYAMLRestoreAllowsStrongerTLS(t *testing.T) {
	server := strings.Replace(fleetTLSYAML, "      insecure: false\n      ca_file", "      insecure: true\n      ca_file", 1)
	server = strings.Replace(server, "sslmode=verify-full", "sslmode=require", 1)
	out, _, err := FleetConfigYAMLRedact(server)
	if err != nil {
		t.Fatal(err)
	}
	stronger := map[string][2]string{
		"insecure turned off":        {"      insecure: true\n      ca_file", "      insecure: false\n      ca_file"},
		"insecure removed":           {"      insecure: true\n", ""},
		"sslmode raised":             {"sslmode=require", "sslmode=verify-full"},
		"min_version raised":         {"      ca_file:", "      min_version: \"1.3\"\n      ca_file:"},
		"a component removed whole":  {"  otlp/peer:\n    endpoint: peer.example.com:4317\n    tls:\n      insecure: false\n", ""},
		"another component stronger": {"    tls:\n      insecure: false\n  postgres", "    tls:\n      insecure: false\n      insecure_skip_verify: false\n  postgres"},
	}
	for name, edit := range stronger {
		file := strings.Replace(out, edit[0], edit[1], 1)
		if file == out {
			t.Fatalf("%s: the edit did not apply", name)
		}
		back, err := FleetConfigYAMLRestore(file, server)
		if err != nil || !strings.Contains(back, "Bearer "+strings.Repeat("H", 10)) || !strings.Contains(back, "app:"+strings.Repeat("P", 10)+"@") {
			t.Fatalf("%s: equal or stronger TLS restores the credentials: %v\n%s", name, err, back)
		}
	}
	plain := strings.Replace(fleetTLSYAML, "      insecure: false\n      ca_file", "      insecure: true\n      ca_file", 1)
	if back, err := FleetConfigYAMLRestore(plain, fleetTLSYAML); err != nil || back != plain {
		t.Fatalf("a file without a placeholder is applied as written, whatever its TLS: %v", err)
	}
}

func TestFleetConfigYAMLRestoreRefusesWeakerTLSInALaterDocument(t *testing.T) {
	server := "receivers:\n  otlp: {}\n---\n" + fleetTLSYAML
	out, _, err := FleetConfigYAMLRedact(server)
	if err != nil {
		t.Fatal(err)
	}
	file := strings.Replace(out, "      insecure: false\n      ca_file", "      insecure: true\n      ca_file", 1)
	if _, err := FleetConfigYAMLRestore(file, server); !namesField(err, "exporters.otlphttp.tls.insecure (document 2)") {
		t.Fatalf("a later document's weaker TLS must be refused and named: %v", err)
	}
	anchored := "x-tls: &tls\n  insecure: false\n---\nexporters:\n  otlp:\n    endpoint: h.example.com:4317\n    token: " + strings.Repeat("A", 10) + "\n    tls:\n      insecure: false\n"
	aout, _, _ := FleetConfigYAMLRedact(anchored)
	alias := "x-tls: &tls\n  insecure: true\n---\n" + strings.SplitN(aout, "---\n", 2)[1]
	if _, err := FleetConfigYAMLRestore(alias, anchored); err != nil {
		t.Fatalf("document 1 holds no placeholder, so its TLS does not block document 2: %v", err)
	}
	viaAlias := "exporters:\n  otlp:\n    endpoint: h.example.com:4317\n    token: " + strings.Repeat("A", 10) + "\n    tls: &tls\n      insecure: false\n  otlp/2:\n    endpoint: h2.example.com:4317\n    tls: *tls\n"
	vout, _, _ := FleetConfigYAMLRedact(viaAlias)
	vfile := strings.Replace(vout, "insecure: false", "insecure: true", 1)
	if _, err := FleetConfigYAMLRestore(vfile, viaAlias); !namesField(err, "exporters.otlp.tls.insecure") || !namesField(err, "exporters.otlp/2.tls.insecure") {
		t.Fatalf("an anchor's weaker TLS reaches every alias of it: %v", err)
	}
}

func TestKeepDestinationSecretsRefusesSkipTLSVerify(t *testing.T) {
	hdr := strings.Repeat("H", 10)
	server := func(skip bool) o2operator.OpenObserveDestinationSpec {
		return o2operator.OpenObserveDestinationSpec{Name: "hook", Type: "http", URL: "https://hooks.example.com/in?tls=true", SkipTLSVerify: skip,
			Headers: map[string]string{"Authorization": "Bearer " + hdr}}
	}
	exported := func(skip bool) o2operator.OpenObserveDestinationSpec {
		s := server(skip)
		_, notes, _ := DestinationSpecFromServer(map[string]interface{}{"name": s.Name, "type": s.Type, "url": s.URL, "skip_tls_verify": skip,
			"headers": map[string]interface{}{"Authorization": s.Headers["Authorization"]}}, false)
		s.Headers = map[string]string{"Authorization": "Bearer " + hdr}
		RedactDestinationSecrets(&s, notes)
		return s
	}
	spec := exported(false)
	spec.SkipTLSVerify = true
	err := KeepDestinationSecrets(&spec, server(false))
	if !namesField(err, "spec.skipTlsVerify") || !strings.Contains(err.Error(), "spec.headers.Authorization") ||
		!strings.Contains(err.Error(), "put the real credentials in the file") || strings.Contains(err.Error()+spec.Headers["Authorization"], hdr) {
		t.Fatalf("turning skip_tls_verify on must not restore the server's credentials: %v", err)
	}
	spec = exported(false)
	spec.URL = strings.Replace(spec.URL, "tls=true", "tls=false", 1)
	if err := KeepDestinationSecrets(&spec, server(false)); !namesField(err, "spec.url?tls") {
		t.Fatalf("a URL whose tls parameter is turned off must not get the server's credentials: %v", err)
	}
	spec = exported(true)
	spec.SkipTLSVerify = false
	if err := KeepDestinationSecrets(&spec, server(true)); err != nil || spec.Headers["Authorization"] != "Bearer "+hdr {
		t.Fatalf("turning verification on restores the credentials: %v", err)
	}
	spec = exported(true)
	if err := KeepDestinationSecrets(&spec, server(true)); err != nil || spec.Headers["Authorization"] != "Bearer "+hdr {
		t.Fatalf("an unchanged skip_tls_verify restores the credentials: %v", err)
	}
	plain := server(false)
	plain.SkipTLSVerify = true
	if err := KeepDestinationSecrets(&plain, server(false)); err != nil {
		t.Fatalf("a spec without a placeholder restores nothing, so it is not refused: %v", err)
	}
}
