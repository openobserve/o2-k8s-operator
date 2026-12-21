package webhook

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func ptr[T any](v T) *T { return &v }

func TestAnomalyAlertSpecErrors(t *testing.T) {
	base := func(mut func(*v1.OpenObserveAnomalyAlertSpec)) *v1.OpenObserveAnomalyAlertSpec {
		s := &v1.OpenObserveAnomalyAlertSpec{Name: "a", StreamName: "app", DetectionFunction: "count", HistogramInterval: "5m", ScheduleInterval: "10m"}
		mut(s)
		return s
	}
	cases := []struct {
		name string
		spec *v1.OpenObserveAnomalyAlertSpec
		want string
	}{
		{"valid", base(func(*v1.OpenObserveAnomalyAlertSpec) {}), ""},
		{"both query modes", base(func(s *v1.OpenObserveAnomalyAlertSpec) {
			s.CustomSQL = "x"
			s.Filters = []v1.AnomalyFilter{{Field: "a", Operator: "=", Value: "b"}}
		}), "one query mode"},
		{"band and budget", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.BandWidth, s.AlertBudgetPerDay = ptr(2.0), ptr(1.0) }), "set one, not both"},
		{"band out of range", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.BandWidth = ptr(11.0) }), "between 1 and 10"},
		{"recover above fire", base(func(s *v1.OpenObserveAnomalyAlertSpec) {
			s.AlertWindowFirePct, s.AlertWindowRecoverPct = ptr(50.0), ptr(60.0)
		}), "must not exceed"},
		{"count with a field", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.DetectionFunctionField = "took" }), "reads no field"},
		{"avg without a field", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.DetectionFunction = "avg" }), "is required"},
		{"interval off the grid", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.HistogramInterval = "7m" }), "does not divide"},
		{"uppercase tag", base(func(s *v1.OpenObserveAnomalyAlertSpec) { s.Tags = []string{"Prod"} }), "lowercased"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, anomalyAlertSpecErrors(tc.spec), tc.want)
	}
}

func TestDowntimeSpecErrors(t *testing.T) {
	once := v1.DowntimeSchedule{StartsAt: "2030-01-01T00:00:00Z", EndsAt: "2030-01-01T01:00:00Z"}
	alerts := []v1.DowntimeTarget{{Module: "alerts"}}
	base := func(mut func(*v1.OpenObserveDowntimeSpec)) *v1.OpenObserveDowntimeSpec {
		s := &v1.OpenObserveDowntimeSpec{Name: "d", Targets: alerts, Schedule: once}
		mut(s)
		return s
	}
	cases := []struct {
		name string
		spec *v1.OpenObserveDowntimeSpec
		want string
	}{
		{"valid one-time", base(func(*v1.OpenObserveDowntimeSpec) {}), ""},
		{"valid weekly", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Schedule = v1.DowntimeSchedule{Repeat: "weekly", StartsAt: "2030-01-01T00:00:00Z", StartTimeLocal: "02:00", DurationSecs: 3600, Weekdays: []int64{6, 7}}
		}), ""},
		{"module twice", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Targets = []v1.DowntimeTarget{{Module: "alerts"}, {Module: "alerts"}}
		}), "two targets"},
		{"tags on slos", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Targets = []v1.DowntimeTarget{{Module: "slos", Tags: []string{"a"}}}
		}), "only alerts and synthetic"},
		{"alertRefs on synthetics", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Targets = []v1.DowntimeTarget{{Module: "synthetics", AlertRefs: []string{"a"}}}
		}), "alerts module only"},
		{"one-time without an end", base(func(s *v1.OpenObserveDowntimeSpec) { s.Schedule.EndsAt = "" }), "needs an end"},
		{"window over 7 days", base(func(s *v1.OpenObserveDowntimeSpec) { s.Schedule.EndsAt = "2030-01-09T00:00:00Z" }), "between 1 minute and 7 days"},
		{"end before start", base(func(s *v1.OpenObserveDowntimeSpec) { s.Schedule.EndsAt = "2029-12-31T00:00:00Z" }), "must be after"},
		{"daily longer than a day", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Schedule = v1.DowntimeSchedule{Repeat: "daily", StartsAt: "2030-01-01T00:00:00Z", StartTimeLocal: "02:00", DurationSecs: 90000}
		}), "longer than"},
		{"weekly without days", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Schedule = v1.DowntimeSchedule{Repeat: "weekly", StartsAt: "2030-01-01T00:00:00Z", StartTimeLocal: "02:00", DurationSecs: 60}
		}), "needs its days"},
		{"bad condition", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Condition = &runtime.RawExtension{Raw: []byte(`{"type":"pair","key":"service","operator":"~","value":"x"}`)}
		}), "operator"},
		{"condition on synthetics only", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Targets = []v1.DowntimeTarget{{Module: "synthetics"}}
			s.Condition = &runtime.RawExtension{Raw: []byte(`{"type":"pair","key":"service","operator":"=","value":"x"}`)}
		}), "no dimensions"},
		{"reminder longer than the window", base(func(s *v1.OpenObserveDowntimeSpec) {
			s.Notifications = &v1.DowntimeNotifications{Destinations: []string{"d"}, Events: []string{"ending_soon"}, EndingSoonLeadSecs: 7200}
		}), "longer than the window"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, downtimeSpecErrors(tc.spec), tc.want)
	}
}

