package openobserve

import (
	"encoding/json"
	"fmt"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Server defaults an export leaves out, so applying the spec keeps them.
const (
	defaultSLOSliceSecs            = 300
	defaultSyntheticWaitBeforeSecs = 5
	defaultSyntheticAlertIfFails   = 1
	defaultCompositeStalePolicy    = "use_last_state"
)

// CompositeAlertSpecFromServer maps a stored composite to a CompositeAlert spec in folderName whose children are
// named by alert ID, so the expression is the server's canonical one.
func CompositeAlertSpecFromServer(ca *CompositeAlert, folderName string) (o2operator.OpenObserveCompositeAlertSpec, []ExportNote) {
	spec := o2operator.OpenObserveCompositeAlertSpec{
		Name: ca.Name, Expression: ca.CompositeCondition.Expression, Enabled: ca.Enabled, Destinations: ca.Destinations,
		ContextAttributes: ca.ContextAttributes, Silence: ca.TriggerCondition.Silence, PendingPeriodSec: ca.PendingPeriodSec,
		Priority: ca.Priority, Tags: ca.Tags,
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	if ca.Description != nil {
		spec.Description = *ca.Description
	}
	if ca.Template != nil {
		spec.Template = *ca.Template
	}
	if !ca.CompositeCondition.WarningCountsAsFiring {
		off := false
		spec.WarningCountsAsFiring = &off
	}
	if p := ca.CompositeCondition.StaleChildPolicy; p != "" && p != defaultCompositeStalePolicy {
		spec.StaleChildPolicy = p
	}
	ids, err := CompositeOperands(ca.CompositeCondition.Expression)
	if err != nil {
		ids = nil
		for _, c := range ca.Children {
			ids = append(ids, c.AlertID)
		}
	}
	names := map[string]string{}
	for _, c := range ca.Children {
		if c.Name != nil {
			names[c.AlertID] = *c.Name
		}
	}
	var described []string
	for _, id := range ids {
		spec.Children = append(spec.Children, o2operator.CompositeAlertChild{AlertID: id})
		if n := names[id]; n != "" {
			described = append(described, fmt.Sprintf("%s is %q", id, n))
		}
	}
	var notes []ExportNote
	if len(described) > 0 {
		notes = append(notes, ExportNote{Path: []string{"children"}, Comment: "children by alert ID: " + strings.Join(described, ", ")})
	}
	return spec, notes
}

// SLOSpecFromServer maps a stored SLO to an SLO spec in folderName; an alert indicator names its alert by ID.
func SLOSpecFromServer(slo *SLO, folderName string) (o2operator.OpenObserveSLOSpec, error) {
	spec := o2operator.OpenObserveSLOSpec{
		Name: slo.Name, Description: slo.Description, Target: slo.Target, WindowSecs: slo.WindowSecs,
		GroupBy: slo.GroupBy, Tags: slo.Tags, Enabled: slo.Enabled,
	}
	if len(spec.Tags) == 0 {
		spec.Tags = nil
	}
	if slo.SliceIntervalSecs != defaultSLOSliceSecs {
		spec.SliceIntervalSecs = slo.SliceIntervalSecs
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	var config map[string]interface{}
	if err := json.Unmarshal(slo.Config, &config); err != nil {
		return spec, fmt.Errorf("SLO %q: the indicator config is not a JSON object: %w", slo.Name, err)
	}
	switch slo.SliType {
	case "count":
		count, err := sloCountFromServer(config)
		if err != nil {
			return spec, fmt.Errorf("SLO %q: %w", slo.Name, err)
		}
		spec.SLI.Count = count
	case "time_slice":
		threshold, _ := jsonFloat(config, "threshold")
		spec.SLI.TimeSlice = &o2operator.SLOTimeSliceIndicator{
			Stream: jsonString(config, "stream"), StreamType: jsonString(config, "stream_type"),
			QueryLanguage: jsonString(config, "query_language"), Query: jsonString(config, "query"), Scope: jsonString(config, "scope"),
			Comparator: jsonString(config, "comparator"), Threshold: threshold, AbsentIsBad: jsonBool(config, "absent_is_bad"),
		}
	case "alert":
		spec.SLI.Alert = &o2operator.SLOAlertIndicator{AlertID: jsonString(config, "alert_id")}
	default:
		return spec, fmt.Errorf("SLO %q: indicator type %q %w", slo.Name, slo.SliType, ErrNotExportable)
	}
	return spec, nil
}

func sloCountFromServer(config map[string]interface{}) (*o2operator.SLOCountIndicator, error) {
	source := jsonObject(config, "source")
	query := jsonObject(source, "query")
	switch mode := jsonString(source, "mode"); mode {
	case "single_query":
		return &o2operator.SLOCountIndicator{SingleQuery: &o2operator.SLOSingleQuery{
			Stream: jsonString(query, "stream"), StreamType: jsonString(query, "stream_type"),
			Scope: jsonString(query, "scope"), GoodExpr: jsonString(query, "good_expr"),
		}}, nil
	case "dual_query":
		side := func(key string) o2operator.SLOCountQuery {
			q := jsonObject(query, key)
			return o2operator.SLOCountQuery{Stream: jsonString(q, "stream"), StreamType: jsonString(q, "stream_type"), SQL: jsonString(q, "sql")}
		}
		return &o2operator.SLOCountIndicator{DualQuery: &o2operator.SLODualQuery{Good: side("good"), Total: side("total")}}, nil
	case "prom_ql":
		return &o2operator.SLOCountIndicator{PromQL: &o2operator.SLOPromQLQuery{Good: jsonString(query, "good"), Total: jsonString(query, "total")}}, nil
	default:
		return nil, fmt.Errorf("count source mode %q %w", mode, ErrNotExportable)
	}
}

// SyntheticSpecFromServer maps a stored check to a Synthetic spec in folderName; known credentials become Secret references named
// SecretPlaceholder (auth, cookies, variables) or SecretPlaceholder (config, and the target URL's password and query credentials).
func SyntheticSpecFromServer(s *Synthetic, folderName string) (o2operator.OpenObserveSyntheticSpec, []ExportNote, error) {
	spec := o2operator.OpenObserveSyntheticSpec{
		Name: s.Name, Description: s.Description, Tags: s.Tags, Type: s.Type, Target: s.Target, TzOffset: s.TzOffset,
		Locations: s.Locations, Enabled: s.Enabled, Destinations: s.Destinations, Template: s.Template, Retries: s.Retries,
		CooldownMins: s.CooldownMins, CollectRUMData: s.CollectRUMData, SessionReplay: s.SessionReplay,
		Frequency: o2operator.SyntheticFrequency{Type: s.Frequency.Type, Interval: s.Frequency.Interval, Cron: s.Frequency.Cron, Timezone: s.Frequency.Timezone},
	}
	if len(spec.Tags) == 0 {
		spec.Tags = nil
	}
	if len(spec.Destinations) == 0 {
		spec.Destinations = nil
	}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	if s.WaitBeforeRetrySecs != defaultSyntheticWaitBeforeSecs {
		v := s.WaitBeforeRetrySecs
		spec.WaitBeforeRetrySecs = &v
	}
	if s.AlertIfFails != defaultSyntheticAlertIfFails {
		v := s.AlertIfFails
		spec.AlertIfFails = &v
	}
	var notes []ExportNote
	if target, redacted := redactSyntheticTarget(s.Target); redacted {
		spec.Target = target
		notes = append(notes, ExportNote{Path: []string{"target"}, Secret: true,
			Comment: "URL credentials not exported: put the real ones here; an update keeps the server's while this placeholder is left"})
	}
	if len(s.Config) > 0 && string(s.Config) != "null" {
		var config interface{}
		if err := json.Unmarshal(s.Config, &config); err != nil {
			return spec, nil, fmt.Errorf("synthetic %q: config is not JSON: %w", s.Name, err)
		}
		redacted := false
		forEachSyntheticConfigSecret(s.Type, config, func(_ []string, value string, set func(string)) {
			if value != "" {
				set(SecretPlaceholder)
				redacted = true
			}
		})
		raw, err := rawExtension(config)
		if err != nil {
			return spec, nil, err
		}
		spec.Config = raw
		if redacted {
			notes = append(notes, ExportNote{Path: []string{"config"}, Secret: true,
				Comment: "header values and other credentials in config are not exported; replace " + SecretPlaceholder + " with them"})
		}
	}
	if a := s.Auth; a != nil {
		spec.Auth = &o2operator.SyntheticAuth{Type: a.Type, SecretName: a.SecretName}
		switch a.Type {
		case "basic":
			spec.Auth.SecretRef = &o2operator.SyntheticAuthSecretRef{Name: SecretPlaceholder}
			notes = append(notes, ExportNote{Path: []string{"auth"}, Secret: true,
				Comment: "credentials not exported: name the Secret holding username and password"})
		case "bearer":
			spec.Auth.SecretRef = &o2operator.SyntheticAuthSecretRef{Name: SecretPlaceholder}
			notes = append(notes, ExportNote{Path: []string{"auth"}, Secret: true, Comment: "token not exported: name the Secret holding token"})
		}
	}
	for _, c := range s.Cookies {
		spec.Cookies = append(spec.Cookies, o2operator.SyntheticCookie{Name: c.Name, Domain: c.Domain, Path: c.Path, HTTPOnly: c.HTTPOnly,
			Secure: c.Secure, ValueFrom: o2operator.SyntheticSecretKeyRef{Name: SecretPlaceholder, Key: c.Name}})
	}
	if len(s.Cookies) > 0 {
		notes = append(notes, ExportNote{Path: []string{"cookies"}, Secret: true,
			Comment: "cookie values not exported: name the Secret holding them, keyed by cookie name"})
	}
	for _, v := range s.Variables {
		spec.Variables = append(spec.Variables, o2operator.SyntheticVariable{Name: v.Name, Secure: v.Secure, Example: v.Example,
			ValueFrom: &o2operator.SyntheticSecretKeyRef{Name: SecretPlaceholder, Key: v.Name}})
	}
	if len(s.Variables) > 0 {
		notes = append(notes, ExportNote{Path: []string{"variables"}, Secret: true,
			Comment: "variable values not exported: name the Secret holding them, keyed by variable name"})
	}
	return spec, notes, nil
}

// SyntheticConfigFromSpec returns a Synthetic spec's config as the API takes it, {} when unset.
func SyntheticConfigFromSpec(config *runtime.RawExtension) json.RawMessage {
	if config == nil || len(config.Raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(config.Raw)
}
