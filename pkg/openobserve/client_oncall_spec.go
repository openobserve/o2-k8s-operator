package openobserve

import (
	"fmt"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// OncallEmailFunc resolves one person of a spec to an email; field names the person for error messages.
type OncallEmailFunc func(field string, person o2operator.OncallPerson) (string, error)

// oncallDayNumbers numbers restriction days the way the server does, Monday first.
var oncallDayNumbers = map[string]int64{"mon": 0, "tue": 1, "wed": 2, "thu": 3, "fri": 4, "sat": 5, "sun": 6}

// OncallScheduleFromSpec is the schedule PUT body of a schedule spec, the same conversion the operator makes.
func OncallScheduleFromSpec(s *o2operator.OncallSchedule, email OncallEmailFunc) (*OncallSchedule, error) {
	out := &OncallSchedule{Rotations: []OncallRotation{}}
	if s.Timezone != "" {
		tz := s.Timezone
		out.Timezone = &tz
	}
	for i, rot := range s.Rotations {
		r := OncallRotation{ID: rot.ID, Name: rot.Name, ShiftRules: []OncallShiftRule{}}
		for j, sr := range rot.ShiftRules {
			at := fmt.Sprintf("spec.schedule.rotations[%d].shiftRules[%d]", i, j)
			members, err := oncallEmails(at+".members", sr.Members, email)
			if err != nil {
				return nil, err
			}
			length, err := time.ParseDuration(sr.ShiftLength)
			if err != nil || length <= 0 {
				return nil, fmt.Errorf("%s.shiftLength: %q is not a positive Go duration such as 168h", at, sr.ShiftLength)
			}
			anchor, err := time.Parse(time.RFC3339, sr.Anchor)
			if err != nil {
				return nil, fmt.Errorf("%s.anchor: %w", at, err)
			}
			rule := OncallShiftRule{Name: orDefault(sr.Name, "Base"), Members: members, ShiftMicros: length.Microseconds(),
				AnchorMicros: anchor.UnixMicro(), Priority: sr.Priority, Restrictions: []OncallTimeWindow{}}
			if rule.StartsAt, err = oncallMicros(at+".startsAt", sr.StartsAt); err != nil {
				return nil, err
			}
			if rule.EndsAt, err = oncallMicros(at+".endsAt", sr.EndsAt); err != nil {
				return nil, err
			}
			for _, w := range sr.Restrictions {
				days := []int64{}
				for _, d := range w.Days {
					days = append(days, oncallDayNumbers[d])
				}
				rule.Restrictions = append(rule.Restrictions, OncallTimeWindow{Days: days, StartMinute: oncallClockMinutes(w.StartTime), EndMinute: oncallClockMinutes(w.EndTime)})
			}
			r.ShiftRules = append(r.ShiftRules, rule)
		}
		out.Rotations = append(out.Rotations, r)
	}
	return out, nil
}

// OncallPolicyFromSpec is the policy PUT body of an escalation policy spec; unset L0 settings take the server's defaults.
func OncallPolicyFromSpec(p *o2operator.OncallEscalationPolicy, email OncallEmailFunc) (*OncallPolicy, error) {
	out := &OncallPolicy{Rungs: []OncallPolicyRung{}, Destinations: nonNilStrings(p.Destinations), L0: OncallL0Defaults()}
	if l0 := p.L0; l0 != nil {
		if m := l0.Mode; m != nil {
			out.L0.Mode.P1, out.L0.Mode.P2 = orDefault(m.P1, out.L0.Mode.P1), orDefault(m.P2, out.L0.Mode.P2)
			out.L0.Mode.P3, out.L0.Mode.P4 = orDefault(m.P3, out.L0.Mode.P3), orDefault(m.P4, out.L0.Mode.P4)
		}
		if l0.TriageBudgetSeconds != nil {
			out.L0.TriageBudgetSeconds = *l0.TriageBudgetSeconds
		}
		if l0.MaxPromotionSteps != nil {
			out.L0.MaxPromotionSteps = *l0.MaxPromotionSteps
		}
		for _, b := range []struct{ src, dst *bool }{{l0.AllowPromotion, &out.L0.AllowPromotion}, {l0.AllowDowngrade, &out.L0.AllowDowngrade}, {l0.AllowSuppress, &out.L0.AllowSuppress}} {
			if b.src != nil {
				*b.dst = *b.src
			}
		}
	}
	for i, rung := range p.Rungs {
		out.Rungs = append(out.Rungs, OncallPolicyRung{Priority: rung.Priority, Channels: nonNilStrings(rung.Channels), Steps: []OncallPolicyStep{}})
		for j, st := range rung.Steps {
			targets := []OncallPolicyTarget{}
			for _, id := range st.RotationIDs {
				targets = append(targets, OncallPolicyTarget{Kind: "rotation", RotationID: id})
			}
			for _, id := range st.EveryoneInRotationIDs {
				targets = append(targets, OncallPolicyTarget{Kind: "rotation", RotationID: id, Mode: "all"})
			}
			users, err := oncallEmails(fmt.Sprintf("spec.escalationPolicy.rungs[%d].steps[%d].users", i, j), st.Users, email)
			if err != nil {
				return nil, err
			}
			for _, e := range users {
				targets = append(targets, OncallPolicyTarget{Kind: "user", Email: e})
			}
			if st.WholeTeam {
				targets = append(targets, OncallPolicyTarget{Kind: "whole_team"})
			}
			out.Rungs[i].Steps = append(out.Rungs[i].Steps, OncallPolicyStep{AfterMicros: st.AfterSeconds * 1_000_000, Targets: targets})
		}
	}
	return out, nil
}

// OncallChannelFromSpec is the channel PUT body of a channel spec; empty destinations mean deliberately none.
func OncallChannelFromSpec(c *o2operator.OncallChannel) *OncallChannel {
	dest := nonNilStrings(c.Destinations)
	out := &OncallChannel{Destinations: &dest}
	if c.SlackSameRoomDestination != "" {
		room := c.SlackSameRoomDestination
		out.SlackSameRoomDestination = &room
	}
	return out
}

func oncallEmails(field string, people []o2operator.OncallPerson, email OncallEmailFunc) ([]string, error) {
	out := make([]string, 0, len(people))
	for i, p := range people {
		if p.EmailFrom == nil {
			out = append(out, strings.TrimSpace(p.Email))
			continue
		}
		if email == nil {
			return nil, fmt.Errorf("%s[%d].emailFrom: no Secret to read the email from", field, i)
		}
		v, err := email(fmt.Sprintf("%s[%d]", field, i), p)
		if err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSpace(v))
	}
	return out, nil
}

func oncallMicros(field, v string) (*int64, error) {
	if v == "" {
		return nil, nil
	}
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	micros := ts.UnixMicro()
	return &micros, nil
}

// oncallClockMinutes converts HH:MM to minutes after midnight; 24:00 is 1440.
func oncallClockMinutes(hhmm string) int64 {
	var h, m int64
	_, _ = fmt.Sscanf(hhmm, "%d:%d", &h, &m)
	return h*60 + m
}
