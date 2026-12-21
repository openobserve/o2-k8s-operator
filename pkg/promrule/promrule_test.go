package promrule

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"":      0,
		"0":     0,
		"30s":   30 * time.Second,
		"5m":    5 * time.Minute,
		"1h30m": 90 * time.Minute,
		"500ms": 500 * time.Millisecond,
		"1d":    24 * time.Hour,
		"2w":    14 * 24 * time.Hour,
		"1y":    365 * 24 * time.Hour,
	}
	for in, want := range cases {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"5", "m", "5x", "1m5h", "-1m", "9999999999y"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) succeeded; want error", bad)
		}
	}
}

func TestRewriteTemplate(t *testing.T) {
	cases := []struct {
		in, want string
		warnings int
	}{
		{"{{ $labels.host_name }} is down", "{host_name} is down", 0},
		{"{{$labels.host_name}}", "{host_name}", 0},
		{"{{- .Labels.job -}}", "{job}", 0},
		{`{{ index $labels "pod" }}`, "{pod}", 0},
		{"{{ $labels.alertname }}", "{alert_name}", 0},
		{"value {{ $value }} / {{ .Value }}", "value {value} / {value}", 0},
		{"{{ $externalLabels.cluster }}", "{cluster}", 0},
		{"{{ $value | humanizePercentage }}", "{value}", 1},
		{"{{ if gt $value 1.0 }}high{{ end }}", "{{ if gt $value 1.0 }}high{{ end }}", 2},
		{"up={value:4}", "up={value:4}", 0},
		{`{"host":"{{ $labels.host_name }}"}`, `{"host":"{host_name}"}`, 0},
	}
	for _, c := range cases {
		got, warnings := RewriteTemplate("summary", c.in)
		if got != c.want || len(warnings) != c.warnings {
			t.Errorf("RewriteTemplate(%q) = %q, %d warnings %v; want %q, %d", c.in, got, len(warnings), warnings, c.want, c.warnings)
		}
	}
}

func TestMetricCandidates(t *testing.T) {
	cases := map[string][]string{
		"min by (host_name) (zo_node_up) < 1": {"zo_node_up"},
		"vector(1)":                           nil,
		`absent(up{job="api"})`:               {"up"},
		"sum(rate(http_errors_total[5m])) / sum(rate(http_requests_total[5m])) > 0.05": {"http_errors_total", "http_requests_total"},
		"foo > on(instance) group_left(team) bar":                                      {"foo", "bar"},
		"a > ignoring(job) b":                                 {"a", "b"},
		`{__name__="node_load1", instance="x"} > 4`:           {"node_load1"},
		`up{job="a{b}"} == 0 and up offset 5m == 1`:           {"up"},
		"instance:cpu:ratio > bool 0.9":                       {"instance:cpu:ratio"},
		"topk(3, sum without (pod) (container_memory_bytes))": {"container_memory_bytes"},
		"time() - process_start_time_seconds > 86400":         {"process_start_time_seconds"},
		`count(kube_pod_info{node=~"n.*"}) by (node) > 110`:   {"kube_pod_info"},
	}
	for expr, want := range cases {
		if got := MetricCandidates(expr); !reflect.DeepEqual(got, want) {
			t.Errorf("MetricCandidates(%q) = %v; want %v", expr, got, want)
		}
	}
}

func TestResolveStream(t *testing.T) {
	streams := []string{"zeta", "alpha", "zo_node_up"}
	if got := ResolveStream([]string{"missing", "zo_node_up"}, streams); got != "zo_node_up" {
		t.Errorf("got %q; want first existing candidate", got)
	}
	if got := ResolveStream(nil, streams); got != "alpha" {
		t.Errorf("got %q; want the smallest stream as a stable anchor", got)
	}
	if got := ResolveStream([]string{"x"}, nil); got != "" {
		t.Errorf("got %q; want empty when the org has no metrics streams", got)
	}
}

func baselineGroups() []RuleGroup {
	return []RuleGroup{{
		Name:     "vanilla-baseline",
		Interval: "1m",
		Rules: []Rule{{
			Alert: "VanillaNodeDown",
			Expr:  "min by (host_name) (zo_node_up) < 1",
			For:   "2m",
			Annotations: map[string]string{
				"summary":     "Open Observe {{ $labels.host_name }} is down.",
				"description": "Open Observe {{ $labels.host_name }} has been down for 2 minutes.",
				"runbook_url": "https://runbooks.example.com/o2-node-down",
			},
			Labels: map[string]string{"severity": "critical", "alert_group": "Open Observe Platform"},
		}},
	}}
}

