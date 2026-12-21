package openobserve

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// fleetCredentialCase is one collector component of the credential inventory: its YAML, the paths an export withholds and the text it keeps.
type fleetCredentialCase struct {
	name  string
	yaml  []string
	paths []string
	kept  []string
}

// fleetFake is a stand-in credential, unique per name and shaped so no scanner mistakes it for a real one.
func fleetFake(name string) string {
	return "fake-" + name + "-" + strings.Repeat("x", 8)
}

// fleetCredentialInventory lists the collector credential fields the export is known to withhold; docs/resources/fleet_config.md names the same set.
var fleetCredentialInventory = []fleetCredentialCase{
	{"otlp grpc headers", []string{
		"exporters:", "  otlp:", "    endpoint: ingest.example.com:4317", "    headers:",
		"      authorization: Basic " + fleetFake("otlp"), "      organization: default", "      stream-name: default",
	}, []string{"exporters.otlp.headers.authorization"}, []string{"endpoint: ingest.example.com:4317", "organization: default", "stream-name: default"}},
	{"otlphttp URL, query and headers", []string{
		"exporters:", "  otlphttp:", "    endpoint: https://ingest:" + fleetFake("otlphttp-pw") + "@ingest.example.com/v1?token=" + fleetFake("otlphttp-q") + "&team=a",
		"    headers:", "      X-Api-Key: " + fleetFake("otlphttp-h"), "      Content-Type: application/json",
	}, []string{"exporters.otlphttp.endpoint", "exporters.otlphttp.headers.X-Api-Key"},
		[]string{"https://ingest:" + SecretPlaceholder + "@ingest.example.com/v1?token=" + SecretPlaceholder + "&team=a", "Content-Type: application/json"}},
	{"prometheusremotewrite", []string{
		"exporters:", "  prometheusremotewrite:", "    endpoint: https://prom.example.com/api/v1/write",
		"    headers:", "      Authorization: Bearer " + fleetFake("prw"), "    auth:", "      authenticator: basicauth/prw",
	}, []string{"exporters.prometheusremotewrite.headers.Authorization"},
		[]string{"endpoint: https://prom.example.com/api/v1/write", "authenticator: basicauth/prw"}},
	{"datadog api.key", []string{
		"exporters:", "  datadog/eu:", "    api:", "      key: " + fleetFake("dd"), "      site: datadoghq.eu",
	}, []string{"exporters.datadog/eu.api.key"}, []string{"site: datadoghq.eu"}},
	{"splunk_hec token", []string{
		"exporters:", "  splunk_hec:", "    token: " + fleetFake("hec"), "    endpoint: https://splunk.example.com:8088/services/collector",
	}, []string{"exporters.splunk_hec.token"}, []string{"endpoint: https://splunk.example.com:8088/services/collector"}},
	{"azuremonitor", []string{
		"exporters:", "  azuremonitor:", "    connection_string: InstrumentationKey=" + fleetFake("ai-cs") + ";IngestionEndpoint=https://in.example.com/",
		"    instrumentation_key: " + fleetFake("ai-ik"), "    maxbatchsize: 100",
	}, []string{"exporters.azuremonitor.connection_string", "exporters.azuremonitor.instrumentation_key"}, []string{"maxbatchsize: 100"}},
	{"azuredataexplorer application_key", []string{
		"exporters:", "  azuredataexplorer:", "    cluster_uri: https://adx.example.com", "    application_id: app",
		"    application_key: " + fleetFake("adx"), "    tenant_id: tenant",
	}, []string{"exporters.azuredataexplorer.application_key"}, []string{"application_id: app", "tenant_id: tenant"}},
	{"basicauth client and htpasswd", []string{
		"extensions:", "  basicauth/client:", "    client_auth:", "      username: collector", "      password: " + fleetFake("basic"),
		"  basicauth/server:", "    htpasswd:", "      file: /etc/otel/htpasswd", "      inline: |", "        collector:" + fleetFake("htpasswd"),
	}, []string{"extensions.basicauth/client.client_auth.password", "extensions.basicauth/server.htpasswd.inline"},
		[]string{"username: collector", "file: /etc/otel/htpasswd"}},
	{"bearertokenauth", []string{
		"extensions:", "  bearertokenauth:", "    scheme: Bearer", "    token: " + fleetFake("bearer"),
		"  bearertokenauth/multi:", "    tokens:", "      - " + fleetFake("bearer-1"), "      - " + fleetFake("bearer-2"),
		"  bearertokenauth/file:", "    filename: /run/secrets/token",
	}, []string{"extensions.bearertokenauth.token", "extensions.bearertokenauth/multi.tokens.0", "extensions.bearertokenauth/multi.tokens.1"},
		[]string{"scheme: Bearer", "filename: /run/secrets/token"}},
	{"oauth2client", []string{
		"extensions:", "  oauth2client:", "    client_id: collector", "    client_secret: " + fleetFake("oauth"), "    scopes: [api.metrics]",
	}, []string{"extensions.oauth2client.client_secret"}, []string{"client_id: collector", "scopes: [api.metrics]"}},
	{"kafka sasl, plain text and tls", []string{
		"exporters:", "  kafka:", "    brokers: [kafka-0.example.com:9092]", "    auth:", "      sasl:", "        username: collector",
		"        password: " + fleetFake("sasl"), "        mechanism: SCRAM-SHA-512",
		"receivers:", "  kafka:", "    auth:", "      plain_text:", "        username: collector", "        password: " + fleetFake("plain"),
		"      tls:", "        cert_file: /etc/tls/cert.pem", "        key_pem: " + fleetFake("kafka-key"),
	}, []string{"exporters.kafka.auth.sasl.password", "receivers.kafka.auth.plain_text.password", "receivers.kafka.auth.tls.key_pem"},
		[]string{"kafka-0.example.com:9092", "mechanism: SCRAM-SHA-512", "cert_file: /etc/tls/cert.pem"}},
	{"elasticsearch", []string{
		"exporters:", "  elasticsearch:", "    endpoints: [https://es:" + fleetFake("es-url") + "@es.example.com:9200]", "    user: es",
		"    password: " + fleetFake("es-pw"), "    api_key: " + fleetFake("es-key"),
	}, []string{"exporters.elasticsearch.endpoints.0", "exporters.elasticsearch.password", "exporters.elasticsearch.api_key"},
		[]string{"https://es:" + SecretPlaceholder + "@es.example.com:9200", "user: es"}},
	{"opensearch", []string{
		"exporters:", "  opensearch:", "    http:", "      endpoint: https://os:" + fleetFake("os-url") + "@os.example.com",
		"      headers:", "        Authorization: Basic " + fleetFake("os-hdr"),
	}, []string{"exporters.opensearch.http.endpoint", "exporters.opensearch.http.headers.Authorization"}, []string{"@os.example.com"}},
	{"loki and tempo headers", []string{
		"exporters:", "  loki:", "    endpoint: https://loki.example.com/loki/api/v1/push", "    headers:", "      X-Scope-OrgID: tenant-a",
		"      Authorization: Basic " + fleetFake("loki"), "  otlp/tempo:", "    endpoint: tempo.example.com:4317", "    headers:",
		"      x-scope-orgid: tenant-a", "      authorization: Bearer " + fleetFake("tempo"),
	}, []string{"exporters.loki.headers.Authorization", "exporters.otlp/tempo.headers.authorization"},
		[]string{"X-Scope-OrgID: tenant-a", "x-scope-orgid: tenant-a"}},
	{"aws static keys", []string{
		"exporters:", "  awsxray:", "    region: us-east-1", "    role_arn: arn:aws:iam::000000000000:role/xray",
		"  awss3:", "    s3uploader:", "      region: us-east-1", "    aws_access_key_id: " + fleetFake("aws-id"),
		"    aws_secret_access_key: " + fleetFake("aws-secret"), "    aws_session_token: " + fleetFake("aws-session"),
		"  awsemf:", "    secret_key: ${env:AWS_SECRET_ACCESS_KEY}",
	}, []string{"exporters.awss3.aws_access_key_id", "exporters.awss3.aws_secret_access_key", "exporters.awss3.aws_session_token"},
		[]string{"role_arn: arn:aws:iam::000000000000:role/xray", "secret_key: ${env:AWS_SECRET_ACCESS_KEY}"}},
	{"file-based and inline tls", []string{
		"exporters:", "  otlp:", "    endpoint: ingest.example.com:4317", "    tls:", "      ca_file: /etc/tls/ca.pem", "      cert_file: /etc/tls/cert.pem",
		"      key_file: /etc/tls/key.pem", "      key: ${file:/etc/tls/key.pem}", "  otlp/inline:", "    tls:", "      key_pem: " + fleetFake("tls-pem"),
		"      key: " + fleetFake("tls-key"), "    headers:", "      authorization: ${file:/run/secrets/otlp-token}",
	}, []string{"exporters.otlp/inline.tls.key_pem", "exporters.otlp/inline.tls.key"},
		[]string{"key_file: /etc/tls/key.pem", "key: ${file:/etc/tls/key.pem}", "authorization: ${file:/run/secrets/otlp-token}", "ca_file: /etc/tls/ca.pem"}},
	{"database receivers", []string{
		"receivers:", "  sqlquery:", "    driver: postgres", "    datasource: host=db.example.com user=otel password=" + fleetFake("dsn") + " sslmode=require",
		"  postgresql:", "    endpoint: db.example.com:5432", "    username: otel", "    password: " + fleetFake("pg"),
		"  oracledb:", "    datasource: oracle://otel:" + fleetFake("ora") + "@db.example.com:1521/orcl",
	}, []string{"receivers.sqlquery.datasource", "receivers.postgresql.password", "receivers.oracledb.datasource"},
		[]string{"driver: postgres", "username: otel", "endpoint: db.example.com:5432"}},
	{"vendor tokens and keys", []string{
		"exporters:", "  signalfx:", "    access_token: " + fleetFake("sfx"), "    realm: us0", "  coralogix:", "    domain: coralogix.com",
		"    private_key: " + fleetFake("cx"), "  influxdb:", "    endpoint: https://influx.example.com", "    token: " + fleetFake("influx"),
		"  clickhouse:", "    endpoint: tcp://clickhouse.example.com:9000?dial_timeout=10s&password=" + fleetFake("ch-url"),
		"    password: " + fleetFake("ch"), "  otlphttp/newrelic:", "    headers:", "      api-key: " + fleetFake("nr"),
	}, []string{"exporters.signalfx.access_token", "exporters.coralogix.private_key", "exporters.influxdb.token", "exporters.clickhouse.endpoint",
		"exporters.clickhouse.password", "exporters.otlphttp/newrelic.headers.api-key"},
		[]string{"realm: us0", "domain: coralogix.com", "dial_timeout=10s&password=" + SecretPlaceholder}},
	{"headers_setter", []string{
		"extensions:", "  headers_setter:", "    headers:", "      - key: X-Scope-OrgID", "        from_context: tenant",
		"      - key: Authorization", "        value: " + fleetFake("setter"), "        action: upsert",
	}, []string{"extensions.headers_setter.headers.1.value"}, []string{"key: X-Scope-OrgID", "from_context: tenant", "action: upsert"}},
}

