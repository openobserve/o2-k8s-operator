package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func expPtr[T any](v T) *T { return &v }

// expStoredAlert stands in for the server: the payload as JSON plus the fields the server adds and defaults
func expStoredAlert(t *testing.T, payload *AlertPayload) map[string]interface{} {
	t.Helper()
	stored, err := toJSONMap(payload)
	if err != nil {
		t.Fatal(err)
	}
	return expStoredAlertMap(stored)
}

func expStoredAlertMap(stored map[string]interface{}) map[string]interface{} {
	defaults := map[string]interface{}{
		"id": "2abc", "owner": "root@example.com", "updated_at": 1700000000, "last_edited_by": "root@example.com",
		"pending_period_sec": 0, "notify_on_recovery": false, "recovery_destinations": []interface{}{},
		"warning_destinations": []interface{}{}, "keep_firing_for": 0, "suppress_repeats": false,
		"creates_incident": false, "workflows": []interface{}{}, "row_template_type": "String",
	}
	for k, v := range defaults {
		if _, set := stored[k]; !set {
			stored[k] = v
		}
	}
	return stored
}

// expAlertPayload builds the create body of spec, standing a folder name in for its ID so no server is needed
func expAlertPayload(t *testing.T, spec o2operator.OpenObserveAlertSpec) map[string]interface{} {
	t.Helper()
	if spec.FolderName != "" {
		spec.FolderID, spec.FolderName = "id-of-"+spec.FolderName, ""
	}
	payload, err := (&Client{}).buildAlertPayload("org1", &o2operator.OpenObserveAlert{Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	out, err := toJSONMap(payload)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func expRaw(t *testing.T, v interface{}) *runtime.RawExtension {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return &runtime.RawExtension{Raw: raw}
}

func TestAlertExportRoundTripsThroughTheBuilder(t *testing.T) {
	trigger := o2operator.TriggerCondition{Period: 10, Operator: ">=", Threshold: 3, Frequency: 5, FrequencyType: "minutes", Silence: 30, Timezone: "UTC"}
	cases := map[string]o2operator.OpenObserveAlertSpec{
		"sql with every optional setting": {
			Name: "cpu", StreamName: "logs1", StreamType: "logs", Destinations: []string{"d1"}, Description: "high cpu",
			QueryCondition:    o2operator.QueryCondition{Type: "sql", SQL: "SELECT count(*) AS n FROM logs1", VRLFunction: ".a = 1\n."},
			TriggerCondition:  o2operator.TriggerCondition{Period: 10, Operator: ">", Threshold: 5, Frequency: 1, FrequencyType: "minutes", Silence: 5, ToleranceInSecs: expPtr(int64(30)), WarningThreshold: expPtr(int64(2)), NotifyOnWarning: expPtr(false), AlignTime: true},
			ContextAttributes: []o2operator.ContextAttribute{{Name: "a", Key: "a", Value: "1"}, {Name: "b", Key: "b", Value: "2"}},
			RowTemplate:       `{"x": 1}`, RowTemplateType: "Json", TzOffset: expPtr(int32(120)),
			Template: expPtr("tpl"), PendingPeriodSec: expPtr(int64(60)), NotifyOnRecovery: expPtr(true), RecoveryDestinations: &[]string{"d2"},
			KeepFiringFor: expPtr(int64(300)), SuppressRepeats: expPtr(true), WarningDestinations: &[]string{"d3"}, RunbookURL: expPtr("https://example.com/rb"),
			Priority: expPtr(int64(2)), Tags: &[]string{"prod"}, CreatesIncident: expPtr(true), Workflows: &[]string{"w1"}, OncallTeam: expPtr("team1"),
		},
		"custom with conditions and aggregation": {
			Name: "errs", StreamName: "logs1", StreamType: "logs", Destinations: []string{"d1"}, FolderName: "Ops",
			QueryCondition: o2operator.QueryCondition{Type: "custom",
				Conditions:     expRaw(t, map[string]interface{}{"filterType": "group", "logicalOperator": "AND", "conditions": []interface{}{}}),
				Aggregation:    &o2operator.Aggregation{GroupBy: []string{"host"}, Function: "avg", Having: &o2operator.HavingCondition{Column: "took", Operator: ">", Value: 1.5}, WarningValue: expPtr(1.0), MultiAlert: expPtr(true)},
				MultiTimeRange: []o2operator.TimeRangeOffset{{Offset: "1h"}},
			},
			TriggerCondition: trigger,
		},
		"promql with an explicit condition": {
			Name: "p", StreamName: "m1", StreamType: "metrics", Destinations: []string{"d1"},
			QueryCondition: o2operator.QueryCondition{Type: "promql", PromQL: "up == 0",
				PromQLCondition: expRaw(t, map[string]interface{}{"column": "value", "operator": ">=", "value": 1, "ignore_case": false}), PromQLWarningValue: expPtr(0.5), PromQLMultiAlert: expPtr(true)},
			TriggerCondition: o2operator.TriggerCondition{Period: 5, Operator: ">=", Threshold: 1, Frequency: 5, FrequencyType: "cron", Cron: "0 */5 * * * *", Silence: 10},
		},
		"promql rule mode": {
			Name: "r", StreamName: "m1", StreamType: "metrics", Destinations: []string{},
			QueryCondition:   o2operator.QueryCondition{Type: "promql", PromQL: "up == 0", PromQLRuleMode: expPtr(true)},
			TriggerCondition: trigger,
		},
		"slo": {
			Name: "s", StreamName: "m1", StreamType: "metrics", Destinations: []string{"d1"},
			QueryCondition: o2operator.QueryCondition{Type: "slo", SloCondition: &o2operator.SloCondition{SloID: "slo1", Kind: "burn_rate", Operator: ">", Critical: 14.4,
				Warning: expPtr(6.0), LongWindowSecs: expPtr(int64(3600)), ShortWindowSecs: expPtr(int64(300)), MultiAlert: expPtr(true)}},
			TriggerCondition: trigger,
		},
		"real-time": {
			Name: "rt", StreamName: "logs1", StreamType: "logs", Destinations: []string{"d1"}, IsRealTime: true,
			QueryCondition:   o2operator.QueryCondition{Type: "custom", Conditions: expRaw(t, []interface{}{map[string]interface{}{"column": "level", "operator": "=", "value": "error"}})},
			TriggerCondition: o2operator.TriggerCondition{Operator: ">=", Threshold: 1, Silence: 10, FrequencyType: "minutes"},
		},
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) {
			want := expAlertPayload(t, spec)
			stored := map[string]interface{}{}
			for k, v := range want {
				stored[k] = v
			}
			exported, _, err := AlertSpecFromServer(expStoredAlertMap(stored), spec.FolderName)
			if err != nil {
				t.Fatal(err)
			}
			exported.FolderID = spec.FolderID
			got := expAlertPayload(t, exported)
			if !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Fatalf("export then create sends a different alert\n got %s\nwant %s", g, w)
			}
			canon, err := CanonicalAlertSpec(spec)
			if err != nil {
				t.Fatal(err)
			}
			canon.ConfigRef = exported.ConfigRef
			if c, e := expAlertPayload(t, canon), expAlertPayload(t, exported); !reflect.DeepEqual(c, e) {
				t.Fatalf("canonical spec differs from the export")
			}
		})
	}
}

