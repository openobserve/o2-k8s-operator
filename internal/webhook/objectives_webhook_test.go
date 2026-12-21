package webhook

import (
	"strings"
	"testing"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// checkErrors fails unless errs is empty when want is "", or holds an error containing want.
func checkErrors(t *testing.T, name string, errs []string, want string) {
	t.Helper()
	joined := strings.Join(errs, "\n")
	switch {
	case want == "" && len(errs) > 0:
		t.Errorf("%s: want no error, got %v", name, errs)
	case want != "" && !strings.Contains(joined, want):
		t.Errorf("%s: want an error containing %q, got %v", name, want, errs)
	}
}

func TestCompositeAlertSpecErrors(t *testing.T) {
	two := []v1.CompositeAlertChild{{Name: "errors", AlertRef: "a1"}, {AlertID: "K2"}}
	cases := []struct {
		name string
		spec v1.OpenObserveCompositeAlertSpec
		want string
	}{
		{"valid", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{errors} && !{K2}", Children: two}, ""},
		{"key not a child", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{errors} && {latency}", Children: two}, "{latency} is not a child"},
		{"child not used", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{errors} && {errors2}",
			Children: append(two, v1.CompositeAlertChild{Name: "errors2", AlertRef: "a3"})}, `"K2" is not used`},
		{"both ref and id", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{a} && {b}",
			Children: []v1.CompositeAlertChild{{Name: "a", AlertRef: "x", AlertID: "y"}, {Name: "b", AlertID: "z"}}}, "exactly one of alertRef"},
		{"duplicate key", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{a} && {b}",
			Children: []v1.CompositeAlertChild{{AlertRef: "a"}, {AlertRef: "a"}}}, "used by another child"},
		{"bad syntax", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{errors} & {K2}", Children: two}, "spec.expression"},
		{"repeated child", v1.OpenObserveCompositeAlertSpec{Name: "c", Expression: "{errors} && {errors}", Children: two}, "more than once"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, compositeAlertSpecErrors(&v1.OpenObserveCompositeAlert{Spec: tc.spec}), tc.want)
	}
}

func TestSLOSpecErrors(t *testing.T) {
	count := v1.SLOIndicator{Count: &v1.SLOCountIndicator{SingleQuery: &v1.SLOSingleQuery{Stream: "a", StreamType: "logs", GoodExpr: "x"}}}
	ts := func(mut func(*v1.SLOTimeSliceIndicator)) v1.SLOIndicator {
		s := &v1.SLOTimeSliceIndicator{Stream: "a", StreamType: "logs", QueryLanguage: "sql", Query: "avg(x)", Comparator: "<", Threshold: 1}
		mut(s)
		return v1.SLOIndicator{TimeSlice: s}
	}
	base := func(mut func(*v1.OpenObserveSLOSpec)) v1.OpenObserveSLOSpec {
		s := v1.OpenObserveSLOSpec{Name: "s", Target: 99.9, WindowSecs: 2592000, SliceIntervalSecs: 300, SLI: count}
		mut(&s)
		return s
	}
	cases := []struct {
		name string
		spec v1.OpenObserveSLOSpec
		want string
	}{
		{"valid", base(func(*v1.OpenObserveSLOSpec) {}), ""},
		{"target 100", base(func(s *v1.OpenObserveSLOSpec) { s.Target = 100 }), "below 100"},
		{"target too precise", base(func(s *v1.OpenObserveSLOSpec) { s.Target = 99.9995 }), "three decimals"},
		{"window", base(func(s *v1.OpenObserveSLOSpec) { s.WindowSecs = 86400 }), "spec.windowSecs"},
		{"slice", base(func(s *v1.OpenObserveSLOSpec) { s.SliceIntervalSecs = 120 }), "60 or 300"},
		{"grouped fine slices", base(func(s *v1.OpenObserveSLOSpec) { s.GroupBy, s.SliceIntervalSecs = []string{"svc"}, 60 }), "300-second"},
		{"no indicator", base(func(s *v1.OpenObserveSLOSpec) { s.SLI = v1.SLOIndicator{} }), "exactly one of count"},
		{"two indicators", base(func(s *v1.OpenObserveSLOSpec) {
			s.SLI = v1.SLOIndicator{Count: count.Count, Alert: &v1.SLOAlertIndicator{AlertID: "k"}}
		}), "exactly one of count"},
		{"two count sources", base(func(s *v1.OpenObserveSLOSpec) {
			s.SLI = v1.SLOIndicator{Count: &v1.SLOCountIndicator{SingleQuery: count.Count.SingleQuery, PromQL: &v1.SLOPromQLQuery{Good: "g", Total: "t"}}}
		}), "singleQuery, dualQuery and promql"},
		{"comparator", base(func(s *v1.OpenObserveSLOSpec) { s.SLI = ts(func(t *v1.SLOTimeSliceIndicator) { t.Comparator = "=" }) }), "comparator"},
		{"promql on logs", base(func(s *v1.OpenObserveSLOSpec) {
			s.SLI = ts(func(t *v1.SLOTimeSliceIndicator) { t.QueryLanguage = "prom_ql" })
		}), "metrics streams only"},
		{"absent is bad grouped", base(func(s *v1.OpenObserveSLOSpec) {
			s.GroupBy = []string{"svc"}
			s.SLI = ts(func(t *v1.SLOTimeSliceIndicator) { t.AbsentIsBad = true })
		}), "absentIsBad"},
		{"alert indicator grouped", base(func(s *v1.OpenObserveSLOSpec) {
			s.GroupBy = []string{"svc"}
			s.SLI = v1.SLOIndicator{Alert: &v1.SLOAlertIndicator{AlertRef: "a"}}
		}), "cannot be grouped"},
		{"alert indicator without alert", base(func(s *v1.OpenObserveSLOSpec) { s.SLI = v1.SLOIndicator{Alert: &v1.SLOAlertIndicator{}} }), "exactly one of alertRef"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, sloSpecErrors(&v1.OpenObserveSLO{Spec: tc.spec}), tc.want)
	}
}

func TestSyntheticSpecErrors(t *testing.T) {
	base := func(mut func(*v1.OpenObserveSyntheticSpec)) v1.OpenObserveSyntheticSpec {
		s := v1.OpenObserveSyntheticSpec{Name: "n", Type: "http", Target: "https://example.com", Locations: []string{"l1"},
			Auth: &v1.SyntheticAuth{Type: "basic", SecretRef: &v1.SyntheticAuthSecretRef{Name: "creds"}}}
		mut(&s)
		return s
	}
	ref := &v1.SyntheticSecretKeyRef{Name: "s", Key: "k"}
	cases := []struct {
		name string
		spec v1.OpenObserveSyntheticSpec
		want string
	}{
		{"valid", base(func(*v1.OpenObserveSyntheticSpec) {}), ""},
		{"http without url", base(func(s *v1.OpenObserveSyntheticSpec) { s.Target = "example.com:443" }), "http:// or https://"},
		{"tcp with url", base(func(s *v1.OpenObserveSyntheticSpec) { s.Type, s.Auth = "tcp", nil }), "host:port"},
		{"cron without expression", base(func(s *v1.OpenObserveSyntheticSpec) { s.Frequency.Type = "cron" }), "frequency.cron"},
		{"browser too often", base(func(s *v1.OpenObserveSyntheticSpec) {
			s.Type, s.Frequency = "browser", v1.SyntheticFrequency{Type: "seconds", Interval: 30}
		}), "once a minute"},
		{"browser retries", base(func(s *v1.OpenObserveSyntheticSpec) { s.Type, s.Retries = "browser", 3 }), "0 to 2"},
		{"replay on http", base(func(s *v1.OpenObserveSyntheticSpec) { s.SessionReplay = true }), "only apply to browser"},
		{"duplicate location", base(func(s *v1.OpenObserveSyntheticSpec) { s.Locations = []string{"l1", "l1"} }), "listed twice"},
		{"basic without secret", base(func(s *v1.OpenObserveSyntheticSpec) { s.Auth.SecretRef = nil }), "reads its credentials from a Secret"},
		{"secret auth without name", base(func(s *v1.OpenObserveSyntheticSpec) { s.Auth = &v1.SyntheticAuth{Type: "secret"} }), "required for auth type secret"},
		{"secure plain variable", base(func(s *v1.OpenObserveSyntheticSpec) {
			s.Variables = []v1.SyntheticVariable{{Name: "K", Value: "v", Secure: true}}
		}), "takes its value from a Secret"},
		{"reserved variable", base(func(s *v1.OpenObserveSyntheticSpec) {
			s.Variables = []v1.SyntheticVariable{{Name: "_auth_token", ValueFrom: ref}}
		}), "reserved"},
		{"duplicate variable", base(func(s *v1.OpenObserveSyntheticSpec) {
			s.Variables = []v1.SyntheticVariable{{Name: "A", Value: "1"}, {Name: "A", Value: "2"}}
		}), "defined twice"},
		{"value and valueFrom", base(func(s *v1.OpenObserveSyntheticSpec) {
			s.Variables = []v1.SyntheticVariable{{Name: "A", Value: "1", ValueFrom: ref}}
		}), "not both"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, syntheticSpecErrors(&v1.OpenObserveSynthetic{Spec: tc.spec}), tc.want)
	}
}

func TestSLOAlertPassesThePayloadCheck(t *testing.T) {
	a := &v1.OpenObserveAlert{Spec: v1.OpenObserveAlertSpec{Name: "a", StreamName: "s", StreamType: "logs",
		QueryCondition:   v1.QueryCondition{Type: "slo", SloCondition: &v1.SloCondition{SloRef: "s1", Kind: "error_budget", Operator: ">=", Critical: 50}},
		TriggerCondition: v1.TriggerCondition{Frequency: 5, FrequencyType: "minutes", Period: 5}}}
	if err := (&APIValidator{}).ValidateAlertAPIPayload(a); err != nil {
		t.Fatalf("an slo alert must pass the payload check, got %v", err)
	}
}
