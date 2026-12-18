package promrule

import (
	"reflect"
	"strings"
	"testing"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func annotatedGroups(settings map[string]string) []RuleGroup {
	g := baselineGroups()
	for k, v := range settings {
		g[0].Rules[0].Annotations[k] = v
	}
	return g
}

func warningText(res Result) string {
	var b strings.Builder
	for _, w := range res.Warnings {
		b.WriteString(w.Message + "\n")
	}
	return b.String()
}

func onlyAlert(t *testing.T, res Result) AlertPayload {
	t.Helper()
	if len(res.Failures) != 0 || len(res.Alerts) != 1 {
		t.Fatalf("failures %v, alerts %d", res.Failures, len(res.Alerts))
	}
	return res.Alerts[0].Payload
}

func priorityOf(p AlertPayload) int {
	if p.Priority == nil {
		return 0
	}
	return *p.Priority
}

func dedupOf(p AlertPayload) []string {
	if p.Deduplication == nil {
		return nil
	}
	return p.Deduplication.FingerprintFields
}

// Hashes produced by the release before rule settings existed; an unannotated rule must keep them.
func TestUnannotatedRulesKeepTheirHash(t *testing.T) {
	sil := 30 * time.Minute
	cases := map[string]Options{
		"b59418948f372fa8": {Destinations: []string{"d"}, Enabled: true, PerSeries: true, Tags: []string{"platform"}},
		"a7fb35845635d2eb": {Destinations: []string{"d"}, Enabled: true, PerSeries: true,
			Overrides: []Override{{Alert: "VanillaNodeDown", Silence: &sil, DedupFields: []string{"host_name"}}}},
	}
	for want, opts := range cases {
		for _, ignore := range []bool{false, true} {
			opts.IgnoreRuleSettings = ignore
			d := Translate(Source{Namespace: "ns", Name: "r"}, baselineGroups(), opts).Alerts[0]
			d.Finalize("zo_node_up", "c/ns/b")
			if d.Hash() != want {
				t.Errorf("hash %s, want %s (ignore=%v)", d.Hash(), want, ignore)
			}
		}
	}
	passthrough := annotatedGroups(map[string]string{"openobserve_dashboard": "https://example.com/d", "team": "storage"})
	d := Translate(Source{Namespace: "ns", Name: "r"}, passthrough, Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true}).Alerts[0]
	d.Finalize("zo_node_up", "c/ns/b")
	if d.Hash() != "734ef95d605f9199" {
		t.Errorf("ordinary annotations changed the hash: %s", d.Hash())
	}
}

func TestRuleSettingsPrecedence(t *testing.T) {
	groups := annotatedGroups(map[string]string{
		AnnotationSilence:          "90m",
		AnnotationPeriod:           "5m",
		AnnotationFrequency:        "2m",
		AnnotationPerSeries:        "false",
		AnnotationDedupFields:      " host_name, cluster ,",
		AnnotationNotifyOnRecovery: "TRUE",
		AnnotationPriority:         "4",
	})
	forced := 30 * time.Minute
	opts := Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true, Silence: time.Hour, Period: 10 * time.Minute,
		Frequency: 7 * time.Minute, Overrides: []Override{{Alert: "VanillaNodeDown", Silence: &forced}}}
	res := Translate(Source{Name: "r"}, groups, opts)
	p := onlyAlert(t, res)
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings:\n%s", warningText(res))
	}
	tc := p.TriggerCondition
	if tc.Silence != 30 || tc.Period != 5 || tc.Frequency != 2 {
		t.Errorf("silence must come from overrides[], period and frequency from the rule: %+v", tc)
	}
	if p.QueryCondition.MultiAlert || !p.NotifyOnRecovery {
		t.Errorf("per-series and notify-on-recovery annotations not applied: %+v", p)
	}
	if priorityOf(p) != 4 {
		t.Errorf("priority annotation must win over the severity label, got %v", p.Priority)
	}
	if !reflect.DeepEqual(dedupOf(p), []string{"host_name", "cluster"}) {
		t.Errorf("dedup fields %+v", p.Deduplication)
	}
	for k := range p.ContextAttributes {
		if IsSettingsAnnotation(k) {
			t.Errorf("settings annotation %s leaked into context attributes", k)
		}
	}
	if res.Alerts[0].EnabledOverride != nil {
		t.Errorf("rule settings must not force enabled")
	}
}