func TestFleetConfigCredentialInventory(t *testing.T) {
	for _, c := range fleetCredentialInventory {
		t.Run(c.name, func(t *testing.T) {
			src := strings.Join(c.yaml, "\n") + "\n"
			out, n, err := FleetConfigYAMLRedact(src)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out, "fake-") {
				t.Fatalf("redacted YAML still holds a credential:\n%s", out)
			}
			for _, k := range c.kept {
				if !strings.Contains(out, k) {
					t.Fatalf("redacted YAML lost %q:\n%s", k, out)
				}
			}
			var want []string
			for _, p := range c.paths {
				want = append(want, "spec.yaml:"+p)
			}
			got := FleetConfigPlaceholderPaths(o2operator.OpenObserveFleetConfigSpec{YAML: out})
			if n != len(c.paths) || strings.Join(got, " ") != strings.Join(want, " ") {
				t.Fatalf("withheld %d at %v, want %v:\n%s", n, got, want, out)
			}
			back, err := FleetConfigYAMLRestore(out, src)
			if err != nil {
				t.Fatal(err)
			}
			var w, b interface{}
			_ = yaml.Unmarshal([]byte(src), &w)
			_ = yaml.Unmarshal([]byte(back), &b)
			if !equalYAML(w, b) || strings.Contains(back, fleetSecretComment) {
				t.Fatalf("restore lost values:\n%s", back)
			}
		})
	}
}