func TestOncallTeamSpecErrors(t *testing.T) {
	me := []v1.OncallPerson{{Email: "me@example.com"}}
	rule := v1.OncallShiftRule{Members: me, ShiftLength: "168h", Anchor: "2030-01-07T09:00:00Z"}
	base := func(mut func(*v1.OpenObserveOncallTeamSpec)) *v1.OpenObserveOncallTeamSpec {
		s := &v1.OpenObserveOncallTeamSpec{Name: "sre", Members: me,
			Schedule: &v1.OncallSchedule{Rotations: []v1.OncallRotation{{ID: "primary", Name: "Primary", ShiftRules: []v1.OncallShiftRule{rule}}}},
			EscalationPolicy: &v1.OncallEscalationPolicy{Rungs: []v1.OncallRung{{Priority: 1, Channels: []string{"email"},
				Steps: []v1.OncallStep{{RotationIDs: []string{"primary"}}}}}}}
		mut(s)
		return s
	}
	cases := []struct {
		name string
		spec *v1.OpenObserveOncallTeamSpec
		want string
	}{
		{"valid", base(func(*v1.OpenObserveOncallTeamSpec) {}), ""},
		{"bad timezone", base(func(s *v1.OpenObserveOncallTeamSpec) { s.Timezone = "Mars/Base" }), "IANA"},
		{"email and emailFrom", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.Members = []v1.OncallPerson{{Email: "a@b", EmailFrom: &v1.OncallSecretKeyRef{Name: "s", Key: "k"}}}
		}), "exactly one of email"},
		{"duplicate rotation", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.Schedule.Rotations = append(s.Schedule.Rotations, v1.OncallRotation{ID: "PRIMARY", Name: "x", ShiftRules: []v1.OncallShiftRule{rule}})
		}), "used twice"},
		{"days as a unit", base(func(s *v1.OpenObserveOncallTeamSpec) { s.Schedule.Rotations[0].ShiftRules[0].ShiftLength = "7d" }), "Go duration"},
		{"empty window", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.Schedule.Rotations[0].ShiftRules[0].Restrictions = []v1.OncallRestriction{{StartTime: "09:00", EndTime: "09:00"}}
		}), "covers nothing"},
		{"sms without email", base(func(s *v1.OpenObserveOncallTeamSpec) { s.EscalationPolicy.Rungs[0].Channels = []string{"sms"} }), "requires email"},
		{"step pages nobody", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.EscalationPolicy.Rungs[0].Steps = append(s.EscalationPolicy.Rungs[0].Steps, v1.OncallStep{AfterSeconds: 60})
		}), "pages nobody"},
		{"rungs out of order", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.EscalationPolicy.Rungs = append(s.EscalationPolicy.Rungs, v1.OncallRung{Priority: 1})
		}), "ascending order"},
		{"slack room not a destination", base(func(s *v1.OpenObserveOncallTeamSpec) {
			s.Channel = &v1.OncallChannel{Destinations: []string{"a"}, SlackSameRoomDestination: "b"}
		}), "must be one of"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, oncallTeamSpecErrors(tc.spec), tc.want)
	}
}

func TestOwnershipRuleSpecErrors(t *testing.T) {
	cases := []struct {
		name string
		spec v1.OpenObserveOncallOwnershipRuleSpec
		want string
	}{
		{"valid prefix claim", v1.OpenObserveOncallOwnershipRuleSpec{TeamRef: "t", Dimensions: map[string]string{"service": "db-*"}}, ""},
		{"no team", v1.OpenObserveOncallOwnershipRuleSpec{Dimensions: map[string]string{"service": "x"}}, "exactly one"},
		{"bare star", v1.OpenObserveOncallOwnershipRuleSpec{TeamID: "t", Dimensions: map[string]string{"service": "*"}}, "bare *"},
		{"inner star", v1.OpenObserveOncallOwnershipRuleSpec{TeamID: "t", Dimensions: map[string]string{"service": "a*b"}}, "last character"},
		{"uppercase", v1.OpenObserveOncallOwnershipRuleSpec{TeamID: "t", Dimensions: map[string]string{"service": "Checkout"}}, "lowercased"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, ownershipRuleSpecErrors(&tc.spec), tc.want)
	}
}

func TestSmallEnterpriseSpecErrors(t *testing.T) {
	checkErrors(t, "pattern with a colon", regexPatternSpecErrors(&v1.OpenObserveRegexPatternSpec{Name: "a:b", Pattern: "x"}), "':'")
	checkErrors(t, "association with both refs", patternAssociationSpecErrors(&v1.OpenObserveStreamPatternAssociationSpec{PatternRef: "a", PatternID: "b"}), "exactly one")
	checkErrors(t, "association with a ref", patternAssociationSpecErrors(&v1.OpenObserveStreamPatternAssociationSpec{PatternRef: "a"}), "")
	checkErrors(t, "default integration", incidentIntegrationSpecErrors(&v1.OpenObserveIncidentIntegrationSpec{Name: "default"}), "built-in")
	checkErrors(t, "integration config destinations", incidentIntegrationSpecErrors(&v1.OpenObserveIncidentIntegrationSpec{Name: "g",
		Config: &runtime.RawExtension{Raw: []byte(`{"destinations":["a"]}`)}}), "spec.destinations instead")
	checkErrors(t, "integration key collision", incidentIntegrationSpecErrors(&v1.OpenObserveIncidentIntegrationSpec{Name: "g",
		TokenSecretRef: &v1.IncidentTokenSecretRef{Name: "s", URLKey: "token"}}), "tokenKey and urlKey must differ")
	checkErrors(t, "integration distinct keys", incidentIntegrationSpecErrors(&v1.OpenObserveIncidentIntegrationSpec{Name: "g",
		TokenSecretRef: &v1.IncidentTokenSecretRef{Name: "s", URLKey: "path"}}), "")
}