func TestFrequencyLayers(t *testing.T) {
	five := 5 * time.Minute
	cases := []struct {
		name     string
		defaults time.Duration
		ann      string
		ov       *time.Duration
		want     int64
	}{
		{"group interval", 0, "", nil, 1},
		{"defaults over interval", 3 * time.Minute, "", nil, 3},
		{"annotation over defaults", 3 * time.Minute, "4m", nil, 4},
		{"override over annotation", 3 * time.Minute, "4m", &five, 5},
	}
	for _, c := range cases {
		settings := map[string]string{}
		if c.ann != "" {
			settings[AnnotationFrequency] = c.ann
		}
		opts := Options{Frequency: c.defaults}
		if c.ov != nil {
			opts.Overrides = []Override{{Alert: "VanillaNodeDown", Frequency: c.ov}}
		}
		if got := onlyAlert(t, Translate(Source{Name: "r"}, annotatedGroups(settings), opts)).TriggerCondition.Frequency; got != c.want {
			t.Errorf("%s: frequency %d, want %d", c.name, got, c.want)
		}
	}
}

func TestOverridesBeatRuleSettings(t *testing.T) {
	groups := annotatedGroups(map[string]string{
		AnnotationPerSeries: "false", AnnotationNotifyOnRecovery: "true",
		AnnotationPriority: "4", AnnotationDedupFields: "a",
	})
	on, off, prio := true, false, 2
	opts := Options{PerSeries: true, Overrides: []Override{{
		Alert: "VanillaNodeDown", PerSeries: &on, NotifyOnRecovery: &off, Priority: &prio, DedupFields: []string{"b"},
	}}}
	p := onlyAlert(t, Translate(Source{Name: "r"}, groups, opts))
	if !p.QueryCondition.MultiAlert || p.NotifyOnRecovery || priorityOf(p) != 2 || !reflect.DeepEqual(dedupOf(p), []string{"b"}) {
		t.Errorf("overrides[] must win over rule annotations: %+v", p)
	}
}

func TestLegacySettingsNames(t *testing.T) {
	groups := annotatedGroups(map[string]string{
		"openobserve_silence":                "45m",
		"openobserve_per_series_multi_alert": "false",
		"openobserve_dedup_fields":           "host_name",
		"openobserve_dashboard":              "https://example.com/d",
	})
	res := Translate(Source{Name: "r"}, groups, Options{PerSeries: true})
	p := onlyAlert(t, res)
	if p.TriggerCondition.Silence != 45 || p.QueryCondition.MultiAlert || !reflect.DeepEqual(dedupOf(p), []string{"host_name"}) {
		t.Errorf("Prometheus 2.x-safe names not applied: %+v", p)
	}
	if p.ContextAttributes["openobserve_dashboard"] == "" || len(res.Warnings) != 0 {
		t.Errorf("an unrelated openobserve_ annotation must pass through untouched: %v\n%s", p.ContextAttributes, warningText(res))
	}
	if _, ok := p.ContextAttributes["openobserve_silence"]; ok {
		t.Errorf("a recognised legacy setting must not become a context attribute")
	}
}

func TestBothSpellingsOfOneSetting(t *testing.T) {
	groups := annotatedGroups(map[string]string{AnnotationSilence: "90m", "openobserve_silence": "10m"})
	res := Translate(Source{Name: "r"}, groups, Options{})
	if p := onlyAlert(t, res); p.TriggerCondition.Silence != 90 {
		t.Errorf("the openobserve.io/ spelling must win, got %d", p.TriggerCondition.Silence)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Message, "openobserve_silence sets the same setting") {
		t.Errorf("want one warning about the repeat, got:\n%s", warningText(res))
	}
	groups = annotatedGroups(map[string]string{AnnotationSilence: "bad", "openobserve_silence": "5m"})
	res = Translate(Source{Name: "r"}, groups, Options{Silence: 10 * time.Minute})
	if p := onlyAlert(t, res); p.TriggerCondition.Silence != 10 || len(res.Warnings) != 2 {
		t.Errorf("an invalid openobserve.io/ value must fall back to the binding, not the other spelling: %d\n%s",
			p.TriggerCondition.Silence, warningText(res))
	}
}