func TestAlertExportLeavesServerDefaultsUnset(t *testing.T) {
	spec := o2operator.OpenObserveAlertSpec{Name: "a", StreamName: "s", StreamType: "logs", QueryCondition: o2operator.QueryCondition{Type: "sql", SQL: "SELECT 1"}}
	payload, _ := (&Client{}).buildAlertPayload("org1", &o2operator.OpenObserveAlert{Spec: spec})
	exported, _, err := AlertSpecFromServer(expStoredAlert(t, payload), "default")
	if err != nil {
		t.Fatal(err)
	}
	if exported.NotifyOnRecovery != nil || exported.PendingPeriodSec != nil || exported.Workflows != nil || exported.FolderName != "" ||
		exported.TzOffset != nil || exported.TriggerCondition.NotifyOnWarning != nil {
		t.Fatalf("server defaults must stay unset so an apply keeps them: %+v", exported)
	}
	if exported.Destinations == nil {
		t.Fatal("destinations must be an empty list, not null")
	}
}

func TestAlertExportRefusesCompositeAndKeepsUndecodableVRL(t *testing.T) {
	_, _, err := AlertSpecFromServer(map[string]interface{}{"name": "c", "query_condition": map[string]interface{}{"type": "composite"}}, "")
	if !errors.Is(err, ErrNotExportable) {
		t.Fatalf("want ErrNotExportable, got %v", err)
	}
	spec, notes, err := AlertSpecFromServer(map[string]interface{}{"name": "v", "query_condition": map[string]interface{}{"type": "sql", "vrl_function": "not base64!"}}, "")
	if err != nil || spec.QueryCondition.VRLFunction != "not base64!" || len(notes) != 1 {
		t.Fatalf("got %q, %v, %v", spec.QueryCondition.VRLFunction, notes, err)
	}
}

