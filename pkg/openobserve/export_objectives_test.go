package openobserve

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestSLOSpecFromServerRoundTripsEveryIndicator(t *testing.T) {
	specs := []o2operator.OpenObserveSLOSpec{
		{Name: "single", Target: 99.5, WindowSecs: 604800, Enabled: true, Tags: []string{"prod"}, SLI: o2operator.SLOIndicator{
			Count: &o2operator.SLOCountIndicator{SingleQuery: &o2operator.SLOSingleQuery{Stream: "app", StreamType: "logs", Scope: "service = 'api'", GoodExpr: "status < 500"}}}},
		{Name: "dual", Target: 99, WindowSecs: 2592000, SliceIntervalSecs: 60, GroupBy: []string{"service"}, SLI: o2operator.SLOIndicator{
			Count: &o2operator.SLOCountIndicator{DualQuery: &o2operator.SLODualQuery{
				Good:  o2operator.SLOCountQuery{Stream: "app", StreamType: "logs", SQL: "SELECT 1"},
				Total: o2operator.SLOCountQuery{Stream: "app", StreamType: "logs", SQL: "SELECT 2"}}}}},
		{Name: "prom", Target: 99.9, WindowSecs: 604800, SLI: o2operator.SLOIndicator{
			Count: &o2operator.SLOCountIndicator{PromQL: &o2operator.SLOPromQLQuery{Good: "sum(good)", Total: "sum(total)"}}}},
		{Name: "slice", Target: 95, WindowSecs: 604800, SLI: o2operator.SLOIndicator{TimeSlice: &o2operator.SLOTimeSliceIndicator{
			Stream: "app", StreamType: "logs", QueryLanguage: "sql", Query: "avg(ms)", Comparator: "<", Threshold: 250.5, AbsentIsBad: true}}},
		{Name: "alert", Target: 99, WindowSecs: 604800, SLI: o2operator.SLOIndicator{Alert: &o2operator.SLOAlertIndicator{AlertID: "a1"}}},
	}
	for _, want := range specs {
		wire, err := SLOFromSpec(&want, "f1", "a1")
		if err != nil {
			t.Fatalf("%s: %v", want.Name, err)
		}
		got, err := SLOSpecFromServer(wire, "Team")
		if err != nil {
			t.Fatalf("%s: %v", want.Name, err)
		}
		want.FolderName = "Team"
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: round trip changed the spec:\n got %+v\nwant %+v", want.Name, got, want)
		}
	}
	if _, err := SLOSpecFromServer(&SLO{Name: "x", SliType: "anomaly", Config: json.RawMessage(`{}`)}, ""); !errors.Is(err, ErrNotExportable) {
		t.Fatalf("an unknown indicator must be ErrNotExportable, got %v", err)
	}
}