func TestTranslateBaseline(t *testing.T) {
	src := Source{Namespace: "observability", Name: "vanilla-baseline"}
	res := Translate(src, baselineGroups(), Options{Destinations: []string{"dest"}, Enabled: true, PerSeries: true})
	if len(res.Failures) != 0 || len(res.Alerts) != 1 {
		t.Fatalf("failures %v, alerts %d", res.Failures, len(res.Alerts))
	}
	p := res.Alerts[0].Payload
	if p.QueryCondition.PromQL != "min by (host_name) (zo_node_up) < 1" {
		t.Errorf("expr must be sent unchanged, got %q", p.QueryCondition.PromQL)
	}
	if c := p.QueryCondition.PromQLCondition; c == nil || c.Operator != ">=" || c.Value != FireForEverySeries {
		t.Errorf("condition must accept every finite value, got %+v", c)
	}
	if !p.QueryCondition.MultiAlert || p.TriggerCondition.Threshold != 1 || p.TriggerCondition.Operator != ">=" {
		t.Errorf("per-series any-series gate expected, got %+v %+v", p.QueryCondition, p.TriggerCondition)
	}
	if p.PendingPeriodSec != 120 || p.TriggerCondition.Frequency != 1 || p.TriggerCondition.Period != 1 {
		t.Errorf("for/interval/period mapped wrong: %d %d %d", p.PendingPeriodSec, p.TriggerCondition.Frequency, p.TriggerCondition.Period)
	}
	if p.RowTemplate != "Open Observe {host_name} is down." {
		t.Errorf("row template %q", p.RowTemplate)
	}
	if p.RunbookURL != "https://runbooks.example.com/o2-node-down" || p.ContextAttributes["runbook_url"] == "" {
		t.Errorf("runbook_url must map to the field and context, got %q %v", p.RunbookURL, p.ContextAttributes)
	}
	if p.Priority == nil || *p.Priority != 1 {
		t.Errorf("severity critical must map to priority 1, got %v", p.Priority)
	}
	if p.ContextAttributes["prometheus_rule"] != "observability/vanilla-baseline" || p.ContextAttributes["severity"] != "critical" {
		t.Errorf("context attributes %v", p.ContextAttributes)
	}
	if !reflect.DeepEqual(p.Tags, []string{"alert_group:open_observe_platform"}) {
		t.Errorf("label tags %v", p.Tags)
	}
	if len(res.RuleKeys) != 1 || res.RuleKeys[0] != res.Alerts[0].Key {
		t.Errorf("rule keys %v", res.RuleKeys)
	}
}

func TestTranslateEdgeCases(t *testing.T) {
	src := Source{Namespace: "ns", Name: "r"}
	groups := []RuleGroup{{
		Name:        "g",
		Interval:    "90s",
		QueryOffset: "1m",
		Rules: []Rule{
			{Record: "job:up:sum", Expr: "sum(up) by (job)"},
			{Alert: "Bad For", Expr: "up == 0", For: "five minutes"},
			{Alert: "a/b:c", Expr: "vector(1)", KeepFiringFor: "48h",
				Annotations: map[string]string{"summary": "{{ $value | humanize }}", "runbook_url": "https://x/{{ $labels.job }}"},
				Labels:      map[string]string{"severity": "page"}},
			{Alert: "a/b:c", Expr: "vector(2)"},
		},
	}}
	res := Translate(src, groups, Options{PerSeries: true})
	if res.RecordingRules != 1 {
		t.Errorf("recording rules %d", res.RecordingRules)
	}
	if len(res.Failures) != 1 || res.Failures[0].Alert != "Bad For" || res.Failures[0].Key == "" {
		t.Errorf("failures %v", res.Failures)
	}
	if len(res.RuleKeys) != 3 {
		t.Errorf("a failed rule must still report its key, got %v", res.RuleKeys)
	}
	if len(res.Alerts) != 2 || res.Alerts[0].Key == res.Alerts[1].Key {
		t.Fatalf("two rules sharing a name need distinct keys: %+v", res.Alerts)
	}
	p := res.Alerts[0].Payload
	if p.Name != "a_b_c" || p.KeepFiringFor != 86400 || p.TriggerCondition.Frequency != 2 || p.RunbookURL != "" || p.Priority != nil {
		t.Errorf("payload %+v", p)
	}
	all := ""
	for _, w := range res.Warnings {
		all += w.Message + "\n"
	}
	for _, want := range []string{"query_offset", "clamped", "rejects", "humanize", "runbook_url", "no priority mapping"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing warning about %q in:\n%s", want, all)
		}
	}
}

func TestRuleKeysDoNotCollide(t *testing.T) {
	src := Source{Namespace: "ns", Name: "r"}
	if RuleKey(src, "a/b", "c", 0) == RuleKey(src, "a", "b/c", 0) {
		t.Errorf("separator collision in rule keys")
	}
	groups := []RuleGroup{
		{Name: "g", Rules: []Rule{{Alert: "A", Expr: "up"}}},
		{Name: "g", Rules: []Rule{{Alert: "A", Expr: "up"}}},
	}
	res := Translate(src, groups, Options{})
	if len(res.Alerts) != 2 || res.Alerts[0].Key == res.Alerts[1].Key {
		t.Errorf("two groups sharing a name must not share keys")
	}
}

