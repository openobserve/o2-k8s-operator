package openobserve

import "testing"

func TestTransportWeakened(t *testing.T) {
	const absent = "\x00absent"
	cases := []struct {
		key, parent, file, server string
		weaker                    bool
	}{
		{"insecure", "tls", "true", "false", true},
		{"insecure", "tls", "false", "true", false},
		{"insecure", "tls", "true", absent, true},
		{"insecure", "tls", absent, "false", false},
		{"insecure", "tls", absent, "true", false},
		{"insecure", "tls", "${env:X}", "false", true},
		{"insecure", "tls", "${env:X}", "true", false},
		{"insecure", "tls", "~", "false", false},
		{"insecureSkipVerify", "", "True", "false", true},
		{"insecure-skip-verify", "", "yes", absent, true},
		{"skip_tls_verify", "", "true", "false", true},
		{"tls_skip_verify", "", "true", "false", true},
		{"disable_tls", "", "true", "false", true},
		{"ignore_certificate_errors", "", "true", "false", true},
		{"tls_enabled", "", "false", "true", true},
		{"tls_enabled", "", absent, "true", true},
		{"tls_enabled", "", "false", absent, true},
		{"tls_enabled", "", "true", absent, false},
		{"tls_enabled", "", absent, "false", false},
		{"verify", "ssl", "false", "true", true},
		{"enabled", "tls", "false", "true", true},
		{"enabled", "processors", "false", "true", false},
		{"sslmode", "", "require", "verify-full", true},
		{"sslmode", "", "verify-full", "require", false},
		{"sslmode", "", "disable", absent, true},
		{"sslmode", "", "require", absent, false},
		{"sslmode", "", absent, "require", true},
		{"sslmode", "", "prefer", "disable", false},
		{"tls", "", "skip-verify", "true", true},
		{"tls", "", "custom-profile", "true", true},
		{"encrypt", "", "false", "strict", true},
		{"ca_file", "tls", "/b.pem", "/a.pem", true},
		{"ca_file", "tls", "/a.pem", absent, true},
		{"ca_file", "tls", absent, "/a.pem", true},
		{"ca_file", "tls", "/a.pem", "/a.pem", false},
		{"caPem", "", "x", "y", true},
		{"ca_cert_path", "", "x", "y", true},
		{"server_name_override", "tls", "a", absent, true},
		{"insecure_server_name", "", "a", "b", true},
		{"file", "ca", "/b.pem", "/a.pem", true},
		{"include_system_ca_certs_pool", "tls", "true", "false", true},
		{"min_version", "tls", "1.0", "1.2", true},
		{"min_version", "tls", "1.3", "1.2", false},
		{"min_version", "tls", "1.1", absent, true},
		{"min_version", "tls", "1.3", absent, false},
		{"min_version", "tls", absent, "1.3", true},
		{"max_version", "tls", "1.2", "1.3", true},
		{"max_version", "tls", absent, "1.2", false},
		{"endpoint", "otlp", "http://a", "https://a", false},
		{"ca_file", "tls", "/etc/ingestca.pem", "/etc/ingest-ca.pem", true},
		{"ca_file", "tls", "/etc/Ingest-CA.pem", "/etc/ingest-ca.pem", true},
		{"ca_file", "tls", "/etc/ingest_ca.pem", "/etc/ingest-ca.pem", true},
		{"ca_file", "tls", "${env:tls_ca}", "${env:TLS_CA}", true},
		{"server_name_override", "tls", "Ingest.example.com", "ingest.example.com", true},
		{"insecure", "tls", "${env:tls_flag}", "${env:TLS_FLAG}", true},
		{"insecure", "tls", "${env:TLS_FLAG}", "${env:TLS_FLAG}", false},
		{"tls_enabled", "", "${file:/etc/tls-on}", "${file:/etc/tlson}", true},
		{"insecure", "tls", "f_alse", "false", true},
		{"insecure", "tls", "FALSE", "false", false},
		{"tls_enabled", "", "t-rue", "true", true},
		{"sslmode", "", "${env:mode}", "${env:MODE}", true},
		{"sslmode", "", "Verify_Full", "verify-full", false},
		{"min_version", "tls", "${env:V12}", "1.2", true},
		{"min_version", "tls", "${env:v1_2}", "${env:V1_2}", true},
		{"min_version", "tls", "TLSv1.2", "1.2", false},
		{"min_version", "tls", "VersionTLS13", "1.2", false},
		{"min_version", "tls", "1.12", "1.2", true},
		{"cache_size", "", "1", "2", false},
		{"snippet", "", "1", "2", false},
	}
	for _, c := range cases {
		if got := transportWeakened(c.key, c.parent, c.file, c.file != absent, c.server, c.server != absent); got != c.weaker {
			t.Errorf("%s (under %q) %q -> %q: weaker %v, want %v", c.key, c.parent, c.server, c.file, got, c.weaker)
		}
	}
}
