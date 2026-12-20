package openobserve

import (
	"encoding/base64"
	"fmt"
	"unicode/utf8"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// exportableQueryTypes are the alert query types the Alert CRD can express.
var exportableQueryTypes = map[string]bool{"custom": true, "sql": true, "promql": true, "slo": true}

// AlertSpecFromServer maps a stored alert (GET /api/v2/{org}/alerts/{id}) to an Alert spec in folderName.
// Settings at their server default are left unset, so applying the spec keeps whatever the server holds for them.
func AlertSpecFromServer(alert map[string]interface{}, folderName string) (o2operator.OpenObserveAlertSpec, []ExportNote, error) {
	name := jsonString(alert, "name")
	spec := o2operator.OpenObserveAlertSpec{
		Name:         name,
		StreamName:   jsonString(alert, "stream_name"),
		StreamType:   jsonString(alert, "stream_type"),
		Enabled:      jsonBool(alert, "enabled"),
		Destinations: jsonStrings(alert, "destinations"),
		Description:  jsonString(alert, "description"),
		IsRealTime:   jsonBool(alert, "is_real_time"),
		RowTemplate:  jsonString(alert, "row_template"),
	}
	if spec.Destinations == nil {
		spec.Destinations = []string{}
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	if spec.RowTemplate != "" && NormalizeRowTemplateType(jsonString(alert, "row_template_type")) == "Json" {
		spec.RowTemplateType = "Json"
	}
	if tz, ok := jsonInt(alert, "tz_offset"); ok && tz != 0 {
		v := int32(tz)
		spec.TzOffset = &v
	}
	if attrs := jsonObject(alert, "context_attributes"); len(attrs) > 0 {
		for _, k := range sortedKeys(attrs) {
			spec.ContextAttributes = append(spec.ContextAttributes, o2operator.ContextAttribute{Name: k, Key: k, Value: jsonString(attrs, k)})
		}
	}
	setAlertOptionalFields(&spec, alert)

	qc, notes, err := alertQueryFromServer(jsonObject(alert, "query_condition"), spec.IsRealTime)
	if err != nil {
		return spec, nil, fmt.Errorf("alert %q: %w", name, err)
	}
	spec.QueryCondition = qc
	spec.TriggerCondition = alertTriggerFromServer(jsonObject(alert, "trigger_condition"))
	if t := jsonString(alert, "incident_title_template"); t != "" {
		notes = append(notes, ExportNote{Path: []string{"name"}, Comment: "the incident title template is kept by updates but has no CRD field, so a new alert does not get it"})
	}
	return spec, notes, nil
}

// setAlertOptionalFields copies the optional settings that differ from the server's defaults.
func setAlertOptionalFields(spec *o2operator.OpenObserveAlertSpec, alert map[string]interface{}) {
	if s := jsonString(alert, "template"); s != "" {
		spec.Template = &s
	}
	if v, ok := jsonInt(alert, "pending_period_sec"); ok && v != 0 {
		spec.PendingPeriodSec = &v
	}
	if jsonBool(alert, "notify_on_recovery") {
		t := true
		spec.NotifyOnRecovery = &t
	}
	if v := jsonStrings(alert, "recovery_destinations"); len(v) > 0 {
		spec.RecoveryDestinations = &v
	}
	if v, ok := jsonInt(alert, "keep_firing_for"); ok && v != 0 {
		spec.KeepFiringFor = &v
	}
	if jsonBool(alert, "suppress_repeats") {
		t := true
		spec.SuppressRepeats = &t
	}
	if v := jsonStrings(alert, "warning_destinations"); len(v) > 0 {
		spec.WarningDestinations = &v
	}
	if s := jsonString(alert, "runbook_url"); s != "" {
		spec.RunbookURL = &s
	}
	if v, ok := jsonInt(alert, "priority"); ok && v != 0 {
		spec.Priority = &v
	}
	if v := jsonStrings(alert, "tags"); len(v) > 0 {
		spec.Tags = &v
	}
	if jsonBool(alert, "creates_incident") {
		t := true
		spec.CreatesIncident = &t
	}
	if v := jsonStrings(alert, "workflows"); len(v) > 0 {
		spec.Workflows = &v
	}
	if s := jsonString(alert, "oncall_team"); s != "" {
		spec.OncallTeam = &s
	}
}

// alertQueryFromServer maps a stored query_condition to the CRD's QueryCondition.
func alertQueryFromServer(qc map[string]interface{}, realTime bool) (o2operator.QueryCondition, []ExportNote, error) {
	out := o2operator.QueryCondition{Type: jsonString(qc, "type")}
	if out.Type == "" {
		out.Type = "custom"
	}
	if !exportableQueryTypes[out.Type] {
		return out, nil, fmt.Errorf("query type %q %w", out.Type, ErrNotExportable)
	}
	out.SQL = jsonString(qc, "sql")
	out.PromQL = jsonString(qc, "promql")
	out.SearchEventType = jsonString(qc, "search_event_type")
	var notes []ExportNote
	vrl, decoded := decodeVRL(jsonString(qc, "vrl_function"))
	out.VRLFunction = vrl
	if !decoded {
		notes = append(notes, ExportNote{Path: []string{"queryCondition", "vrlFunction"}, Comment: "the server's value is not base64 VRL and is exported as stored"})
	}
	var err error
	if out.Type == "custom" {
		if out.Conditions, err = rawExtension(qc["conditions"]); err != nil {
			return out, nil, err
		}
	}
	ruleMode := jsonBool(qc, "promql_rule_mode")
	if out.Type == "promql" && !ruleMode {
		if out.PromQLCondition, err = rawExtension(qc["promql_condition"]); err != nil {
			return out, nil, err
		}
	}
	if items, ok := qc["multi_time_range"].([]interface{}); ok {
		for _, item := range items {
			if m, ok := item.(map[string]interface{}); ok {
				out.MultiTimeRange = append(out.MultiTimeRange, o2operator.TimeRangeOffset{Offset: jsonString(m, "offSet")})
			}
		}
	}
	if v, ok := jsonFloat(qc, "promql_warning_value"); ok {
		out.PromQLWarningValue = &v
	}
	if ruleMode {
		out.PromQLRuleMode = &ruleMode
	}
	if jsonBool(qc, "promql_multi_alert") {
		t := true
		out.PromQLMultiAlert = &t
	}
	if sc := jsonObject(qc, "slo_condition"); sc != nil {
		out.SloCondition = sloConditionFromServer(sc)
	}
	if agg := jsonObject(qc, "aggregation"); agg != nil && !realTime {
		out.Aggregation = aggregationFromServer(agg)
	}
	return out, notes, nil
}

// decodeVRL undoes the base64 the server stores VRL in; false means the value was not base64 text and is returned as is.
func decodeVRL(stored string) (string, bool) {
	if stored == "" {
		return "", true
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || !utf8.Valid(raw) {
		return stored, false
	}
	return string(raw), true
}

// aggregationFromServer maps a stored aggregation; a having value that is not a number is left out.
func aggregationFromServer(agg map[string]interface{}) *o2operator.Aggregation {
	out := &o2operator.Aggregation{GroupBy: jsonStrings(agg, "group_by"), Function: jsonString(agg, "function")}
	if having := jsonObject(agg, "having"); having != nil && jsonString(having, "column") != "" {
		value, _ := jsonFloat(having, "value")
		out.Having = &o2operator.HavingCondition{
			Column:     jsonString(having, "column"),
			Operator:   jsonString(having, "operator"),
			Value:      value,
			IgnoreCase: jsonBool(having, "ignore_case"),
		}
	}
	if v, ok := jsonFloat(agg, "warning_value"); ok {
		out.WarningValue = &v
	}
	if jsonBool(agg, "multi_alert") {
		t := true
		out.MultiAlert = &t
	}
	return out
}

// sloConditionFromServer maps a stored slo_condition.
func sloConditionFromServer(sc map[string]interface{}) *o2operator.SloCondition {
	critical, _ := jsonFloat(sc, "critical")
	out := &o2operator.SloCondition{
		SloID:    jsonString(sc, "slo_id"),
		Kind:     jsonString(sc, "kind"),
		Operator: jsonString(sc, "operator"),
		Critical: critical,
	}
	if v, ok := jsonFloat(sc, "warning"); ok {
		out.Warning = &v
	}
	if v, ok := jsonInt(sc, "long_window_secs"); ok {
		out.LongWindowSecs = &v
	}
	if v, ok := jsonInt(sc, "short_window_secs"); ok {
		out.ShortWindowSecs = &v
	}
	if jsonBool(sc, "multi_alert") {
		t := true
		out.MultiAlert = &t
	}
	return out
}

// alertTriggerFromServer maps a stored trigger_condition.
func alertTriggerFromServer(tc map[string]interface{}) o2operator.TriggerCondition {
	out := o2operator.TriggerCondition{
		FrequencyType: jsonString(tc, "frequency_type"),
		Cron:          jsonString(tc, "cron"),
		Operator:      jsonString(tc, "operator"),
		Timezone:      jsonString(tc, "timezone"),
		AlignTime:     jsonBool(tc, "align_time"),
	}
	out.Frequency, _ = jsonInt(tc, "frequency")
	out.Period, _ = jsonInt(tc, "period")
	out.Silence, _ = jsonInt(tc, "silence")
	out.Threshold, _ = jsonInt(tc, "threshold")
	if out.FrequencyType == "" {
		out.FrequencyType = "minutes"
	}
	if v, ok := jsonInt(tc, "tolerance_in_secs"); ok {
		out.ToleranceInSecs = &v
	}
	if v, ok := jsonInt(tc, "warning_threshold"); ok {
		out.WarningThreshold = &v
	}
	if v, ok := tc["notify_on_warning"].(bool); ok && !v {
		out.NotifyOnWarning = &v
	}
	return out
}

// CanonicalAlertSpec returns spec as the server would store and export it, for comparing a file with the server.
// Folder fields are left as given, because resolving them needs the server.
func CanonicalAlertSpec(spec o2operator.OpenObserveAlertSpec) (o2operator.OpenObserveAlertSpec, error) {
	alert := &o2operator.OpenObserveAlert{Spec: *spec.DeepCopy()}
	alert.Spec.FolderName, alert.Spec.FolderID = "", "default"
	payload, err := (&Client{}).buildAlertPayload("default", alert)
	if err != nil {
		return spec, err
	}
	stored, err := toJSONMap(payload)
	if err != nil {
		return spec, err
	}
	out, _, err := AlertSpecFromServer(stored, "")
	if err != nil {
		return spec, err
	}
	out.ConfigRef, out.Org, out.FolderName, out.FolderID = spec.ConfigRef, spec.Org, spec.FolderName, spec.FolderID
	keepUnsetOptional(&out, &spec)
	return out, nil
}

// keepUnsetOptional copies the optional settings as the original spec gives them: unset ones keep the server's value.
func keepUnsetOptional(out, orig *o2operator.OpenObserveAlertSpec) {
	out.Template, out.PendingPeriodSec, out.NotifyOnRecovery = orig.Template, orig.PendingPeriodSec, orig.NotifyOnRecovery
	out.RecoveryDestinations, out.KeepFiringFor, out.SuppressRepeats = orig.RecoveryDestinations, orig.KeepFiringFor, orig.SuppressRepeats
	out.WarningDestinations, out.RunbookURL, out.Priority = orig.WarningDestinations, orig.RunbookURL, orig.Priority
	out.Tags, out.CreatesIncident, out.Workflows, out.OncallTeam = orig.Tags, orig.CreatesIncident, orig.Workflows, orig.OncallTeam
	q, oq := &out.QueryCondition, &orig.QueryCondition
	q.PromQLWarningValue, q.PromQLRuleMode, q.PromQLMultiAlert = oq.PromQLWarningValue, oq.PromQLRuleMode, oq.PromQLMultiAlert
	if oq.SloCondition == nil {
		q.SloCondition = nil
	}
	out.TriggerCondition.WarningThreshold = orig.TriggerCondition.WarningThreshold
	out.TriggerCondition.NotifyOnWarning = orig.TriggerCondition.NotifyOnWarning
	if q.Aggregation != nil && oq.Aggregation != nil {
		q.Aggregation.WarningValue, q.Aggregation.MultiAlert = oq.Aggregation.WarningValue, oq.Aggregation.MultiAlert
	}
}