func TestNamesAndTagsMatchServerRules(t *testing.T) {
	r := Rule{Alert: "a\u00a0b\vc", Expr: "up", Labels: map[string]string{"_team": "x", "alert_group": strings.Repeat("y", 300)}}
	res := Translate(Source{Name: "r"}, []RuleGroup{{Name: "g", Rules: []Rule{r}}}, Options{TagLabels: []string{"_team", "alert_group"}})
	if p := res.Alerts[0].Payload; p.Name != "a_b_c" || len(p.Tags) != 0 {
		t.Errorf("unicode whitespace or invalid label tags leaked: %q %v", p.Name, p.Tags)
	}
	many := make([]string, 60)
	for i := range many {
		many[i] = fmt.Sprintf("t%d", i)
	}
	g := []RuleGroup{{Name: "g", Rules: []Rule{{Alert: "A", Expr: "up", Labels: map[string]string{"alert_group": "x"}}}}}
	d := Translate(Source{Name: "r"}, g, Options{Tags: many}).Alerts[0]
	d.Finalize("s", "c/ns/b")
	if len(d.Payload.Tags) > MaxTags {
		t.Errorf("%d tags exceed the server cap", len(d.Payload.Tags))
	}
	if !IsManagedCopy(d.Payload.Name, d.Payload.Tags) || IsManagedCopy("A_copy", d.Payload.Tags) {
		t.Errorf("name tag must identify only the original")
	}
}

func TestOverrides(t *testing.T) {
	silence := 30 * time.Minute
	disabled := false
	tmpl := "noisy"
	prio := 2
	opts := Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true, Overrides: []Override{{
		Alert: "VanillaNodeDown", Silence: &silence, Enabled: &disabled, Template: &tmpl,
		Destinations: []string{"pager"}, Priority: &prio, DedupFields: []string{"host_name"},
	}}}
	d := Translate(Source{Name: "r"}, baselineGroups(), opts).Alerts[0]
	p := d.Payload
	if p.TriggerCondition.Silence != 30 || p.Enabled || p.Template != "noisy" || p.Destinations[0] != "pager" ||
		*p.Priority != 2 || p.Deduplication == nil || p.Deduplication.FingerprintFields[0] != "host_name" {
		t.Errorf("override not applied: %+v", p)
	}
	if d.EnabledOverride == nil || *d.EnabledOverride {
		t.Errorf("explicit enabled must be recorded")
	}
}

func TestFinalizeAndHash(t *testing.T) {
	opts := Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true, Tags: []string{"platform"}}
	a := Translate(Source{Name: "r"}, baselineGroups(), opts).Alerts[0]
	b := Translate(Source{Name: "r"}, baselineGroups(), opts).Alerts[0]
	a.Finalize("zo_node_up", "c/ns/b")
	b.Finalize("zo_node_up", "c/ns/b")
	if a.Hash() == "" || a.Hash() != b.Hash() {
		t.Fatalf("hash must be stable: %q %q", a.Hash(), b.Hash())
	}
	for _, tag := range []string{TagManagedBy, TagBindingPrefix + "c/ns/b", TagRulePrefix + a.Key, "platform"} {
		if !HasTag(a.Payload.Tags, tag) {
			t.Errorf("missing tag %q in %v", tag, a.Payload.Tags)
		}
	}

	c := Translate(Source{Name: "r"}, baselineGroups(), Options{Destinations: []string{"d"}, Enabled: false, PerSeries: true, Tags: []string{"platform"}}).Alerts[0]
	c.Finalize("zo_node_up", "c/ns/b")
	if c.Hash() != a.Hash() {
		t.Errorf("the default enabled state must not change the hash")
	}
	off := false
	c.EnabledOverride = &off
	c.Finalize("zo_node_up", "c/ns/b")
	if c.Hash() == a.Hash() {
		t.Errorf("an explicit enabled override must change the hash")
	}

	d := Translate(Source{Name: "r"}, baselineGroups(), Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true, Tags: []string{"other"}}).Alerts[0]
	d.Finalize("zo_node_up", "c/ns/b")
	if d.Hash() == a.Hash() {
		t.Errorf("user tags must change the hash")
	}
	for _, tag := range a.Payload.Tags {
		if len(tag) > 200 || strings.ToLower(tag) != tag {
			t.Errorf("tag %q breaks the server grammar", tag)
		}
	}
}

func TestPayloadSentinelSerialises(t *testing.T) {
	b, err := json.Marshal(Condition{Column: "value", Operator: ">=", Value: FireForEverySeries})
	if err != nil {
		t.Fatal(err)
	}
	var back Condition
	if err := json.Unmarshal(b, &back); err != nil || back.Value != FireForEverySeries {
		t.Errorf("sentinel did not round-trip: %s", b)
	}
}

func TestParseRuleDocuments(t *testing.T) {
	data := []byte(`
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: a, namespace: ns}
spec:
  groups:
    - name: g
      rules:
        - alert: A
          expr: vector(1)
---
groups:
  - name: plain
    rules:
      - alert: B
        expr: 1
`)
	docs, order, err := ParseRuleDocuments(data, Source{Name: "file.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0].String() != "ns/a" || order[1].String() != "file.yaml" {
		t.Fatalf("order %v", order)
	}
	if docs[order[1]][0].Rules[0].Expr != "1" {
		t.Errorf("numeric expr must parse as text")
	}
}