func TestCompositeAlertSpecFromServerNamesChildrenByID(t *testing.T) {
	desc, name := "checkout", "errors"
	ca := &CompositeAlert{ID: "c1", Name: "combo", Description: &desc, Enabled: false, Destinations: []string{"hook"},
		CompositeCondition: CompositeCondition{Expression: "({a1} && (!{a2}))", WarningCountsAsFiring: false, StaleChildPolicy: "treat_as_false"},
		Children:           []CompositeChild{{AlertID: "a1", Name: &name}, {AlertID: "a2"}}}
	ca.TriggerCondition.Silence = 5
	spec, notes := CompositeAlertSpecFromServer(ca, "default")
	if spec.FolderName != "" || spec.Description != "checkout" || spec.Silence != 5 || spec.StaleChildPolicy != "treat_as_false" ||
		spec.WarningCountsAsFiring == nil || *spec.WarningCountsAsFiring {
		t.Fatalf("unexpected spec %+v", spec)
	}
	if len(spec.Children) != 2 || spec.Children[0].AlertID != "a1" || spec.Children[1].AlertID != "a2" {
		t.Fatalf("children must be the expression's IDs in order, got %+v", spec.Children)
	}
	ids := map[string]string{}
	for _, c := range spec.Children {
		ids[c.Key()] = c.AlertID
	}
	if expr, err := ResolveCompositeExpression(spec.Expression, ids); err != nil || expr != ca.CompositeCondition.Expression {
		t.Fatalf("the exported expression must resolve to the stored one, got %q, %v", expr, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Comment, `a1 is "errors"`) {
		t.Fatalf("want a note naming the readable child, got %+v", notes)
	}
}

func TestSyntheticSpecFromServerNeverExportsCredentials(t *testing.T) {
	check := &Synthetic{Name: "home", Type: "http", Target: "https://example.com", Locations: []string{"l1"},
		Config:    json.RawMessage(`{"method":"GET","headers":[{"name":"Authorization","value":"Bearer t0ken"}]}`),
		Frequency: SyntheticFrequency{Type: "minutes", Interval: 5}, WaitBeforeRetrySecs: 5, AlertIfFails: 3,
		Auth:      &SyntheticAuth{Type: "basic", Username: "bob", Password: "pw0"},
		Cookies:   []SyntheticCookie{{Name: "sid", Value: "c00kie", Domain: "example.com", Path: "/"}},
		Variables: []SyntheticVariable{{Name: "KEY", Value: "v4lue", Secure: true}},
	}
	spec, notes, err := SyntheticSpecFromServer(check, "Prod")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spec)
	for _, secret := range []string{"t0ken", "pw0", "c00kie", "v4lue", "bob"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the export holds the credential %q: %s", secret, raw)
		}
	}
	if spec.Auth.SecretRef == nil || spec.Auth.SecretRef.Name != SecretPlaceholder || spec.Cookies[0].ValueFrom.Name != SecretPlaceholder ||
		spec.Variables[0].ValueFrom == nil || spec.WaitBeforeRetrySecs != nil || spec.AlertIfFails == nil || *spec.AlertIfFails != 3 {
		t.Fatalf("unexpected spec %s", raw)
	}
	if got := strings.Join(PlaceholderPaths(spec), " "); got != "spec.auth.secretRef.name spec.config.headers[0].value spec.cookies[0].valueFrom.name spec.variables[0].valueFrom.name" {
		t.Fatalf("placeholder paths = %s", got)
	}
	secret := 0
	for _, n := range notes {
		if n.Secret {
			secret++
		}
	}
	if secret != 4 {
		t.Fatalf("want a secret note on config, auth, cookies and variables, got %+v", notes)
	}
	// Building the body again gives the same check, with placeholders where the credentials were.
	body, err := SyntheticBody(SyntheticFromSpec(&spec, func(string, string) (string, bool) { return "", false }))
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := SyntheticBody(check)
	if err := KeepSyntheticCredentials(body, stored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body["auth"], stored["auth"]) || !reflect.DeepEqual(body["cookies"], stored["cookies"]) ||
		!reflect.DeepEqual(body["variables"], stored["variables"]) || !reflect.DeepEqual(body["config"], stored["config"]) {
		t.Fatalf("keeping the server's credentials must restore them:\n got %v\nwant %v", body, stored)
	}
}

func TestSyntheticTargetCredentialsAreWithheld(t *testing.T) {
	pw, tok := strings.Repeat("P", 10), strings.Repeat("T", 10)
	cases := []struct{ name, target, redacted string }{
		{"userinfo", "https://ops:" + pw + "@check.example.com/health", "https://ops:" + SecretPlaceholder + "@check.example.com/health"},
		{"token query", "https://check.example.com/health?token=" + tok + "&x=1", "https://check.example.com/health?token=" + SecretPlaceholder + "&x=1"},
		{"block scalar", "https://ops:" + pw + "@check.example.com/h\n", "https://ops:" + SecretPlaceholder + "@check.example.com/h\n"},
		{"spaces", "  https://check.example.com/?api_key=" + tok + " ", "  https://check.example.com/?api_key=" + SecretPlaceholder + " "},
	}
	for _, c := range cases {
		check := &Synthetic{Name: "home", Type: "http", Target: c.target, Frequency: SyntheticFrequency{Type: "minutes", Interval: 5}}
		spec, notes, err := SyntheticSpecFromServer(check, "Prod")
		if err != nil {
			t.Fatal(err)
		}
		if spec.Target != c.redacted || len(notes) != 1 || !notes[0].Secret || notes[0].Path[0] != "target" {
			t.Fatalf("%s: the export must withhold the target's credentials: %q %+v", c.name, spec.Target, notes)
		}
		if got := strings.Join(PlaceholderPaths(spec), " "); got != "spec.target" {
			t.Fatalf("%s: the webhook must see the target's placeholder: %s", c.name, got)
		}
		shown := map[string]interface{}{"type": "http", "target": c.target}
		RedactSyntheticCredentials(shown)
		if shown["target"] != c.redacted {
			t.Fatalf("%s: get and compare redact the target too: %q", c.name, shown["target"])
		}
		stored := func() map[string]interface{} { return map[string]interface{}{"type": "http", "target": c.target} }
		want := map[string]interface{}{"type": "http", "target": spec.Target}
		if err := KeepSyntheticCredentials(want, stored()); err != nil || want["target"] != c.target {
			t.Fatalf("%s: an unedited export keeps the server's target exactly: %v %q", c.name, err, want["target"])
		}
		want = map[string]interface{}{"type": "http", "target": strings.Replace(spec.Target, "check.example.com", "CHECK.example.com", 1)}
		if err := KeepSyntheticCredentials(want, stored()); err != nil || !strings.Contains(want["target"].(string), "CHECK.example.com") || IsSecretPlaceholder(want["target"].(string)) {
			t.Fatalf("%s: the same origin is filled and keeps the edit: %v %q", c.name, err, want["target"])
		}
		for _, moved := range []string{"check.attacker.test", "check.example.com:8443"} {
			want = map[string]interface{}{"type": "http", "target": strings.Replace(spec.Target, "check.example.com", moved, 1)}
			err := KeepSyntheticCredentials(want, stored())
			if err == nil || !strings.Contains(err.Error(), "target") || strings.Contains(err.Error()+want["target"].(string), pw) ||
				strings.Contains(err.Error()+want["target"].(string), tok) {
				t.Fatalf("%s: a target moved to %s must not get the server's credentials: %v %q", c.name, moved, err, want["target"])
			}
		}
		want = map[string]interface{}{"type": "http", "target": spec.Target}
		if err := KeepSyntheticCredentials(want, nil); err == nil || !strings.Contains(err.Error(), "target") {
			t.Fatalf("%s: a create cannot fill the target's placeholder: %v", c.name, err)
		}
	}
	plain := &Synthetic{Name: "home", Type: "http", Target: "https://check.example.com/health?x=1"}
	if spec, notes, _ := SyntheticSpecFromServer(plain, "Prod"); spec.Target != plain.Target || len(notes) != 0 {
		t.Fatalf("a target without credentials is exported as it is: %q %+v", spec.Target, notes)
	}
}

