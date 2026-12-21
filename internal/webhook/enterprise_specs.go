package webhook

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// histogramOriginSecs is 2001-01-01T00:00:00Z, the origin OpenObserve buckets from; a histogram interval must divide it.
const histogramOriginSecs = 978307200

var (
	anomalyInterval = regexp.MustCompile(`^[0-9]+[smhd]$`)
	oncallEmail     = regexp.MustCompile(`^[^\s/@]+@[^\s/@]+$`)
	downtimeEvents  = map[string]bool{"started": true, "ending_soon": true, "ended": true, "cancelled": true, "extended": true}
	oncallDays      = map[string]bool{"mon": true, "tue": true, "wed": true, "thu": true, "fri": true, "sat": true, "sun": true}
	oncallChannels  = map[string]bool{"email": true, "sms": true, "voice": true, "slack": true, "webhook": true}
)

// anomalyAlertSpecErrors mirrors the rules terraform's openobserve_anomaly_alert checks before the server does.
func anomalyAlertSpecErrors(s *o2operator.OpenObserveAnomalyAlertSpec) []string {
	var errs []string
	if s.CustomSQL != "" && len(s.Filters) > 0 {
		errs = append(errs, "spec.customSql and spec.filters: set one query mode, not both")
	}
	if s.BandWidth != nil && s.AlertBudgetPerDay != nil {
		errs = append(errs, "spec.bandWidth and spec.alertBudgetPerDay: set one, not both")
	}
	if b := s.BandWidth; b != nil && (*b < 1 || *b > 10) {
		errs = append(errs, fmt.Sprintf("spec.bandWidth: %v must be between 1 and 10", *b))
	}
	if b := s.AlertBudgetPerDay; b != nil && (!(*b > 0) || math.IsInf(*b, 0)) {
		errs = append(errs, fmt.Sprintf("spec.alertBudgetPerDay: %v must be a finite number above 0", *b))
	}
	fire := 100.0
	if s.AlertWindowFirePct != nil {
		if fire = *s.AlertWindowFirePct; !(fire > 0 && fire <= 100) {
			errs = append(errs, fmt.Sprintf("spec.alertWindowFirePct: %v must be above 0 and at most 100", fire))
		}
	}
	if r := s.AlertWindowRecoverPct; r != nil {
		switch {
		case !(*r > 0):
			errs = append(errs, fmt.Sprintf("spec.alertWindowRecoverPct: %v must be above 0", *r))
		case *r > fire:
			errs = append(errs, fmt.Sprintf("spec.alertWindowRecoverPct: %v must not exceed alertWindowFirePct (%v)", *r, fire))
		}
	}
	field := s.DetectionFunctionField
	switch {
	case field != strings.TrimSpace(field):
		errs = append(errs, fmt.Sprintf("spec.detectionFunctionField: OpenObserve reads %q back trimmed; write %q", field, strings.TrimSpace(field)))
	case s.DetectionFunction == "count" && field != "":
		errs = append(errs, "spec.detectionFunctionField: count counts rows and reads no field; remove it")
	case s.DetectionFunction != "count" && field == "":
		errs = append(errs, fmt.Sprintf("spec.detectionFunctionField: %s aggregates a field, so it is required", s.DetectionFunction))
	}
	for _, f := range []struct{ name, v string }{{"histogramInterval", s.HistogramInterval}, {"scheduleInterval", s.ScheduleInterval}} {
		if _, ok := intervalSeconds(f.v); !ok {
			errs = append(errs, fmt.Sprintf("spec.%s: %q must be a whole number followed by s, m, h or d, such as 5m", f.name, f.v))
		}
	}
	if secs, ok := intervalSeconds(s.HistogramInterval); ok && secs > 0 && histogramOriginSecs%secs != 0 {
		errs = append(errs, fmt.Sprintf("spec.histogramInterval: %q does not divide OpenObserve's bucketing origin 2001-01-01T00:00:00Z; "+
			"use 5m, 10m, 15m, 30m, 1h, 2h, 3h, 4h, 6h, 12h or 1d", s.HistogramInterval))
	}
	return append(errs, lowercaseTagErrors("spec.tags", s.Tags)...)
}