func TestSettingsKeyParsing(t *testing.T) {
	cases := map[string]bool{
		"OpenObserve.IO/Silence":             true,
		"openobserve_Per_Series_Multi_Alert": true,
		"openobserve.io/":                    true,
		"openobserve_":                       false,
		"openobserve_per-series-multi-alert": false,
		"openobserve__silence":               false,
		"openobserve_silence_":               false,
		"openobserve_dashboard":              false,
		"xopenobserve_silence":               false,
		"summary":                            false,
	}
	for key, want := range cases {
		if got := IsSettingsAnnotation(key); got != want {
			t.Errorf("IsSettingsAnnotation(%q) = %v, want %v", key, got, want)
		}
	}
	groups := annotatedGroups(map[string]string{"OpenObserve.io/silence": "7m", "openobserve.io/": "x"})
	res := Translate(Source{Name: "r"}, groups, Options{})
	if p := onlyAlert(t, res); p.TriggerCondition.Silence != 7 || len(res.Warnings) != 1 {
		t.Errorf("mixed case must apply and the bare prefix must warn: %d\n%s", p.TriggerCondition.Silence, warningText(res))
	}
}

func TestStrictValues(t *testing.T) {
	for _, v := range []string{"+3", "03", "3.0", "0", "6"} {
		res := Translate(Source{Name: "r"}, annotatedGroups(map[string]string{AnnotationPriority: v}), Options{})
		if p := onlyAlert(t, res); priorityOf(p) != 1 || len(res.Warnings) != 1 {
			t.Errorf("priority %q must be rejected, got %v", v, p.Priority)
		}
	}
	p := onlyAlert(t, Translate(Source{Name: "r"}, annotatedGroups(map[string]string{AnnotationDedupFields: "a, b,a"}), Options{}))
	if !reflect.DeepEqual(dedupOf(p), []string{"a", "b"}) {
		t.Errorf("repeated dedup fields must be sent once, got %v", dedupOf(p))
	}
}

func TestInvalidRuleSettingsFallBack(t *testing.T) {
	groups := annotatedGroups(map[string]string{
		AnnotationSilence:              "ninety minutes",
		AnnotationPerSeries:            "1",
		AnnotationPriority:             "9",
		AnnotationDedupFields:          " , ",
		AnnotationPeriod:               "",
		AnnotationFrequency:            "0",
		SettingsPrefix + "cooldown":    "5m",
		SettingsPrefix + "unknown-key": "x",
	})
	groups[0].Interval = "5m"
	res := Translate(Source{Name: "r"}, groups, Options{PerSeries: true, Silence: 10 * time.Minute, Period: 3 * time.Minute})
	p := onlyAlert(t, res)
	if p.TriggerCondition.Silence != 10 || p.TriggerCondition.Period != 3 || p.TriggerCondition.Frequency != 5 ||
		!p.QueryCondition.MultiAlert || priorityOf(p) != 1 || p.Deduplication != nil {
		t.Errorf("invalid settings must fall back to the binding: %+v", p)
	}
	all := warningText(res)
	for _, want := range []string{"silence", "per-series-multi-alert", "priority", "dedup-fields", "period", "frequency", "cooldown", "unknown-key"} {
		if !strings.Contains(all, SettingsPrefix+want) {
			t.Errorf("missing warning about %s in:\n%s", want, all)
		}
	}
	if len(res.Warnings) != 8 {
		t.Errorf("want one warning per bad annotation, got:\n%s", all)
	}
	for k := range p.ContextAttributes {
		if strings.HasPrefix(k, SettingsPrefix) {
			t.Errorf("reserved key %s leaked into context attributes", k)
		}
	}
}

func TestZeroSilenceIsAValue(t *testing.T) {
	p := onlyAlert(t, Translate(Source{Name: "r"}, annotatedGroups(map[string]string{AnnotationSilence: "0"}), Options{Silence: time.Hour}))
	if p.TriggerCondition.Silence != 0 {
		t.Errorf("silence 0 must turn silencing off, got %d", p.TriggerCondition.Silence)
	}
}

func TestIgnoredRuleSettings(t *testing.T) {
	groups := annotatedGroups(map[string]string{
		AnnotationSilence: "90m", "openobserve_per_series_multi_alert": "false", SettingsPrefix + "typo": "x",
	})
	res := Translate(Source{Name: "r"}, groups, Options{PerSeries: true, IgnoreRuleSettings: true})
	p := onlyAlert(t, res)
	if p.TriggerCondition.Silence != 0 || !p.QueryCondition.MultiAlert {
		t.Errorf("ignored settings were applied: %+v", p)
	}
	for _, k := range []string{AnnotationSilence, "openobserve_per_series_multi_alert", SettingsPrefix + "typo"} {
		if _, ok := p.ContextAttributes[k]; ok {
			t.Errorf("ignored setting %s must not become a context attribute", k)
		}
	}
	if len(res.Warnings) != 0 {
		t.Errorf("Ignore must be silent, got:\n%s", warningText(res))
	}
}