func TestFleetConfigComponentSecretPolicy(t *testing.T) {
	for _, p := range [][]string{
		{"extensions", "basicauth/server", "htpasswd", "inline"},
		{"receivers", "sqlquery", "datasource"},
		{"receivers", "sqlserver/main", "datasource"},
		{"exporters", "datadog", "api", "key"},
		{"exporters", "splunk_hec/a", "token"},
		{"exporters", "azuredataexplorer", "application_key"},
		{"extensions", "bearertokenauth", "tokens", "0"},
		{"exporters", "kafka", "auth", "sasl", "password"},
		{"exporters", "awss3", "aws_access_key_id"},
	} {
		if !FleetConfigSecretPath(p) {
			t.Errorf("%v names a credential", p)
		}
	}
	for _, p := range [][]string{
		{"processors", "transform", "htpasswd", "inline"},
		{"receivers", "filelog", "datasource"},
		{"exporters", "datadog", "api", "site"},
		{"extensions", "basicauth/server", "htpasswd", "file"},
		{"exporters", "kafka", "auth", "sasl", "mechanism"},
	} {
		if FleetConfigSecretPath(p) {
			t.Errorf("%v is not a credential", p)
		}
	}
}

func TestFleetConfigRedactionIsClassificationBased(t *testing.T) {
	// The documented limit: a custom component's credential under a name nothing classifies is exported as it is.
	src := "exporters:\n  mycompany:\n    shared_phrase: " + fleetFake("custom") + "\n"
	out, n, err := FleetConfigYAMLRedact(src)
	if err != nil || n != 0 || out != src {
		t.Fatalf("an unclassified setting is kept, as fleet_config.md warns: %d %v\n%s", n, err, out)
	}
}