func TestDestinationExportNamesAndRedactsSecrets(t *testing.T) {
	stored := map[string]interface{}{
		"name": "hook", "type": "http", "url": "https://user:pw@example.com/in?token=abc&team=x", "method": "post",
		"skip_tls_verify": true, "template": "tpl", "output_format": "json",
		"headers":  map[string]interface{}{"Authorization": "Bearer s3cret", "Content-Type": "application/json"},
		"metadata": map[string]interface{}{"severity": "high", "routing_key": "rk-secret"},
	}
	spec, notes, err := DestinationSpecFromServer(stored, false)
	if err != nil {
		t.Fatal(err)
	}
	secret := map[string]bool{}
	for _, n := range notes {
		if n.Secret {
			secret[strings.Join(n.Path, ".")] = true
		}
	}
	for _, p := range []string{"headers.Authorization", "headers.Content-Type", "metadata.routing_key", "url"} {
		if !secret[p] {
			t.Errorf("%s not marked secret (notes %v)", p, notes)
		}
	}
	if secret["metadata.severity"] {
		t.Error("a plain metadata key was marked secret")
	}
	body := destinationBody(&o2operator.OpenObserveDestination{Spec: spec}, nil)
	if body["url"] != stored["url"] || body["template"] != "tpl" || body["skip_tls_verify"] != true || body["method"] != "post" {
		t.Fatalf("unredacted spec does not round-trip: %v", body)
	}
	RedactDestinationSecrets(&spec, notes)
	out, _ := json.Marshal(spec)
	for _, leak := range []string{"s3cret", "rk-secret", "pw@", "abc"} {
		if strings.Contains(string(out), leak) {
			t.Fatalf("secret %q survived redaction: %s", leak, out)
		}
	}
	if spec.Metadata["severity"] != "high" || !strings.HasPrefix(spec.URL, "https://user:"+SecretPlaceholder+"@example.com/in?") ||
		!strings.Contains(spec.URL, "team=x") || !IsSecretPlaceholder(spec.Headers["Authorization"]) {
		t.Fatalf("redaction changed too much or too little: %+v", spec)
	}
	if got := strings.Join(PlaceholderPaths(spec), " "); got != "spec.headers.Authorization spec.headers.Content-Type spec.metadata.routing_key spec.url" {
		t.Fatalf("placeholder paths = %s", got)
	}
	if got := PlaceholderPaths(o2operator.OpenObserveDestinationSpec{URL: "https://example.com"}); len(got) != 0 {
		t.Fatalf("a spec without placeholders has none: %v", got)
	}
}

func TestDestinationExportKinds(t *testing.T) {
	slack, notes, _ := DestinationSpecFromServer(map[string]interface{}{"name": "s", "type": "http", "url": "https://hooks.slack.com/services/T1/B2/xyz"}, false)
	RedactDestinationSecrets(&slack, notes)
	if slack.URL != "https://hooks.slack.com/"+SecretPlaceholder {
		t.Fatalf("a Slack webhook path is its credential: %s", slack.URL)
	}
	plain, notes, _ := DestinationSpecFromServer(map[string]interface{}{"name": "p", "type": "http", "url": "https://example.com/a/b?team=x"}, false)
	if len(notes) != 0 || plain.URL != "https://example.com/a/b?team=x" {
		t.Fatalf("a URL without credentials must stay as is: %s %v", plain.URL, notes)
	}
	pipe, _, _ := DestinationSpecFromServer(map[string]interface{}{"name": "p", "type": "http", "url": "https://example.com", "destination_type_name": "splunk"}, true)
	if pipe.DestinationTypeName != "splunk" || pipe.Template != "" {
		t.Fatalf("pipeline destination: %+v", pipe)
	}
	email, _, _ := DestinationSpecFromServer(map[string]interface{}{"name": "e", "type": "email", "emails": []interface{}{"a@example.com"}, "template": "t"}, false)
	if email.Type != "email" || len(email.Emails) != 1 || email.URL != "" {
		t.Fatalf("email destination: %+v", email)
	}
	if _, _, err := DestinationSpecFromServer(map[string]interface{}{"name": "x", "type": "slack_app"}, false); !errors.Is(err, ErrNotExportable) {
		t.Fatalf("slack_app must not be exportable, got %v", err)
	}
}