// intervalSeconds parses OpenObserve's interval grammar, such as 30s, 5m, 1h or 1d.
func intervalSeconds(v string) (int64, bool) {
	if !anomalyInterval.MatchString(v) {
		return 0, false
	}
	unit := map[byte]int64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}[v[len(v)-1]]
	n, err := strconv.ParseInt(v[:len(v)-1], 10, 64)
	if err != nil || n > math.MaxInt64/unit {
		return 0, false
	}
	return n * unit, true
}

// lowercaseTagErrors refuses tags the server would store changed: empty, padded or not lowercase.
func lowercaseTagErrors(field string, tags []string) []string {
	var errs []string
	for _, t := range tags {
		if strings.TrimSpace(t) == "" {
			errs = append(errs, field+": OpenObserve drops an empty tag; remove it")
		} else if t != strings.ToLower(strings.TrimSpace(t)) {
			errs = append(errs, fmt.Sprintf("%s: OpenObserve stores tags lowercased and trimmed; write %q as %q", field, t, strings.ToLower(strings.TrimSpace(t))))
		}
	}
	return errs
}

// downtimeCondition is a dimension condition: a pair or a group of them.
type downtimeCondition struct {
	Type     string              `json:"type"`
	Op       string              `json:"op,omitempty"`
	Items    []downtimeCondition `json:"items,omitempty"`
	Key      string              `json:"key,omitempty"`
	Operator string              `json:"operator,omitempty"`
	Value    *string             `json:"value,omitempty"`
}

// downtimeSpecErrors mirrors the rules terraform's openobserve_downtime checks before the server does.
func downtimeSpecErrors(s *o2operator.OpenObserveDowntimeSpec) []string {
	var errs []string
	if s.Name != strings.TrimSpace(s.Name) {
		errs = append(errs, fmt.Sprintf("spec.name: %q has leading or trailing whitespace", s.Name))
	}
	errs = append(errs, downtimeTargetErrors(s.Targets)...)
	if s.Condition != nil && len(s.Condition.Raw) > 0 {
		if err := checkDowntimeConditionJSON(s.Condition.Raw); err != nil {
			errs = append(errs, "spec.condition: "+err.Error())
		} else if len(s.Targets) > 0 && !anyModuleWithDimensions(s.Targets) {
			errs = append(errs, "spec.condition: synthetic checks have no dimensions to narrow; narrow them by tags, folders or IDs")
		}
	}
	window, windowErrs := downtimeScheduleErrors(&s.Schedule)
	errs = append(errs, windowErrs...)
	if n := s.Notifications; n != nil {
		ending := false
		for _, e := range n.Events {
			if !downtimeEvents[e] {
				errs = append(errs, fmt.Sprintf("spec.notifications.events: %q is not started, ending_soon, ended, cancelled or extended", e))
			}
			ending = ending || e == "ending_soon"
		}
		lead := n.EndingSoonLeadSecs
		if lead == 0 {
			lead = 600
		}
		// A recurring full-day window is an hour short on a spring-forward day.
		maxLead := window
		if orDefault(s.Schedule.Repeat, "none") != "none" && window == 24*3600 {
			maxLead = window - 3600
		}
		switch {
		case ending && lead < 60:
			errs = append(errs, "spec.notifications.endingSoonLeadSecs: must be at least 60 with the ending_soon event")
		case ending && window > 0 && lead > maxLead:
			errs = append(errs, fmt.Sprintf("spec.notifications.endingSoonLeadSecs: %d (600 when unset) is longer than the window allows (%d)", lead, maxLead))
		}
	}
	return errs
}

func downtimeTargetErrors(targets []o2operator.DowntimeTarget) []string {
	var errs []string
	if len(targets) == 0 {
		return []string{"spec.targets: at least one target is required"}
	}
	seen := map[string]bool{}
	for i, t := range targets {
		at := fmt.Sprintf("spec.targets[%d]", i)
		if seen[t.Module] {
			errs = append(errs, fmt.Sprintf("%s.module: %s has two targets; use one target per module", at, t.Module))
		}
		seen[t.Module] = true
		if len(t.Tags) > 0 && t.Module != "alerts" && t.Module != "synthetics" {
			errs = append(errs, fmt.Sprintf("%s.tags: only alerts and synthetic checks have tags to narrow by", at))
		}
		if t.SloMode != "" && t.Module != "slos" {
			errs = append(errs, fmt.Sprintf("%s.sloMode: applies to the slos module only", at))
		}
		if t.IncidentMode != "" && t.IncidentMode != "muted" && t.Module != "alerts" {
			errs = append(errs, fmt.Sprintf("%s.incidentMode: applies to the alerts module only", at))
		}
		if len(t.AlertRefs) > 0 && t.Module != "alerts" {
			errs = append(errs, fmt.Sprintf("%s.alertRefs: applies to the alerts module only", at))
		}
		if len(t.FolderIDs)+len(t.FolderNames) > 50 {
			errs = append(errs, fmt.Sprintf("%s: at most 50 folders", at))
		}
		if len(t.IDs)+len(t.AlertRefs) > 200 {
			errs = append(errs, fmt.Sprintf("%s: at most 200 IDs", at))
		}
		errs = append(errs, lowercaseTagErrors(at+".tags", t.Tags)...)
	}
	return errs
}