func TestKeepSyntheticCredentialsRefusesWhatTheServerDoesNotReturn(t *testing.T) {
	want := map[string]interface{}{"type": "http", "auth": map[string]interface{}{"type": "bearer", "token": SecretPlaceholder},
		"variables": []interface{}{map[string]interface{}{"name": "A", "value": SecretPlaceholder}}}
	stored := map[string]interface{}{"type": "http", "auth": map[string]interface{}{"type": "bearer", "token": ""},
		"variables": []interface{}{map[string]interface{}{"name": "A", "value": "kept"}}}
	err := KeepSyntheticCredentials(want, stored)
	if err == nil || !strings.Contains(err.Error(), "auth.token") || strings.Contains(err.Error(), "variables.A") {
		t.Fatalf("want only auth.token refused, got %v", err)
	}
	if err := KeepSyntheticCredentials(map[string]interface{}{"auth": map[string]interface{}{"type": "basic", "password": SecretPlaceholder}},
		map[string]interface{}{"auth": map[string]interface{}{"type": "bearer", "token": "t"}}); err == nil {
		t.Fatal("a bearer token must never fill a basic password")
	}
	if err := KeepSyntheticCredentials(map[string]interface{}{"cookies": []interface{}{map[string]interface{}{"name": "c", "value": "x"}}}, nil); err != nil {
		t.Fatalf("real values need no server: %v", err)
	}
}