func TestTemplateFunctionFolderExport(t *testing.T) {
	tpl := TemplateSpecFromServer(map[string]interface{}{"name": "t", "title": "T", "body": "{}", "type": "email", "isDefault": true, "kind": "custom", "isPrebuilt": false})
	if tpl.Name != "t" || tpl.Title != "T" || tpl.Type != "email" || !tpl.IsDefault || tpl.Kind != nil {
		t.Fatalf("template: %+v", tpl)
	}
	content := TemplateSpecFromServer(map[string]interface{}{"name": "c", "kind": "content"})
	if content.Type != "http" || content.Kind == nil || *content.Kind != "content" {
		t.Fatalf("content template: %+v", content)
	}
	for _, sys := range []map[string]interface{}{{"name": "x", "isPrebuilt": true}, {"name": "prebuilt_slack"}, {"name": "o2_default_content"}} {
		if !IsSystemTemplate(sys) {
			t.Fatalf("system template %v not detected", sys)
		}
	}
	if IsSystemTemplate(map[string]interface{}{"name": "team_default"}) {
		t.Fatal("a user template was taken for a system one")
	}
	fn := FunctionSpecFromServer(map[string]interface{}{"name": "f", "function": ".a=1", "numArgs": float64(1), "params": "row", "transType": float64(1)})
	payload := (&Client{}).buildFunctionPayload(&o2operator.OpenObserveFunction{Spec: fn})
	if payload.Name != "f" || payload.Function != ".a=1" || payload.NumArgs != 1 || payload.Params != "row" || payload.TransType != 1 {
		t.Fatalf("function payload: %+v", payload)
	}
	icon := "🚨"
	folder := FolderSpecFromServer(FolderResponse{FolderID: "1", Name: "Ops", Description: "d", Icon: &icon}, "alerts")
	if folder.Type != "alerts" || folder.Name != "Ops" || folder.Description != "d" || *folder.Icon != icon {
		t.Fatalf("folder: %+v", folder)
	}
}