// downtimeScheduleErrors mirrors the server's schedule rules and returns the window length when the spec decides it.
func downtimeScheduleErrors(s *o2operator.DowntimeSchedule) (int64, []string) {
	var errs []string
	repeat := orDefault(s.Repeat, "none")
	if _, err := time.LoadLocation(orDefault(s.Timezone, "UTC")); err != nil {
		errs = append(errs, fmt.Sprintf("spec.schedule.timezone: %q is not an IANA timezone", s.Timezone))
	}
	start, startErr := time.Parse(time.RFC3339, s.StartsAt)
	if startErr != nil {
		errs = append(errs, fmt.Sprintf("spec.schedule.startsAt: %q is not an RFC 3339 time such as 2026-12-01T22:00:00Z", s.StartsAt))
	}
	var end time.Time
	var endErr error
	if s.EndsAt != "" {
		if end, endErr = time.Parse(time.RFC3339, s.EndsAt); endErr != nil {
			errs = append(errs, fmt.Sprintf("spec.schedule.endsAt: %q is not an RFC 3339 time", s.EndsAt))
		} else if startErr == nil && end.UnixMicro() <= start.UnixMicro() {
			return 0, append(errs, "spec.schedule.endsAt: must be after startsAt")
		}
	}
	if repeat == "none" {
		if s.EndsAt == "" {
			errs = append(errs, "spec.schedule.endsAt: a one-time downtime needs an end")
		}
		if s.DurationSecs != 0 {
			errs = append(errs, "spec.schedule.durationSecs: a one-time downtime lasts from startsAt to endsAt; remove durationSecs")
		}
		if s.StartTimeLocal != "" || len(s.Weekdays) > 0 {
			errs = append(errs, "spec.schedule.startTimeLocal and weekdays: apply to daily and weekly downtimes only")
		}
		if startErr != nil || s.EndsAt == "" || endErr != nil {
			return 0, errs
		}
		span := (end.UnixMicro() - start.UnixMicro()) / 1_000_000
		if span < 60 || span > 7*24*3600 {
			return 0, append(errs, fmt.Sprintf("spec.schedule: the window lasts %d seconds; it must be between 1 minute and 7 days", span))
		}
		return span, errs
	}
	if s.StartTimeLocal == "" {
		errs = append(errs, "spec.schedule.startTimeLocal: a recurring downtime needs the time each window starts, as HH:MM")
	}
	if s.DurationSecs == 0 {
		errs = append(errs, "spec.schedule.durationSecs: a recurring downtime needs how long each window lasts")
	}
	gap := int64(24 * 3600)
	switch repeat {
	case "weekly":
		if len(s.Weekdays) == 0 {
			errs = append(errs, "spec.schedule.weekdays: a weekly downtime needs its days, 1 (Monday) to 7 (Sunday)")
			return s.DurationSecs, errs
		}
		for _, d := range s.Weekdays {
			if d < 1 || d > 7 {
				errs = append(errs, fmt.Sprintf("spec.schedule.weekdays: %d is not 1 (Monday) to 7 (Sunday)", d))
				return s.DurationSecs, errs
			}
		}
		gap = weeklyGapSecs(s.Weekdays)
	case "daily":
		if len(s.Weekdays) > 0 {
			errs = append(errs, "spec.schedule.weekdays: a daily downtime repeats every day; remove weekdays or repeat weekly")
		}
	}
	if s.DurationSecs > gap {
		errs = append(errs, fmt.Sprintf("spec.schedule.durationSecs: %d is longer than the %d seconds between window starts", s.DurationSecs, gap))
	}
	return s.DurationSecs, errs
}

