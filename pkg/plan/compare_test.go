package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	k8syaml "sigs.k8s.io/yaml"
)

// testYAML parses YAML into JSON values as the CLI and the operator do, several documents into a list.
func testYAML(text string) (interface{}, error) {
	dec := yaml.NewDecoder(bytes.NewBufferString(text))
	var docs []interface{}
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		doc, err := yaml.Marshal(&node)
		if err != nil {
			return nil, err
		}
		raw, err := k8syaml.YAMLToJSON(doc)
		if err != nil {
			return nil, err
		}
		var v interface{}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		docs = append(docs, v)
	}
	switch len(docs) {
	case 0:
		return nil, nil
	case 1:
		return docs[0], nil
	}
	return docs, nil
}

// diffLines renders diffs as apply and diff print them
func diffLines(diffs []Diff) string {
	var b strings.Builder
	for _, d := range diffs {
		b.WriteString(FormatDiff("spec", d) + "\n")
	}
	return b.String()
}

// leaked names the secrets that out shows
func leaked(out string, secrets ...string) []string {
	var found []string
	for _, s := range secrets {
		if strings.Contains(out, s) {
			found = append(found, s)
		}
	}
	return found
}

func generic(t *testing.T, text string) map[string]interface{} {
	t.Helper()
	out := map[string]interface{}{}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDiffNeverShowsCredentialsInsideChangedArrays(t *testing.T) {
	for _, tc := range []struct {
		name         string
		server, file string
		rules        Rules
		secrets      []string
		shown        []string
	}{
		{
			name:    "array addition",
			server:  `{"nodes":[{"name":"a"}]}`,
			file:    `{"nodes":[{"name":"a"},{"name":"b","config":{"password":"F1LEPASS","api_token":"F1LETOKEN"}}]}`,
			secrets: []string{"F1LEPASS", "F1LETOKEN"},
			shown:   []string{`"name":"b"`, "REDACTED_BY_O2_EXPORT"},
		},
		{
			name:    "array removal",
			server:  `{"nodes":[{"name":"a"},{"name":"gone","auth":{"token":"SRVT0KEN","client_secret":"SRVCS"}}]}`,
			file:    `{"nodes":[{"name":"a"}]}`,
			secrets: []string{"SRVT0KEN", "SRVCS"},
			shown:   []string{`"name":"gone"`},
		},
		{
			name:    "length change with nested credentials",
			server:  `{"config":{"steps":[{"action":"type","password":"STEPPASS1"}]}}`,
			file:    `{"config":{"steps":[{"action":"type","password":"STEPPASS1"},{"action":"click","secret":"STEPSECRET2"}]}}`,
			rules:   Rules{Partial: EveryField, Secret: syntheticSecretPath},
			secrets: []string{"STEPPASS1", "STEPSECRET2"},
			shown:   []string{`"action":"click"`},
		},
		{
			name:    "maps inside arrays",
			server:  `{"endpoints":[{"headers":{"Accept":"json","X-Api":"HDRVALUE"},"url":"https://bob:URLPASS@h.io/x?token=QT0KEN"}]}`,
			file:    `{"endpoints":{"url":"https://h.io/y"}}`,
			secrets: []string{"URLPASS", "QT0KEN", "HDRVALUE"},
			shown:   []string{`"Accept":"json"`, "@h.io/x", "h.io/y"},
		},
		{
			name:    "same-length list under a credential key",
			server:  `{"exporter":{"passwords":["P1","SRVP2"]}}`,
			file:    `{"exporter":{"passwords":["P1","F1LEP2"]}}`,
			secrets: []string{"SRVP2", "F1LEP2"},
			shown:   []string{"spec.exporter.passwords.1: differs (secret, not shown)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := diffLines(Compare(generic(t, tc.file), generic(t, tc.server), tc.rules))
			if found := leaked(out, tc.secrets...); len(found) > 0 {
				t.Fatalf("diff shows %v:\n%s", found, out)
			}
			for _, s := range tc.shown {
				if !strings.Contains(out, s) {
					t.Fatalf("diff must still show %q:\n%s", s, out)
				}
			}
		})
	}
}

func TestDiffHidesCredentialsOfHandBuiltDifferences(t *testing.T) {
	d := Diff{Path: []string{"settings"}, Server: map[string]interface{}{"token": "SRVTOK", "ttl": 1.0},
		File: map[string]interface{}{"token": "F1LETOK", "ttl": 2.0}}
	out := FormatDiff("spec", d)
	if found := leaked(out, "SRVTOK", "F1LETOK"); len(found) > 0 || !strings.Contains(out, `"ttl":2`) {
		t.Fatalf("a difference built outside compareValues must still be redacted: %s", out)
	}
	d = Diff{Path: []string{"url"}, Server: "https://u:PW1@h/a", File: "https://u:PW2@h/a"}
	if out := FormatDiff("spec", d); out != "spec.url: differs (secret, not shown)" {
		t.Fatalf("a difference only in a URL password must say so without values: %s", out)
	}
}

func TestCollectorYAMLDiffNeverShowsNestedCredentials(t *testing.T) {
	server := `receivers:
  prometheus:
    config:
      scrape_configs:
        - job_name: a
          basic_auth: {username: u, password: SRVPASS1}
exporters:
  otlphttp:
    endpoint: https://user:SRVURLPASS@collector.example.com/v1?api_key=SRVQKEY
    headers:
      - {name: X-Auth, value: SRVHDR1}
    password: SRVPARTIAL-${env:SUFFIX}
  otlp:
    headers: {X-Auth: SRVMAPHDR, Content-Type: json}
`
	file := `receivers:
  prometheus:
    config:
      scrape_configs:
        - job_name: a
          basic_auth: {username: u, password: SRVPASS1}
        - job_name: b
          authorization: {credentials: F1LECRED}
          bearer_token: F1LETOKEN
exporters:
  otlphttp:
    endpoint: https://user:F1LEURLPASS@collector2.example.com/v1?api_key=F1LEQKEY
    headers:
      - {name: X-Auth, value: F1LEHDR1}
      - {name: X-Other, value: F1LEHDR2}
    password: F1LEPARTIAL-${env:SUFFIX}
  otlp:
    headers: {X-Auth: F1LEMAPHDR, Content-Type: yaml}
`
	out := diffLines(CollectorYAML(file, server, testYAML))
	secrets := []string{"SRVPASS1", "SRVURLPASS", "SRVQKEY", "SRVHDR1", "SRVPARTIAL", "F1LECRED", "F1LETOKEN", "F1LEURLPASS", "F1LEQKEY", "F1LEHDR1", "F1LEHDR2", "F1LEPARTIAL", "SRVMAPHDR", "F1LEMAPHDR"}
	if found := leaked(out, secrets...); len(found) > 0 {
		t.Fatalf("collector YAML diff shows %v:\n%s", found, out)
	}
	for _, s := range []string{`{"authorization":"REDACTED_BY_O2_EXPO`, "collector2.example.com", `Content-Type: server "json", file "yaml"`,
		"spec.yaml.exporters.otlp.headers.X-Auth: differs (secret, not shown)", "spec.yaml.exporters.otlphttp.password: differs (secret, not shown)"} {
		if !strings.Contains(out, s) {
			t.Fatalf("collector YAML diff must still show %q:\n%s", s, out)
		}
	}
	if out := diffLines(CollectorYAML("a: [unclosed\npassword: F1LE", "password: SRV", testYAML)); leaked(out, "F1LE", "SRV") != nil {
		t.Fatalf("YAML that does not parse must be hidden whole: %s", out)
	}
}