func TestDashboardExportRoundTrip(t *testing.T) {
	body := `{"version":8,"hash":"h1","v8":{"dashboardId":"d1","title":"Overview","description":"desc","owner":"me","created":"2024",
		"version":8,"tabs":[{"tabId":"default","panels":[{"id":"p1"}]}],"variables":{"list":[]}}}`
	dash, hash, err := DashboardFromEnvelope([]byte(body))
	if err != nil || hash != "h1" {
		t.Fatalf("envelope: %v %q", err, hash)
	}
	spec, err := DashboardSpecFromServer(dash, "Team")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Title != "Overview" || spec.Description != "desc" || spec.FolderName != "Team" {
		t.Fatalf("spec: %+v", spec)
	}
	var inner map[string]interface{}
	_ = json.Unmarshal(spec.Dashboard.Raw, &inner)
	for _, k := range []string{"dashboardId", "owner", "created", "title"} {
		if _, ok := inner[k]; ok {
			t.Fatalf("server field %s kept in spec.dashboard", k)
		}
	}
	if inner["version"] != float64(8) || inner["tabs"] == nil {
		t.Fatalf("dashboard content lost: %v", inner)
	}

	var posted map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &posted)
		_, _ = io.WriteString(w, `{"v8":{"dashboardId":"d2","title":"Overview"},"version":8}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "u", "p", "", true)
	if _, err := c.CreateDashboard(context.Background(), "org1", "f1", &o2operator.OpenObserveDashboard{Spec: spec}); err != nil {
		t.Fatal(err)
	}
	for k, v := range dash {
		if k == "dashboardId" || k == "owner" || k == "created" {
			continue
		}
		if !reflect.DeepEqual(posted[k], v) {
			t.Fatalf("create sent %s = %v, the server had %v", k, posted[k], v)
		}
	}
}

// expStoredPipeline stands in for the server: the builder's payload as JSON
func expStoredPipeline(t *testing.T, spec o2operator.OpenObservePipelineSpec) map[string]interface{} {
	t.Helper()
	payload := (&Client{}).buildPipelinePayload("org1", &o2operator.OpenObservePipeline{Spec: spec})
	out, err := toJSONMap(payload)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPipelineExportRoundTrip(t *testing.T) {
	realtime := o2operator.OpenObservePipelineSpec{
		Name: "route", Description: "d", Enabled: false,
		Source: o2operator.PipelineSource{StreamName: "in", StreamType: "logs", SourceType: "realtime"},
		Nodes: []o2operator.PipelineNode{
			{ID: "c1", Type: "condition", Name: "errors", Config: expRaw(t, map[string]interface{}{"conditions": []interface{}{map[string]interface{}{"column": "level", "operator": "=", "value": "error"}}})},
			{ID: "f1", Type: "function", Name: "fn", Config: expRaw(t, map[string]interface{}{"function": "my_fn", "after_flatten": true})},
			{ID: "out", Type: "stream", Name: "out", Config: expRaw(t, map[string]interface{}{"stream_name": "errs", "stream_type": "logs"})},
		},
		Edges: []o2operator.PipelineEdge{{Source: "c1", Target: "f1"}, {Source: "f1", Target: "out"}},
	}
	scheduled := o2operator.OpenObservePipelineSpec{
		Name: "sched", Enabled: true,
		Source: o2operator.PipelineSource{StreamType: "logs", SourceType: "scheduled"},
		Nodes: []o2operator.PipelineNode{
			{ID: "q", Type: "query", Name: "Query", Config: expRaw(t, map[string]interface{}{
				"stream_type":       "logs",
				"query_condition":   map[string]interface{}{"type": "sql", "sql": "SELECT * FROM in"},
				"trigger_condition": map[string]interface{}{"period": 5, "frequency": 5, "frequency_type": "minutes", "operator": ">=", "threshold": 0, "silence": 0},
			})},
			{ID: "out", Type: "stream", Name: "out", Config: expRaw(t, map[string]interface{}{"stream_name": "agg", "stream_type": "logs"})},
		},
		Edges: []o2operator.PipelineEdge{{Source: "q", Target: "out"}},
	}
	for name, spec := range map[string]o2operator.OpenObservePipelineSpec{"realtime": realtime, "scheduled": scheduled} {
		t.Run(name, func(t *testing.T) {
			stored := expStoredPipeline(t, spec)
			exported, _, err := PipelineSpecFromServer(stored)
			if err != nil {
				t.Fatal(err)
			}
			want, err := PipelineComparable(spec)
			if err != nil {
				t.Fatal(err)
			}
			got, err := PipelineComparable(exported)
			if err != nil {
				t.Fatal(err)
			}
			expStripPositions(got)
			// The server adds condition IDs and function defaults, so a spec matches when its values are all present.
			if !expSubset(want, got) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Fatalf("exported pipeline compares different\n got %s\nwant %s", g, w)
			}
			again := expStoredPipeline(t, exported)
			if !reflect.DeepEqual(again["source"], stored["source"]) || len(again["nodes"].([]interface{})) != len(stored["nodes"].([]interface{})) {
				t.Fatalf("recreating the export sends a different source or node count:\n%v\n%v", again["source"], stored["source"])
			}
		})
	}
}

// expStripPositions drops what an export adds that a hand-written spec leaves to the builder
func expStripPositions(cmp map[string]interface{}) {
	for _, n := range cmp["nodes"].(map[string]interface{}) {
		delete(n.(map[string]interface{}), "position")
		delete(n.(map[string]interface{}), "ioType")
	}
}

// expSubset reports whether every value want sets is in got, with lists matched item by item
func expSubset(want, got interface{}) bool {
	switch w := want.(type) {
	case map[string]interface{}:
		g, ok := got.(map[string]interface{})
		if !ok {
			return false
		}
		for k, v := range w {
			if !expSubset(v, g[k]) {
				return false
			}
		}
		return true
	case []interface{}:
		g, ok := got.([]interface{})
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !expSubset(w[i], g[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, got)
}

func TestListHelpersAcceptArraysAndWrappedLists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/o/alerts/templates":
			_, _ = io.WriteString(w, `[{"name":"t1"}]`)
		case "/api/o/functions":
			_, _ = io.WriteString(w, `{"list":[{"name":"f1"},{"name":"f2"}]}`)
		case "/api/o/alerts/destinations":
			_, _ = io.WriteString(w, `[{"name":"`+r.URL.Query().Get("module")+`"}]`)
		default:
			http.Error(w, `{"code":404}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	if l, err := c.ListTemplatesRaw(ctx, "o"); err != nil || len(l) != 1 {
		t.Fatalf("templates: %v %v", l, err)
	}
	if l, err := c.ListFunctionsRaw(ctx, "o"); err != nil || len(l) != 2 {
		t.Fatalf("functions: %v %v", l, err)
	}
	if l, err := c.ListDestinationsRaw(ctx, "o", "pipeline"); err != nil || l[0]["name"] != "pipeline" {
		t.Fatalf("destinations: %v %v", l, err)
	}
	if d, _, err := c.GetDashboardRaw(ctx, "o", "missing"); err != nil || d != nil {
		t.Fatalf("a missing dashboard is nil, got %v %v", d, err)
	}
}