func TestExplicitPriorityNeedsNoSeverityMapping(t *testing.T) {
	prio := 2
	cases := []struct {
		name     string
		settings map[string]string
		opts     Options
	}{
		{"annotation", map[string]string{AnnotationPriority: "2"}, Options{}},
		{"override", map[string]string{}, Options{Overrides: []Override{{Alert: "VanillaNodeDown", Priority: &prio}}}},
	}
	for _, c := range cases {
		groups := annotatedGroups(c.settings)
		groups[0].Rules[0].Labels["severity"] = "page"
		res := Translate(Source{Name: "r"}, groups, c.opts)
		if p := onlyAlert(t, res); priorityOf(p) != 2 || len(res.Warnings) != 0 {
			t.Errorf("%s: explicit priority must apply without a severity warning: %v\n%s", c.name, p.Priority, warningText(res))
		}
	}
}

func TestOverrideBoolsWithoutAnnotations(t *testing.T) {
	off, on := false, true
	opts := Options{PerSeries: true, Overrides: []Override{{Alert: "VanillaNodeDown", PerSeries: &off, NotifyOnRecovery: &on}}}
	if p := onlyAlert(t, Translate(Source{Name: "r"}, baselineGroups(), opts)); p.QueryCondition.MultiAlert || !p.NotifyOnRecovery {
		t.Errorf("override perSeries and notifyOnRecovery not applied: %+v", p)
	}
}

func TestOverrideDeepCopy(t *testing.T) {
	on := true
	in := o2operator.PrometheusRuleOverride{Alert: "A", PerSeries: &on, NotifyOnRecovery: &on}
	var out o2operator.PrometheusRuleOverride
	in.DeepCopyInto(&out)
	*in.PerSeries, *in.NotifyOnRecovery = false, false
	if !*out.PerSeries || !*out.NotifyOnRecovery {
		t.Errorf("DeepCopy aliases the new override fields")
	}
}

func TestRuleSettingsChangeTheHash(t *testing.T) {
	opts := Options{Destinations: []string{"d"}, Enabled: true, PerSeries: true}
	plain := Translate(Source{Name: "r"}, baselineGroups(), opts).Alerts[0]
	tuned := Translate(Source{Name: "r"}, annotatedGroups(map[string]string{AnnotationSilence: "90m"}), opts).Alerts[0]
	plain.Finalize("s", "c/ns/b")
	tuned.Finalize("s", "c/ns/b")
	if plain.Hash() == tuned.Hash() {
		t.Errorf("editing a settings annotation must update the alert")
	}
}

func TestOptionsFromBindingRuleSettings(t *testing.T) {
	on := true
	spec := &o2operator.PrometheusRuleBindingSpec{
		RuleAnnotations: "Ignore",
		Overrides: []o2operator.PrometheusRuleOverride{{
			Alert: "A", Frequency: "2m", PerSeries: &on, NotifyOnRecovery: &on,
		}},
	}
	opts, err := OptionsFromBinding(spec)
	if err != nil || !opts.IgnoreRuleSettings {
		t.Fatalf("Ignore not honoured: %v %+v", err, opts)
	}
	ov := opts.Overrides[0]
	if ov.Frequency == nil || *ov.Frequency != 2*time.Minute || ov.PerSeries == nil || ov.NotifyOnRecovery == nil {
		t.Errorf("override fields not carried: %+v", ov)
	}
	spec.RuleAnnotations = "Use"
	if opts, err = OptionsFromBinding(spec); err != nil || opts.IgnoreRuleSettings {
		t.Errorf("Use must apply settings: %v", err)
	}
	spec.RuleAnnotations = "ignore"
	if _, err = OptionsFromBinding(spec); err == nil {
		t.Errorf("unknown ruleAnnotations value must be rejected")
	}
	spec.RuleAnnotations = ""
	spec.Overrides[0].Frequency = "0"
	if opts, err = OptionsFromBinding(spec); err != nil || opts.Overrides[0].Frequency != nil {
		t.Errorf("override frequency 0 must mean unset, as defaults.frequency does: %v", err)
	}
	spec.Overrides[0].Frequency = "soon"
	if _, err = OptionsFromBinding(spec); err == nil {
		t.Errorf("invalid override frequency must be rejected")
	}
}