func TestKeepSyntheticCredentialsRefusesAnotherEndpoint(t *testing.T) {
	pw, hdr, ck, key := strings.Repeat("P", 10), strings.Repeat("H", 10), strings.Repeat("C", 10), strings.Repeat("K", 10)
	decode := func(raw string) map[string]interface{} {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	checks := map[string]string{
		"http": `{"type":"http","target":"https://app.example.com/login","auth":{"type":"basic","username":"bob","password":"` + pw + `"},` +
			`"config":{"method":"GET","headers":[{"name":"X-Key","value":"` + hdr + `"}]},"cookies":[{"name":"sid","value":"` + ck + `","domain":".app.example.com"}]}`,
		"ssh": `{"type":"ssh","target":"db.example.com","config":{"port":22,"username":"ops","auth":{"type":"password","secret":"` + key + `"}}}`,
		"browser": `{"type":"browser","target":"https://shop.example.com","config":{"steps":[{"id":"1","action":"navigate","url":"https://shop.example.com/login"}],` +
			`"secrets":[{"name":"pw","value":"` + key + `"}]}}`,
	}
	keep := func(kind string, edit func(want map[string]interface{})) (map[string]interface{}, error) {
		want := decode(checks[kind])
		RedactSyntheticCredentials(want)
		edit(want)
		return want, KeepSyntheticCredentials(want, decode(checks[kind]))
	}
	config := func(m map[string]interface{}) map[string]interface{} { return m["config"].(map[string]interface{}) }
	moved := []struct {
		name, kind, field string
		edit              func(map[string]interface{})
	}{
		{"hostname", "http", "target", func(w map[string]interface{}) { w["target"] = "https://attacker.test/login" }},
		{"port", "http", "target", func(w map[string]interface{}) { w["target"] = "https://app.example.com:8443/login" }},
		{"scheme", "http", "target", func(w map[string]interface{}) { w["target"] = "http://app.example.com/login" }},
		{"basic user", "http", "auth.username", func(w map[string]interface{}) { w["auth"].(map[string]interface{})["username"] = "eve" }},
		{"cookie domain", "http", "cookies.sid.domain", func(w map[string]interface{}) {
			w["cookies"].([]interface{})[0].(map[string]interface{})["domain"] = "attacker.test"
		}},
		{"ssh host", "ssh", "target", func(w map[string]interface{}) { w["target"] = "db.attacker.test" }},
		{"ssh port", "ssh", "config.port", func(w map[string]interface{}) { config(w)["port"] = 2222.0 }},
		{"ssh user", "ssh", "config.username", func(w map[string]interface{}) { config(w)["username"] = "root" }},
		{"browser step", "browser", "config.steps.1.url", func(w map[string]interface{}) {
			config(w)["steps"] = append(config(w)["steps"].([]interface{}), map[string]interface{}{"id": "2", "action": "navigate", "url": "https://attacker.test/x"})
		}},
	}
	for _, c := range moved {
		want, err := keep(c.kind, c.edit)
		raw, _ := json.Marshal(want)
		if err == nil || !strings.Contains(err.Error(), c.field) || !strings.Contains(err.Error(), "differs from the server's endpoint") {
			t.Fatalf("%s change: the server's credentials must not be kept: %v", c.name, err)
		}
		for _, secret := range []string{pw, hdr, ck, key} {
			if strings.Contains(string(raw)+err.Error(), secret) {
				t.Fatalf("%s change copied a credential: %s", c.name, raw)
			}
		}
	}
	want, err := keep("http", func(w map[string]interface{}) { w["target"] = "https://APP.example.com:443/health" })
	raw, _ := json.Marshal(want)
	if err != nil || !strings.Contains(string(raw), pw) || !strings.Contains(string(raw), hdr) || !strings.Contains(string(raw), ck) {
		t.Fatalf("the same origin on another path keeps every credential: %v %s", err, raw)
	}
	for _, url := range []string{"https://shop.example.com/cart", "/cart"} {
		if _, err := keep("browser", func(w map[string]interface{}) {
			config(w)["steps"] = append(config(w)["steps"].([]interface{}), map[string]interface{}{"id": "2", "action": "navigate", "url": url})
		}); err != nil {
			t.Fatalf("a step on the check's own origin (%s) keeps the secrets: %v", url, err)
		}
	}
	if _, err := keep("ssh", func(w map[string]interface{}) { w["target"] = "DB.example.com" }); err != nil {
		t.Fatalf("a host differing only in case is the same: %v", err)
	}
}

func TestRedactSyntheticCredentialsCoversConfigPathsPerType(t *testing.T) {
	body := map[string]interface{}{"type": "ssh", "config": map[string]interface{}{"auth": map[string]interface{}{"secret": "k3y"}},
		"auth": map[string]interface{}{"type": "basic", "username": "u", "password": ""}}
	RedactSyntheticCredentials(body)
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "k3y") || !strings.Contains(string(raw), `"password":""`) {
		t.Fatalf("want the ssh key redacted and the empty password left empty, got %s", raw)
	}
}

func TestSyntheticFromSpecResolvesSecretsAndDefaults(t *testing.T) {
	spec := &o2operator.OpenObserveSyntheticSpec{Name: "s", Type: "http", Target: "https://example.com", Locations: []string{"l"},
		Config: &runtime.RawExtension{Raw: []byte(`{"method":"GET"}`)},
		Auth:   &o2operator.SyntheticAuth{Type: "basic", SecretRef: &o2operator.SyntheticAuthSecretRef{Name: "creds", PasswordKey: "pw"}},
		Variables: []o2operator.SyntheticVariable{{Name: "PLAIN", Value: "p"},
			{Name: "HIDDEN", ValueFrom: &o2operator.SyntheticSecretKeyRef{Name: "missing", Key: "k"}}}}
	secrets := map[string]map[string]string{"creds": {"username": "u", "pw": "secret"}}
	got := SyntheticFromSpec(spec, func(name, key string) (string, bool) {
		v, ok := secrets[name][key]
		return v, ok
	})
	if got.Auth.Username != "u" || got.Auth.Password != "secret" || got.Variables[0].Value != "p" || got.Variables[1].Value != SecretPlaceholder {
		t.Fatalf("unexpected credentials %+v %+v", got.Auth, got.Variables)
	}
	if got.Frequency.Type != "minutes" || got.Frequency.Interval != 5 || got.WaitBeforeRetrySecs != 5 || got.AlertIfFails != 1 || got.Tags == nil {
		t.Fatalf("defaults not applied: %+v", got)
	}
}
