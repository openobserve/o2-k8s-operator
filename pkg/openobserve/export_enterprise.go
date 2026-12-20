package openobserve

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// detectionFunctionPattern splits a stored detection function such as p95(latency) or count(*).
var detectionFunctionPattern = regexp.MustCompile(`^\s*([a-z0-9_]+)\s*\((.*)\)\s*$`)

// oncallDayNames names the server's restriction day numbers, Monday first.
var oncallDayNames = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// downtimeEventNames lists the events of a downtime in the order an export writes them.
var downtimeEventNames = []string{"started", "ending_soon", "ended", "cancelled", "extended"}

// AnomalyAlertSpecFromServer maps a stored anomaly config to an AnomalyAlert spec; the owner is left to the applying account.
func AnomalyAlertSpecFromServer(raw map[string]interface{}, folderName string) (o2operator.OpenObserveAnomalyAlertSpec, []ExportNote, error) {
	spec := o2operator.OpenObserveAnomalyAlertSpec{
		Name: jsonString(raw, "name"), Description: jsonString(raw, "description"), StreamName: jsonString(raw, "stream_name"),
		StreamType: orDefault(jsonString(raw, "stream_type"), "logs"), HistogramInterval: jsonString(raw, "histogram_interval"),
		ScheduleInterval: jsonString(raw, "schedule_interval"), AlertDirection: orDefault(jsonString(raw, "alert_direction"), "both"),
		Destinations: jsonStrings(raw, "alert_destinations"), Enabled: jsonBool(raw, "enabled"), Tags: jsonStrings(raw, "tags"),
	}
	if spec.Name == "" {
		return spec, nil, fmt.Errorf("anomaly config without a name: %w", ErrNotExportable)
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	fn := jsonString(raw, "detection_function")
	if m := detectionFunctionPattern.FindStringSubmatch(fn); m != nil {
		spec.DetectionFunction = m[1]
		if field := strings.TrimSpace(m[2]); field != "*" {
			spec.DetectionFunctionField = field
		}
	} else {
		spec.DetectionFunction = fn
		if field, ok := raw["detection_function_field"].(string); ok {
			spec.DetectionFunctionField = field
		}
	}
	if jsonString(raw, "query_mode") == "custom_sql" {
		spec.CustomSQL = jsonString(raw, "custom_sql")
	} else if list, ok := raw["filters"].([]interface{}); ok {
		for _, item := range list {
			f, _ := item.(map[string]interface{})
			spec.Filters = append(spec.Filters, o2operator.AnomalyFilter{Field: jsonString(f, "field"), Operator: jsonString(f, "operator"), Value: jsonString(f, "value")})
		}
	}
	spec.DetectionWindowSeconds, _ = jsonInt(raw, "detection_window_seconds")
	spec.TrainingWindowDays, _ = jsonInt(raw, "training_window_days")
	if spec.TrainingWindowDays == 0 {
		spec.TrainingWindowDays = 28
	}
	retrain := int64(7)
	if v, ok := jsonInt(raw, "retrain_interval_days"); ok {
		retrain = v
	}
	spec.RetrainIntervalDays = &retrain
	spec.AlertWindowBuckets, _ = jsonInt(raw, "alert_window_buckets")
	if spec.AlertWindowBuckets == 0 {
		spec.AlertWindowBuckets = 1
	}
	fire := 100.0
	if v, ok := jsonFloat(raw, "alert_window_fire_pct"); ok {
		fire = v
	}
	spec.AlertWindowFirePct = &fire
	spec.AlertBudgetPerDay = optionalFloat(raw, "alert_budget_per_day")
	spec.BandWidth = optionalFloat(raw, "band_width")
	spec.AlertWindowRecoverPct = optionalFloat(raw, "alert_window_recover_pct")
	alertEnabled := true
	if v, ok := raw["alert_enabled"].(bool); ok {
		alertEnabled = v
	}
	spec.AlertEnabled = &alertEnabled
	if v, ok := jsonInt(raw, "priority"); ok {
		spec.Priority = &v
	}
	var notes []ExportNote
	if owner := jsonString(raw, "owner"); owner != "" {
		notes = append(notes, ExportNote{Path: []string{"name"}, Comment: "owner not exported; it defaults to the applying account"})
	}
	return spec, notes, nil
}

// AnomalyAlertSpecCanonical is spec as the server would store it, so a file and an export compare field by field.
func AnomalyAlertSpecCanonical(spec *o2operator.OpenObserveAnomalyAlertSpec) (o2operator.OpenObserveAnomalyAlertSpec, error) {
	raw, err := json.Marshal(AnomalyFromSpec(spec, "", true, true))
	if err != nil {
		return o2operator.OpenObserveAnomalyAlertSpec{}, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return o2operator.OpenObserveAnomalyAlertSpec{}, err
	}
	out, _, err := AnomalyAlertSpecFromServer(m, spec.FolderName)
	if spec.FolderName == "" {
		out.FolderID = spec.FolderID
	}
	return out, err
}

// DowntimeSpecFromServer maps a stored downtime to a Downtime spec; targets name folders and items by ID.
func DowntimeSpecFromServer(d *Downtime, folderName string) (o2operator.OpenObserveDowntimeSpec, []ExportNote, error) {
	spec := o2operator.OpenObserveDowntimeSpec{Name: d.Name}
	if DowntimeFinished(d.Status) {
		return spec, nil, fmt.Errorf("downtime %q is %s, and a finished window cannot be applied again: %w", d.Name, d.Status, ErrNotExportable)
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	if d.Reason != nil {
		spec.Reason = *d.Reason
	}
	if c := strings.TrimSpace(string(d.Condition)); c != "" && c != "null" && c != "{}" {
		spec.Condition = &runtime.RawExtension{Raw: append([]byte(nil), d.Condition...)}
	}
	byID := false
	for _, t := range d.Targets {
		target := o2operator.DowntimeTarget{Module: t.Module, IDs: t.IDs, Tags: t.Tags, SloMode: t.SloMode, IncidentMode: t.IncidentMode}
		if t.Folders.Kind == "some" {
			target.FolderIDs = t.Folders.FolderIDs
		}
		byID = byID || len(target.FolderIDs) > 0 || len(target.IDs) > 0
		spec.Targets = append(spec.Targets, target)
	}
	s := d.Schedule
	spec.Schedule = o2operator.DowntimeSchedule{Repeat: orDefault(s.Repeat, "none"), StartsAt: microsRFC3339(s.StartsAt),
		Timezone: orDefault(s.Timezone, "UTC"), StartTimeLocal: s.StartTimeLocal}
	if s.EndsAt != nil {
		spec.Schedule.EndsAt = microsRFC3339(*s.EndsAt)
	}
	// A one-time window's length is its start and end; the server fills duration_secs from them.
	if spec.Schedule.Repeat != "none" {
		spec.Schedule.DurationSecs = s.DurationSecs
		if len(s.Weekdays) > 0 {
			spec.Schedule.Weekdays = append([]int64(nil), s.Weekdays...)
		}
	}
	banner := d.ShowBanner
	spec.ShowBanner = &banner
	if n := d.Notifications; n != nil && len(n.Destinations) > 0 {
		on := map[string]bool{"started": n.Events.Started, "ending_soon": n.Events.EndingSoon, "ended": n.Events.Ended,
			"cancelled": n.Events.Cancelled, "extended": n.Events.Extended}
		notif := &o2operator.DowntimeNotifications{Destinations: n.Destinations, EndingSoonLeadSecs: n.EndingSoonLeadSecs}
		for _, e := range downtimeEventNames {
			if on[e] {
				notif.Events = append(notif.Events, e)
			}
		}
		if notif.EndingSoonLeadSecs == 0 {
			notif.EndingSoonLeadSecs = 600
		}
		spec.Notifications = notif
	}
	var notes []ExportNote
	if byID {
		notes = append(notes, ExportNote{Path: []string{"targets"}, Comment: "folders and items by ID; in another organization use folderNames and alertRefs"})
	}
	return spec, notes, nil
}

// DowntimeSpecCanonical is spec with its resolved targets as the server would store it.
func DowntimeSpecCanonical(spec *o2operator.OpenObserveDowntimeSpec, targets []DowntimeTarget) (o2operator.OpenObserveDowntimeSpec, error) {
	body, err := DowntimeFromSpec(spec, "", targets)
	if err != nil {
		return o2operator.OpenObserveDowntimeSpec{}, err
	}
	out, _, err := DowntimeSpecFromServer(body, spec.FolderName)
	if spec.FolderName == "" {
		out.FolderID = spec.FolderID
	}
	return out, err
}

// RegexPatternSpecFromServer maps a stored pattern to a RegexPattern spec.
func RegexPatternSpecFromServer(p RegexPattern) o2operator.OpenObserveRegexPatternSpec {
	return o2operator.OpenObserveRegexPatternSpec{Name: p.Name, Description: p.Description, Pattern: p.Pattern}
}

// StreamPatternAssociationSpecsFromServer maps one stream's associations to one spec each; patternRef names an exported pattern by ID, "" for none.
func StreamPatternAssociationSpecsFromServer(sa StreamAssociations, patternRef func(patternID string) string) []o2operator.OpenObserveStreamPatternAssociationSpec {
	out := make([]o2operator.OpenObserveStreamPatternAssociationSpec, 0, len(sa.Associations))
	for _, a := range sa.Associations {
		spec := o2operator.OpenObserveStreamPatternAssociationSpec{StreamName: sa.StreamName, StreamType: orDefault(sa.StreamType, "logs"),
			Field: a.Field, Policy: a.Policy, ApplyAt: orDefault(a.ApplyAt, "AtIngestion")}
		if patternRef != nil {
			spec.PatternRef = patternRef(a.PatternID)
		}
		if spec.PatternRef == "" {
			spec.PatternID = a.PatternID
		}
		out = append(out, spec)
	}
	return out
}

// OncallTeamSpecFromServer maps a team with its members, schedule, policy and channel to an OncallTeam spec.
func OncallTeamSpecFromServer(team OncallTeam, members []string, schedule *OncallSchedule, policy *OncallPolicyState, channel *OncallChannelState) (o2operator.OpenObserveOncallTeamSpec, []ExportNote) {
	spec := o2operator.OpenObserveOncallTeamSpec{Name: team.Name, Timezone: orDefault(team.Timezone, "UTC")}
	if team.Description != nil {
		spec.Description = *team.Description
	}
	var notes []ExportNote
	sorted := append([]string(nil), members...)
	sort.Strings(sorted)
	for _, m := range sorted {
		spec.Members = append(spec.Members, o2operator.OncallPerson{Email: m})
	}
	if len(spec.Members) > 0 {
		notes = append(notes, ExportNote{Path: []string{"members"}, Comment: "users' emails; emailFrom can read them from a Secret instead"})
	}
	if schedule != nil && len(schedule.Rotations) > 0 {
		spec.Schedule = OncallScheduleSpecFromServer(schedule, spec.Timezone)
	}
	if policy != nil && !policy.Generated {
		spec.EscalationPolicy = OncallPolicySpecFromServer(&policy.OncallPolicy)
	}
	if channel != nil && channel.Source == "team" {
		spec.Channel = &o2operator.OncallChannel{Destinations: channel.Destinations}
		if channel.SlackSameRoomDestination != nil {
			spec.Channel.SlackSameRoomDestination = *channel.SlackSameRoomDestination
		}
	}
	return spec, notes
}

// OncallTeamSpecCanonical is spec with people resolved to emails and its schedule and policy as the server would store them.
func OncallTeamSpecCanonical(spec *o2operator.OpenObserveOncallTeamSpec, email OncallEmailFunc) (o2operator.OpenObserveOncallTeamSpec, error) {
	out := *spec
	out.Timezone = orDefault(spec.Timezone, "UTC")
	members, err := oncallEmails("spec.members", spec.Members, email)
	if err != nil {
		return out, err
	}
	sort.Strings(members)
	out.Members = nil
	for _, m := range members {
		out.Members = append(out.Members, o2operator.OncallPerson{Email: m})
	}
	if spec.Schedule != nil {
		wire, err := OncallScheduleFromSpec(spec.Schedule, email)
		if err != nil {
			return out, err
		}
		out.Schedule = OncallScheduleSpecFromServer(wire, out.Timezone)
	}
	if spec.EscalationPolicy != nil {
		wire, err := OncallPolicyFromSpec(spec.EscalationPolicy, email)
		if err != nil {
			return out, err
		}
		out.EscalationPolicy = OncallPolicySpecFromServer(wire)
	}
	if spec.Channel != nil {
		ch := *spec.Channel
		if len(ch.Destinations) == 0 {
			ch.Destinations = nil
		}
		out.Channel = &ch
	}
	return out, nil
}

// OncallScheduleSpecFromServer maps a stored schedule to its spec; a timezone equal to the team's is left out.
func OncallScheduleSpecFromServer(s *OncallSchedule, teamTimezone string) *o2operator.OncallSchedule {
	out := &o2operator.OncallSchedule{}
	if s.Timezone != nil && *s.Timezone != "" && *s.Timezone != teamTimezone {
		out.Timezone = *s.Timezone
	}
	for _, r := range s.Rotations {
		rot := o2operator.OncallRotation{ID: r.ID, Name: r.Name}
		for _, sr := range r.ShiftRules {
			rule := o2operator.OncallShiftRule{Name: orDefault(sr.Name, "Base"), ShiftLength: shiftLengthText(sr.ShiftMicros),
				Anchor: microsRFC3339(sr.AnchorMicros), Priority: sr.Priority}
			for _, m := range sr.Members {
				rule.Members = append(rule.Members, o2operator.OncallPerson{Email: m})
			}
			if sr.StartsAt != nil {
				rule.StartsAt = microsRFC3339(*sr.StartsAt)
			}
			if sr.EndsAt != nil {
				rule.EndsAt = microsRFC3339(*sr.EndsAt)
			}
			for _, w := range sr.Restrictions {
				var days []string
				for _, d := range w.Days {
					if d >= 0 && int(d) < len(oncallDayNames) {
						days = append(days, oncallDayNames[d])
					}
				}
				rule.Restrictions = append(rule.Restrictions, o2operator.OncallRestriction{Days: days, StartTime: clockText(w.StartMinute), EndTime: clockText(w.EndMinute)})
			}
			rot.ShiftRules = append(rot.ShiftRules, rule)
		}
		out.Rotations = append(out.Rotations, rot)
	}
	return out
}

// OncallPolicySpecFromServer maps a stored escalation policy to its spec, with every L0 setting written out.
func OncallPolicySpecFromServer(p *OncallPolicy) *o2operator.OncallEscalationPolicy {
	l0 := p.L0
	triage, steps := l0.TriageBudgetSeconds, l0.MaxPromotionSteps
	promote, downgrade, suppress := l0.AllowPromotion, l0.AllowDowngrade, l0.AllowSuppress
	out := &o2operator.OncallEscalationPolicy{Destinations: p.Destinations, L0: &o2operator.OncallL0{
		Mode:                &o2operator.OncallL0Mode{P1: l0.Mode.P1, P2: l0.Mode.P2, P3: l0.Mode.P3, P4: l0.Mode.P4},
		TriageBudgetSeconds: &triage, MaxPromotionSteps: &steps, AllowPromotion: &promote, AllowDowngrade: &downgrade, AllowSuppress: &suppress,
	}}
	for _, r := range p.Rungs {
		rung := o2operator.OncallRung{Priority: r.Priority, Channels: r.Channels}
		for _, st := range r.Steps {
			step := o2operator.OncallStep{AfterSeconds: st.AfterMicros / 1_000_000}
			for _, t := range st.Targets {
				switch {
				case t.Kind == "rotation" && t.Mode == "all":
					step.EveryoneInRotationIDs = append(step.EveryoneInRotationIDs, t.RotationID)
				case t.Kind == "rotation":
					step.RotationIDs = append(step.RotationIDs, t.RotationID)
				case t.Kind == "user":
					step.Users = append(step.Users, o2operator.OncallPerson{Email: t.Email})
				case t.Kind == "whole_team":
					step.WholeTeam = true
				}
			}
			rung.Steps = append(rung.Steps, step)
		}
		out.Rungs = append(out.Rungs, rung)
	}
	return out
}

// OncallOwnershipRuleSpecFromServer maps a rule to its spec, naming the team by teamRef when it is exported too.
func OncallOwnershipRuleSpecFromServer(rule OncallOwnershipRule, teamRef string) o2operator.OpenObserveOncallOwnershipRuleSpec {
	spec := o2operator.OpenObserveOncallOwnershipRuleSpec{Dimensions: rule.Dimensions}
	if teamRef != "" {
		spec.TeamRef = teamRef
	} else {
		spec.TeamID = rule.TeamID
	}
	return spec
}

// IncidentIntegrationSpecFromServer maps an integration to its spec; the token is never exported.
func IncidentIntegrationSpecFromServer(in IncidentIntegration) (o2operator.OpenObserveIncidentIntegrationSpec, []ExportNote) {
	enabled := in.Enabled
	spec := o2operator.OpenObserveIncidentIntegrationSpec{Name: in.Name, SourceType: orDefault(in.SourceType, "auto"),
		Destinations: in.Destinations, Enabled: &enabled}
	if len(spec.Destinations) == 0 {
		spec.Destinations = nil
	}
	if c := strings.TrimSpace(string(in.Config)); c != "" && c != "null" && c != "{}" {
		spec.Config = &runtime.RawExtension{Raw: append([]byte(nil), in.Config...)}
	}
	notes := []ExportNote{{Path: []string{"name"}, Comment: "token not exported; add tokenSecretRef to have the operator write it to a Secret"}}
	return spec, notes
}

func optionalFloat(m map[string]interface{}, key string) *float64 {
	if v, ok := jsonFloat(m, key); ok {
		return &v
	}
	return nil
}

func microsRFC3339(micros int64) string {
	return time.UnixMicro(micros).UTC().Format(time.RFC3339)
}

// shiftLengthText writes a shift as the shortest Go duration, such as 168h or 12h30m.
func shiftLengthText(micros int64) string {
	s := (time.Duration(micros) * time.Microsecond).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func clockText(minutes int64) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}
