package controller

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

const secretEmail = "alice-secret@corp.example"

// oncallPlanShows reconciles team against a server whose members and schedule are given, and reports whether the plan
// shows the Secret-sourced address anywhere.
func oncallPlanShows(t *testing.T, team *o2operator.OpenObserveOncallTeam, members, schedule string) (*o2operator.PlannedChanges, bool) {
	t.Helper()
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "oncall-email", Namespace: "ns"}, Data: map[string][]byte{"email": []byte(secretEmail)}}
	p, ready, _ := planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/oncall/teams":             answer(`[{"id":"T1","name":"ot","timezone":"UTC"}]`),
		"GET /api/default/oncall/teams/T1/members":  answer(members),
		"GET /api/default/oncall/teams/T1/schedule": answer(schedule),
		"GET /api/default/oncall/teams/T1/policy":   answer(`{"rungs":[]}`),
		"GET /api/default/oncall/teams/T1/channel":  answer(`{}`),
	}, team, dryRunCases()["OncallTeam"].rec, secret)
	raw, _ := json.Marshal(p)
	return p, strings.Contains(string(raw), "alice-secret") || strings.Contains(ready.Message, "alice-secret")
}

func oncallTeamWith(members []o2operator.OncallPerson, shift []o2operator.OncallPerson) *o2operator.OpenObserveOncallTeam {
	team := dryRunCases()["OncallTeam"].obj.(*o2operator.OpenObserveOncallTeam)
	team.Spec.Adopt, team.Spec.Timezone, team.Spec.Members = true, "UTC", members
	team.Spec.Schedule = &o2operator.OncallSchedule{Rotations: []o2operator.OncallRotation{{ID: "primary", Name: "Primary",
		ShiftRules: []o2operator.OncallShiftRule{{Name: "Base", Members: shift, ShiftLength: "168h", Anchor: "2030-01-07T09:00:00Z"}}}}}
	return team
}

var fromSecret = o2operator.OncallPerson{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "oncall-email", Key: "email"}}

// scheduleWith is a stored schedule whose one shift rule lists member.
func scheduleWith(member string) string {
	return `{"rotations":[{"id":"primary","name":"Primary","shift_rules":[{"name":"Base","members":["` + member + `"],` +
		`"shift_micros":604800000000,"anchor_micros":1894005200000000,"priority":0,"restrictions":[]}]}]}`
}

func TestDryRunF1SecretMemberInTheServersScheduleIsWithheld(t *testing.T) {
	team := oncallTeamWith([]o2operator.OncallPerson{fromSecret, {Email: "bob@example.test"}}, []o2operator.OncallPerson{{Email: "bob@example.test"}})
	p, shown := oncallPlanShows(t, team, `[{"user_email":"`+secretEmail+`"},{"user_email":"bob@example.test"}]`, scheduleWith(secretEmail))
	if shown {
		t.Fatalf("the Secret-sourced address reaches the plan through the server's schedule: %+v", p.Changes)
	}
	if !hasChange(p, "spec.schedule.rotations.0.shiftRules.0.members.0.email") {
		t.Errorf("the schedule change is not listed: %+v", p.Changes)
	}
}

func TestDryRunF1SecretShiftRuleMemberInTheServersMembersIsWithheld(t *testing.T) {
	team := oncallTeamWith([]o2operator.OncallPerson{{Email: "bob@example.test"}}, []o2operator.OncallPerson{fromSecret})
	p, shown := oncallPlanShows(t, team, `[{"user_email":"`+secretEmail+`"},{"user_email":"bob@example.test"}]`, scheduleWith(secretEmail))
	if shown {
		t.Fatalf("the Secret-sourced address reaches the plan through the server's members: %+v", p.Changes)
	}
	for _, c := range p.Changes {
		if (strings.HasPrefix(c.Path, "spec.members") || strings.HasPrefix(c.Path, "spec.schedule")) && !c.Secret {
			t.Errorf("a people field change shows values: %+v", c)
		}
	}
}

func TestDryRunF19DomainReferenceProblemsNameEnforcesReason(t *testing.T) {
	tc := dryRunCases()["StatusPageDomain"]
	blockedPage := &o2operator.OpenObserveStatusPage{ObjectMeta: meta1("page"), Spec: o2operator.OpenObserveStatusPageSpec{ConfigRef: cfgRef, Name: "page"},
		Status: o2operator.OpenObserveStatusPageStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse,
			Reason: o2operator.ReasonSyntheticsDisabled, Message: "synthetics are off"}}}}
	otherOrgPage := &o2operator.OpenObserveStatusPage{ObjectMeta: meta1("page"), Spec: o2operator.OpenObserveStatusPageSpec{ConfigRef: cfgRef, Name: "page"},
		Status: o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "other"}}
	for _, c := range []struct {
		page   *o2operator.OpenObserveStatusPage
		reason string
	}{{blockedPage, o2operator.ReasonSyntheticsDisabled}, {otherOrgPage, o2operator.ReasonInvalidReference}} {
		d := tc.obj.DeepCopyObject().(*o2operator.OpenObserveStatusPageDomain)
		d.Spec.StatusPageID, d.Spec.StatusPageRef = "", "page"
		p, ready, _ := planOf(t, map[string]http.HandlerFunc{}, d, tc.rec, c.page)
		if ready.Reason != o2operator.ReasonDryRun || p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, c.reason) {
			t.Errorf("Ready %s, plan %+v; want DryRun with Unknown naming %s", ready.Reason, p, c.reason)
		}
	}
}
