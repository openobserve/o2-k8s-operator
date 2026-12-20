package webhook

import (
	"fmt"
	"strings"
	"unicode"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// keepFiringForMaxSecs is the server's ceiling on keepFiringFor.
const keepFiringForMaxSecs = 24 * 60 * 60

// alertSettingsErrors returns the combinations of the optional alert settings that OpenObserve refuses, so a bad
// spec is rejected at apply time with the field it names; unsynced is true until the alert exists on the server.
func alertSettingsErrors(alert *o2operator.OpenObserveAlert, unsynced bool) []string {
	var errs []string
	add := func(format string, args ...interface{}) { errs = append(errs, fmt.Sprintf(format, args...)) }
	s := alert.Spec
	qc := s.QueryCondition
	realTime := s.IsRealTime
	isTrue := func(b *bool) bool { return b != nil && *b }

	if s.RunbookURL != nil && *s.RunbookURL != "" {
		if problem := runbookURLProblem(*s.RunbookURL); problem != "" {
			add("spec.runbookUrl: %s; the server refuses a runbook link that is not an http:// or https:// URL with a host", problem)
		}
	}
	for field, v := range map[string]*string{"spec.oncallTeam": s.OncallTeam, "spec.template": s.Template} {
		if v != nil && *v != strings.TrimSpace(*v) {
			add("%s: %q has leading or trailing whitespace", field, *v)
		}
	}

	if s.PendingPeriodSec != nil && *s.PendingPeriodSec != 0 && realTime {
		add("spec.pendingPeriodSec: a real-time alert evaluates each record as it arrives, so it has no pending period")
	}
	if isTrue(s.NotifyOnRecovery) && realTime {
		add("spec.notifyOnRecovery: a real-time alert keeps no state between records, so it never recovers")
	}
	if s.KeepFiringFor != nil {
		switch secs := *s.KeepFiringFor; {
		case secs < 0 || secs > keepFiringForMaxSecs:
			add("spec.keepFiringFor: %d is outside 0 to %d seconds (one day)", secs, keepFiringForMaxSecs)
		case secs != 0 && realTime:
			add("spec.keepFiringFor: a real-time alert never recovers, so it cannot keep firing")
		}
	}
	if isTrue(s.SuppressRepeats) && realTime {
		add("spec.suppressRepeats: a real-time alert keeps no state, so it has no last notification to compare against")
	}
	if s.WarningDestinations != nil && len(*s.WarningDestinations) > 0 && realTime {
		add("spec.warningDestinations: a real-time alert has no warning level; set it to [] to clear the list")
	}
	if s.RecoveryDestinations != nil && len(*s.RecoveryDestinations) > 0 {
		switch {
		case realTime:
			add("spec.recoveryDestinations: a real-time alert never recovers, so it sends no recovery notification")
		case s.NotifyOnRecovery != nil && !*s.NotifyOnRecovery:
			add("spec.recoveryDestinations: notifyOnRecovery is false, so the server refuses recovery destinations")
		case s.NotifyOnRecovery == nil && unsynced:
			add("spec.recoveryDestinations: a new alert starts with recovery notifications off; set notifyOnRecovery: true")
		}
	}

	if s.TriggerCondition.WarningThreshold != nil && qc.Aggregation != nil {
		add("spec.triggerCondition.warningThreshold: on an aggregation alert the count threshold is coverage, not severity; " +
			"set spec.queryCondition.aggregation.warningValue instead")
	}
	if qc.Type != "promql" {
		if qc.PromQLWarningValue != nil {
			add("spec.queryCondition.promqlWarningValue: only applies to a promql alert")
		}
		if qc.PromQLMultiAlert != nil {
			add("spec.queryCondition.promqlMultiAlert: only applies to a promql alert")
		}
	}
	if agg := qc.Aggregation; agg != nil && isTrue(agg.MultiAlert) && qc.Type == "custom" && len(agg.GroupBy) == 0 {
		add("spec.queryCondition.aggregation.multiAlert: a custom multi-alert groups by groupBy, which must not be empty")
	}

	errs = append(errs, ruleModeErrors(alert)...)
	errs = append(errs, sloErrors(alert)...)
	return errs
}

// ruleModeErrors catches what the server refuses alongside promqlRuleMode.
func ruleModeErrors(alert *o2operator.OpenObserveAlert) []string {
	s := alert.Spec
	qc := s.QueryCondition
	if qc.PromQLRuleMode == nil || !*qc.PromQLRuleMode {
		return nil
	}
	if qc.Type != "promql" {
		return []string{"spec.queryCondition.promqlRuleMode: rule mode evaluates a PromQL expression, so it needs type promql"}
	}
	var errs []string
	if s.StreamType != "metrics" {
		errs = append(errs, "spec.queryCondition.promqlRuleMode: the server refuses rule mode unless streamType is metrics")
	}
	conflicts := []struct {
		set  bool
		name string
	}{
		{qc.PromQLCondition != nil && len(qc.PromQLCondition.Raw) > 0 && string(qc.PromQLCondition.Raw) != "null", "promqlCondition"},
		{qc.PromQLWarningValue != nil, "promqlWarningValue"},
		{qc.Aggregation != nil, "aggregation"},
		{len(qc.MultiTimeRange) > 0, "multiTimeRange"},
		{s.TriggerCondition.WarningThreshold != nil, "triggerCondition.warningThreshold"},
	}
	for _, c := range conflicts {
		if c.set {
			errs = append(errs, fmt.Sprintf("spec.queryCondition.promqlRuleMode: every series the expression returns is "+
				"firing, so the comparison belongs in promql itself; the server refuses %s alongside it", c.name))
		}
	}
	op, n := s.TriggerCondition.Operator, s.TriggerCondition.Threshold
	if op == "" {
		op = ">="
	}
	if op == ">=" && n == 0 {
		n = 1
	}
	if accepted := (op == ">=" && n == 1) || (op == ">" && n == 0); !accepted {
		errs = append(errs, fmt.Sprintf("spec.triggerCondition: rule mode fires when any series is returned, and the "+
			"server accepts only a >= 1 or > 0 trigger, not %s %d", op, n))
	}
	if s.PendingPeriodSec != nil && *s.PendingPeriodSec > 0 {
		if qc.PromQLMultiAlert == nil || !*qc.PromQLMultiAlert {
			errs = append(errs, "spec.queryCondition.promqlMultiAlert: with rule mode and a pendingPeriodSec the server "+
				"makes the alert a per-series multi-alert; set promqlMultiAlert: true")
		}
		if s.CreatesIncident != nil && *s.CreatesIncident {
			errs = append(errs, "spec.createsIncident: with rule mode and a pendingPeriodSec the alert is a multi-alert, "+
				"and the server refuses createsIncident on a multi-alert")
		}
	}
	return errs
}

// sloErrors checks an slo alert's condition the way the server does.
func sloErrors(alert *o2operator.OpenObserveAlert) []string {
	s := alert.Spec
	sc := s.QueryCondition.SloCondition
	if s.QueryCondition.Type != "slo" {
		if sc != nil {
			return []string{"spec.queryCondition.sloCondition: only applies when queryCondition.type is slo"}
		}
		return nil
	}
	if sc == nil {
		return []string{"spec.queryCondition.sloCondition: required when queryCondition.type is slo"}
	}
	var errs []string
	if (sc.SloID == "") == (sc.SloRef == "") {
		errs = append(errs, "spec.queryCondition.sloCondition: set exactly one of sloId (an OpenObserve SLO ID) and "+
			"sloRef (the name of an SLO resource in this namespace)")
	}
	if s.IsRealTime {
		errs = append(errs, "spec.isRealTime: an slo alert reads a precomputed objective and cannot be real-time")
	}
	if s.TriggerCondition.Threshold != 0 || s.TriggerCondition.Operator != "" {
		errs = append(errs, "spec.triggerCondition: an slo alert has no count gate; it is thresholded by "+
			"sloCondition.critical and compared by sloCondition.operator, so remove operator and threshold")
	}
	if sc.Critical <= 0 {
		errs = append(errs, "spec.queryCondition.sloCondition.critical: must be greater than zero")
	}
	switch sc.Kind {
	case "error_budget":
		if sc.LongWindowSecs != nil || sc.ShortWindowSecs != nil {
			errs = append(errs, "spec.queryCondition.sloCondition: longWindowSecs and shortWindowSecs only apply to "+
				"burn_rate; an error_budget alert measures over the SLO's own window")
		}
	case "burn_rate":
		if sc.LongWindowSecs == nil || sc.ShortWindowSecs == nil {
			errs = append(errs, "spec.queryCondition.sloCondition: a burn_rate alert needs both longWindowSecs and "+
				"shortWindowSecs; the short window must be at least twice the SLO's slice interval")
		}
	}
	return errs
}

// runbookURLProblem mirrors the server's runbook link rules and returns why raw is refused, or "".
func runbookURLProblem(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "the link is blank"
	}
	if len([]rune(raw)) > 2048 {
		return "the link is longer than 2048 characters"
	}
	if strings.ContainsFunc(raw, unicode.IsSpace) {
		return "the link contains whitespace"
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || (!strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https")) {
		return "the link must start with http:// or https://"
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	if host == "" {
		return "the link has no host"
	}
	return ""
}