// weeklyGapSecs is the shortest time between two window starts of a weekly schedule.
func weeklyGapSecs(days []int64) int64 {
	d := append([]int64(nil), days...)
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	uniq := d[:0]
	for i, v := range d {
		if i == 0 || v != d[i-1] {
			uniq = append(uniq, v)
		}
	}
	minGap := uniq[0] + 7 - uniq[len(uniq)-1]
	for i := 1; i < len(uniq); i++ {
		if g := uniq[i] - uniq[i-1]; g < minGap {
			minGap = g
		}
	}
	return minGap * 24 * 3600
}

func anyModuleWithDimensions(targets []o2operator.DowntimeTarget) bool {
	for _, t := range targets {
		if t.Module != "synthetics" {
			return true
		}
	}
	return false
}

// checkDowntimeConditionJSON checks a condition's shape; the server checks the keys, the depth and the = pairs.
func checkDowntimeConditionJSON(raw []byte) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var c downtimeCondition
	if err := dec.Decode(&c); err != nil {
		return fmt.Errorf("not a condition document: %v", err)
	}
	return checkDowntimeCondition(&c, "condition")
}

func checkDowntimeCondition(c *downtimeCondition, at string) error {
	switch c.Type {
	case "pair":
		switch {
		case strings.TrimSpace(c.Key) == "":
			return fmt.Errorf("%s is a pair with no key", at)
		case c.Key != strings.TrimSpace(c.Key):
			return fmt.Errorf("%s has key %q with surrounding spaces", at, c.Key)
		case c.Operator != "=" && c.Operator != "!=":
			return fmt.Errorf("%s has operator %q; it must be = or !=", at, c.Operator)
		case c.Value == nil:
			return fmt.Errorf("%s is a pair with no value", at)
		case c.Op != "" || c.Items != nil:
			return fmt.Errorf("%s is a pair, which takes key, operator and value only", at)
		}
	case "group":
		switch {
		case c.Op != "and" && c.Op != "or":
			return fmt.Errorf("%s is a group with op %q; it must be and or or", at, c.Op)
		case len(c.Items) == 0:
			return fmt.Errorf("%s is a group with no items", at)
		case c.Key != "" || c.Operator != "" || c.Value != nil:
			return fmt.Errorf("%s is a group, which takes op and items only", at)
		}
		for i := range c.Items {
			if err := checkDowntimeCondition(&c.Items[i], fmt.Sprintf("%s.items[%d]", at, i)); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%s has type %q; it must be pair or group", at, c.Type)
	}
	return nil
}

// regexPatternSpecErrors checks what the server refuses in a pattern; the expression itself is checked by the server's dialect.
func regexPatternSpecErrors(s *o2operator.OpenObserveRegexPatternSpec) []string {
	var errs []string
	if strings.TrimSpace(s.Name) == "" || strings.Contains(s.Name, ":") {
		errs = append(errs, "spec.name: must not be blank or contain ':'")
	}
	if s.Pattern == "" {
		errs = append(errs, "spec.pattern: required")
	}
	return errs
}

func patternAssociationSpecErrors(s *o2operator.OpenObserveStreamPatternAssociationSpec) []string {
	if (s.PatternRef == "") == (s.PatternID == "") {
		return []string{"spec.patternRef and spec.patternId: set exactly one"}
	}
	return nil
}

// oncallTeamSpecErrors mirrors the rules terraform's on-call team, member, schedule, policy and channel resources check.
func oncallTeamSpecErrors(s *o2operator.OpenObserveOncallTeamSpec) []string {
	var errs []string
	if s.Name != strings.TrimSpace(s.Name) || strings.TrimSpace(s.Name) == "" {
		errs = append(errs, fmt.Sprintf("spec.name: %q must not be blank or have leading or trailing whitespace", s.Name))
	}
	if _, err := time.LoadLocation(orDefault(s.Timezone, "UTC")); err != nil {
		errs = append(errs, fmt.Sprintf("spec.timezone: %q is not an IANA timezone", s.Timezone))
	}
	errs = append(errs, personErrors("spec.members", s.Members)...)
	rotations := map[string]bool{}
	if sch := s.Schedule; sch != nil {
		if sch.Timezone != "" {
			if _, err := time.LoadLocation(sch.Timezone); err != nil {
				errs = append(errs, fmt.Sprintf("spec.schedule.timezone: %q is not an IANA timezone", sch.Timezone))
			}
		}
		for i, rot := range sch.Rotations {
			at := fmt.Sprintf("spec.schedule.rotations[%d]", i)
			if rotations[strings.ToLower(rot.ID)] {
				errs = append(errs, fmt.Sprintf("%s.id: %q is used twice (ignoring case)", at, rot.ID))
			}
			rotations[strings.ToLower(rot.ID)] = true
			if rot.ID != strings.TrimSpace(rot.ID) || strings.TrimSpace(rot.Name) == "" {
				errs = append(errs, at+": id must not start or end with whitespace, and name must not be blank")
			}
			for j, sr := range rot.ShiftRules {
				errs = append(errs, shiftRuleErrors(fmt.Sprintf("%s.shiftRules[%d]", at, j), sr)...)
			}
		}
	}
	if p := s.EscalationPolicy; p != nil {
		errs = append(errs, policyErrors(p)...)
	}
	if c := s.Channel; c != nil && c.SlackSameRoomDestination != "" {
		found := false
		for _, d := range c.Destinations {
			found = found || d == c.SlackSameRoomDestination
		}
		if !found {
			errs = append(errs, "spec.channel.slackSameRoomDestination: must be one of spec.channel.destinations")
		}
	}
	return errs
}

// personErrors checks that each person has exactly one of email and emailFrom, and that no email is listed twice.
func personErrors(field string, people []o2operator.OncallPerson) []string {
	var errs []string
	seen := map[string]bool{}
	for i, p := range people {
		at := fmt.Sprintf("%s[%d]", field, i)
		switch {
		case (p.Email == "") == (p.EmailFrom == nil):
			errs = append(errs, at+": set exactly one of email and emailFrom")
		case p.Email != "" && !oncallEmail.MatchString(p.Email):
			errs = append(errs, at+".email: must be an email address")
		case p.Email != "" && seen[strings.ToLower(p.Email)]:
			errs = append(errs, at+".email: listed twice")
		}
		seen[strings.ToLower(p.Email)] = p.Email != ""
	}
	return errs
}

func shiftRuleErrors(at string, sr o2operator.OncallShiftRule) []string {
	errs := personErrors(at+".members", sr.Members)
	if len(sr.Members) == 0 {
		errs = append(errs, at+".members: at least one member is required")
	}
	if d, err := time.ParseDuration(sr.ShiftLength); err != nil || d <= 0 {
		errs = append(errs, fmt.Sprintf("%s.shiftLength: %q is not a positive Go duration such as 168h; days are not a unit", at, sr.ShiftLength))
	}
	if _, err := time.Parse(time.RFC3339, sr.Anchor); err != nil {
		errs = append(errs, fmt.Sprintf("%s.anchor: %q is not an RFC 3339 time", at, sr.Anchor))
	}
	var starts, ends time.Time
	var startErr, endErr error
	if sr.StartsAt != "" {
		if starts, startErr = time.Parse(time.RFC3339, sr.StartsAt); startErr != nil {
			errs = append(errs, at+".startsAt: not an RFC 3339 time")
		}
	}
	if sr.EndsAt != "" {
		if ends, endErr = time.Parse(time.RFC3339, sr.EndsAt); endErr != nil {
			errs = append(errs, at+".endsAt: not an RFC 3339 time")
		}
	}
	if sr.StartsAt != "" && sr.EndsAt != "" && startErr == nil && endErr == nil && !ends.After(starts) {
		errs = append(errs, at+".endsAt: must be after startsAt")
	}
	for k, w := range sr.Restrictions {
		for _, d := range w.Days {
			if !oncallDays[d] {
				errs = append(errs, fmt.Sprintf("%s.restrictions[%d].days: %q is not mon, tue, wed, thu, fri, sat or sun", at, k, d))
			}
		}
		if w.StartTime == w.EndTime {
			errs = append(errs, fmt.Sprintf("%s.restrictions[%d]: startTime equals endTime, so the window covers nothing", at, k))
		}
	}
	return errs
}

// policyErrors refuses rungs and steps out of order, steps that page nobody and personal channels without email.
func policyErrors(p *o2operator.OncallEscalationPolicy) []string {
	var errs []string
	last := int64(0)
	for i, rung := range p.Rungs {
		at := fmt.Sprintf("spec.escalationPolicy.rungs[%d]", i)
		if rung.Priority <= last {
			errs = append(errs, fmt.Sprintf("%s.priority: rungs are listed once per priority, in ascending order", at))
		}
		if rung.Priority > last {
			last = rung.Priority
		}
		hasEmail, personal := false, false
		for _, c := range rung.Channels {
			if !oncallChannels[c] {
				errs = append(errs, fmt.Sprintf("%s.channels: %q is not email, sms, voice, slack or webhook", at, c))
			}
			hasEmail = hasEmail || c == "email"
			personal = personal || c == "sms" || c == "voice" || c == "slack"
		}
		if len(rung.Steps) > 0 && len(rung.Channels) == 0 {
			errs = append(errs, at+".channels: a rung with steps pages someone, so it needs channels such as [email]")
		}
		if personal && !hasEmail {
			errs = append(errs, at+".channels: OpenObserve requires email with sms, voice or slack")
		}
		lastAfter := int64(-1)
		for j, st := range rung.Steps {
			sat := fmt.Sprintf("%s.steps[%d]", at, j)
			if st.AfterSeconds <= lastAfter {
				errs = append(errs, sat+".afterSeconds: steps fire in ascending order, one step per delay")
			}
			if st.AfterSeconds > lastAfter {
				lastAfter = st.AfterSeconds
			}
			if len(st.RotationIDs)+len(st.EveryoneInRotationIDs)+len(st.Users) == 0 && !st.WholeTeam {
				errs = append(errs, sat+": pages nobody; set rotationIds, everyoneInRotationIds, users or wholeTeam")
			}
			errs = append(errs, personErrors(sat+".users", st.Users)...)
		}
	}
	return errs
}

// ownershipRuleSpecErrors mirrors the dimension rules terraform's openobserve_oncall_ownership_rule checks.
func ownershipRuleSpecErrors(s *o2operator.OpenObserveOncallOwnershipRuleSpec) []string {
	var errs []string
	if (s.TeamRef == "") == (s.TeamID == "") {
		errs = append(errs, "spec.teamRef and spec.teamId: set exactly one")
	}
	if len(s.Dimensions) == 0 {
		errs = append(errs, "spec.dimensions: at least one dimension is required")
	}
	keys := make([]string, 0, len(s.Dimensions))
	for k := range s.Dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := s.Dimensions[k]
		switch {
		case k == "" || k != strings.TrimSpace(k):
			errs = append(errs, fmt.Sprintf("spec.dimensions: name %q must not be blank or have surrounding whitespace", k))
		case strings.TrimSpace(v) == "":
			errs = append(errs, fmt.Sprintf("spec.dimensions.%s: the value must not be blank", k))
		case v != strings.TrimSpace(v) || v != strings.ToLower(v):
			errs = append(errs, fmt.Sprintf("spec.dimensions.%s: the server stores values trimmed and lowercased; write %q", k, strings.ToLower(strings.TrimSpace(v))))
		case v == "*":
			errs = append(errs, fmt.Sprintf("spec.dimensions.%s: a bare * claims every value and is refused; nominate a default team instead", k))
		case strings.Contains(strings.TrimSuffix(v, "*"), "*"):
			errs = append(errs, fmt.Sprintf("spec.dimensions.%s: * may only be the last character, as in db-*", k))
		}
	}
	return errs
}

func incidentIntegrationSpecErrors(s *o2operator.OpenObserveIncidentIntegrationSpec) []string {
	var errs []string
	switch {
	case strings.TrimSpace(s.Name) == "":
		errs = append(errs, "spec.name: must not be blank")
	case s.Name == "default":
		errs = append(errs, "spec.name: default is the built-in integration every organization has and cannot be managed")
	}
	if s.Config != nil && len(s.Config.Raw) > 0 {
		var obj map[string]interface{}
		if err := json.Unmarshal(s.Config.Raw, &obj); err != nil || obj == nil {
			errs = append(errs, "spec.config: must be a JSON object")
		} else if _, ok := obj["destinations"]; ok {
			errs = append(errs, "spec.config: set spec.destinations instead of a destinations key in config")
		}
	}
	for _, d := range s.Destinations {
		if strings.TrimSpace(d) == "" {
			errs = append(errs, "spec.destinations: an empty destination name is not allowed")
		}
	}
	if r := s.TokenSecretRef; r != nil && orDefault(r.TokenKey, "token") == orDefault(r.URLKey, "url") {
		errs = append(errs, "spec.tokenSecretRef: tokenKey and urlKey must differ")
	}
	return errs
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
