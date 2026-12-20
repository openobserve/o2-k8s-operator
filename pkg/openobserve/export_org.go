package openobserve

import (
	"fmt"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// orgObservePolicy is the management policy an exported singleton gets, so applying an export never overwrites by accident.
const orgObservePolicy = "Observe"

// orgObserveNote explains the exported management policy to whoever applies the file.
var orgObserveNote = ExportNote{Path: []string{"managementPolicy"},
	Comment: "Observe only reads and reports drift; switch to Enforce deliberately, it then overwrites the organization's values"}

// OrgSettingsSpecFromServer maps an organization's settings to an OrgSettings spec in Observe mode; read-only fields are left out.
func OrgSettingsSpecFromServer(s OrgSettings) (o2operator.OpenObserveOrgSettingsSpec, []ExportNote) {
	spec := o2operator.OpenObserveOrgSettingsSpec{
		ManagementPolicy: orgObservePolicy, ScrapeInterval: s.ScrapeInterval, TraceIDFieldName: s.TraceIDFieldName,
		SpanIDFieldName: s.SpanIDFieldName, ToggleIngestionLogs: s.ToggleIngestionLogs, EnableStreamingSearch: s.EnableStreamingSearch,
		LightModeThemeColor: s.LightModeThemeColor, DarkModeThemeColor: s.DarkModeThemeColor, MaxSeriesPerQuery: s.MaxSeriesPerQuery,
		UsageStreamEnabled: s.UsageStreamEnabled, RedInsightsEnabled: s.RedInsightsEnabled, AIRCAThreadToolOutput: s.AIRCAThreadToolOutput,
	}
	// An empty claim parser is the server's unset value, and open source refuses a write that only names it.
	if s.ClaimParserFunction != nil && *s.ClaimParserFunction != "" {
		spec.ClaimParserFunction = s.ClaimParserFunction
	}
	if s.CrossLinks != nil {
		links := make([]o2operator.OrgCrossLink, 0, len(*s.CrossLinks))
		for _, l := range *s.CrossLinks {
			link := o2operator.OrgCrossLink{Name: l.Name, URL: l.URL}
			for _, f := range l.Fields {
				link.Fields = append(link.Fields, f.Name)
			}
			links = append(links, link)
		}
		spec.CrossLinks = &links
	}
	return spec, []ExportNote{orgObserveNote}
}

// OrgSettingsFromSpec is the write of the fields the spec sets; a field it leaves out stays nil and so is kept.
func OrgSettingsFromSpec(s *o2operator.OpenObserveOrgSettingsSpec) OrgSettings {
	out := OrgSettings{
		ScrapeInterval: s.ScrapeInterval, TraceIDFieldName: s.TraceIDFieldName, SpanIDFieldName: s.SpanIDFieldName,
		ToggleIngestionLogs: s.ToggleIngestionLogs, EnableStreamingSearch: s.EnableStreamingSearch,
		LightModeThemeColor: s.LightModeThemeColor, DarkModeThemeColor: s.DarkModeThemeColor, MaxSeriesPerQuery: s.MaxSeriesPerQuery,
		UsageStreamEnabled: s.UsageStreamEnabled, RedInsightsEnabled: s.RedInsightsEnabled, AIRCAThreadToolOutput: s.AIRCAThreadToolOutput,
		ClaimParserFunction: s.ClaimParserFunction,
	}
	if s.CrossLinks != nil {
		links := make([]OrgSettingsCrossLink, 0, len(*s.CrossLinks))
		for _, l := range *s.CrossLinks {
			fields := []OrgSettingsCrossLinkField{}
			for _, f := range l.Fields {
				fields = append(fields, OrgSettingsCrossLinkField{Name: f})
			}
			links = append(links, OrgSettingsCrossLink{Name: l.Name, URL: l.URL, Fields: fields})
		}
		out.CrossLinks = &links
	}
	return out
}

// AlertCalibrationSpecFromServer maps an organization's alert calibration config to a spec in Observe mode.
func AlertCalibrationSpecFromServer(c AlertCalibrationConfig) (o2operator.OpenObserveAlertCalibrationConfigSpec, []ExportNote) {
	return o2operator.OpenObserveAlertCalibrationConfigSpec{ManagementPolicy: orgObservePolicy, Enabled: &c.Enabled,
		FrequencyMinutes: &c.FrequencyMinutes, WindowMinutes: &c.WindowMinutes}, []ExportNote{orgObserveNote}
}

// AlertCalibrationFromSpec is the spec with the server defaults for unset fields, as a PUT writes every field.
func AlertCalibrationFromSpec(s *o2operator.OpenObserveAlertCalibrationConfigSpec) AlertCalibrationConfig {
	out := AlertCalibrationConfig{Enabled: AlertCalibrationDefaultEnabled, FrequencyMinutes: AlertCalibrationDefaultFrequency,
		WindowMinutes: AlertCalibrationDefaultWindow}
	if s.Enabled != nil {
		out.Enabled = *s.Enabled
	}
	if s.FrequencyMinutes != nil {
		out.FrequencyMinutes = *s.FrequencyMinutes
	}
	if s.WindowMinutes != nil {
		out.WindowMinutes = *s.WindowMinutes
	}
	return out
}

// FleetSettingsBuiltinDefaults are the values the server stores for fleet settings left null.
func FleetSettingsBuiltinDefaults() FleetSettings {
	v := func(n int64) *int64 { return &n }
	return FleetSettings{HeartbeatIntervalSecs: v(30), OfflineHeartbeats: v(3), RetentionDays: v(30), OfflineRatioPercent: v(20),
		PhaseTimeoutSecs: v(1800), Gate: &FleetGate{ObserveSecs: 600, WindowSecs: 300, PassPercent: 95}}
}

// FleetSettingsWithDefaults fills the null fields of s with the built-in defaults, which is what the server stores for them.
func FleetSettingsWithDefaults(s FleetSettings) FleetSettings {
	d := FleetSettingsBuiltinDefaults()
	if s.HeartbeatIntervalSecs != nil {
		d.HeartbeatIntervalSecs = s.HeartbeatIntervalSecs
	}
	if s.OfflineHeartbeats != nil {
		d.OfflineHeartbeats = s.OfflineHeartbeats
	}
	if s.RetentionDays != nil {
		d.RetentionDays = s.RetentionDays
	}
	if s.OfflineRatioPercent != nil {
		d.OfflineRatioPercent = s.OfflineRatioPercent
	}
	if s.PhaseTimeoutSecs != nil {
		d.PhaseTimeoutSecs = s.PhaseTimeoutSecs
	}
	if s.Gate != nil {
		d.Gate = s.Gate
	}
	return d
}

// FleetSettingsFromValues converts spec settings to the API form; nil is every field null.
func FleetSettingsFromValues(v *o2operator.FleetSettingsValues) FleetSettings {
	if v == nil {
		return FleetSettings{}
	}
	out := FleetSettings{HeartbeatIntervalSecs: v.HeartbeatIntervalSecs, OfflineHeartbeats: v.OfflineHeartbeats,
		RetentionDays: v.RetentionDays, OfflineRatioPercent: v.OfflineRatioPercent, PhaseTimeoutSecs: v.PhaseTimeoutSecs}
	if v.Gate != nil {
		out.Gate = &FleetGate{ObserveSecs: v.Gate.ObserveSecs, WindowSecs: v.Gate.WindowSecs, PassPercent: v.Gate.PassPercent}
	}
	return out
}

// FleetSettingsValuesFromAPI converts API settings to the spec form; it returns nil when every field is null.
func FleetSettingsValuesFromAPI(s FleetSettings) *o2operator.FleetSettingsValues {
	if s == (FleetSettings{}) {
		return nil
	}
	out := &o2operator.FleetSettingsValues{HeartbeatIntervalSecs: s.HeartbeatIntervalSecs, OfflineHeartbeats: s.OfflineHeartbeats,
		RetentionDays: s.RetentionDays, OfflineRatioPercent: s.OfflineRatioPercent, PhaseTimeoutSecs: s.PhaseTimeoutSecs}
	if s.Gate != nil {
		out.Gate = &o2operator.FleetGate{ObserveSecs: s.Gate.ObserveSecs, WindowSecs: s.Gate.WindowSecs, PassPercent: s.Gate.PassPercent}
	}
	return out
}

// FleetSettingsSpecFromServer maps the organization's fleet settings to a FleetSettings spec in Observe mode.
func FleetSettingsSpecFromServer(s FleetOrgSettings) (o2operator.OpenObserveFleetSettingsSpec, []ExportNote) {
	spec := o2operator.OpenObserveFleetSettingsSpec{ManagementPolicy: orgObservePolicy, TargetCollectorVersion: s.TargetCollectorVersion,
		FleetDefaults: FleetSettingsValuesFromAPI(s.FleetDefaults)}
	if len(s.RestrictedComponents) > 0 {
		spec.RestrictedComponents = append([]string{}, s.RestrictedComponents...)
	}
	return spec, []ExportNote{orgObserveNote}
}

// FleetOrgSettingsFromSpec is the PUT for a FleetSettings spec; an unset field is null, the server's built-in default.
func FleetOrgSettingsFromSpec(s *o2operator.OpenObserveFleetSettingsSpec) FleetOrgSettings {
	return FleetOrgSettings{TargetCollectorVersion: s.TargetCollectorVersion, RestrictedComponents: append([]string{}, s.RestrictedComponents...),
		FleetDefaults: FleetSettingsFromValues(s.FleetDefaults)}
}

// FleetConfigSpecFromServer maps a configuration and the YAML of its latest version, or of its draft, to a FleetConfig spec with credentials withheld.
func FleetConfigSpecFromServer(d FleetConfigDetail, yaml string) (o2operator.OpenObserveFleetConfigSpec, []ExportNote, error) {
	redacted, n, err := FleetConfigYAMLRedact(yaml)
	if err != nil {
		return o2operator.OpenObserveFleetConfigSpec{}, nil, fmt.Errorf("%w: fleet configuration %s: %v", ErrNotExportable, d.ID, err)
	}
	spec := o2operator.OpenObserveFleetConfigSpec{ConfigID: d.ID, Description: d.Description, YAML: redacted, Adopt: true}
	notes := []ExportNote{{Path: []string{"adopt"}, Comment: "the configuration exists on the server; adopt lets the operator manage it"}}
	switch {
	case n > 0:
		notes = append(notes, ExportNote{Path: []string{"yaml"}, Secret: true,
			Comment: fmt.Sprintf("%d credentials are %s; o2 apply keeps the server's values, the operator needs the real ones", n, SecretPlaceholder)})
	case d.LatestVersion == 0:
		notes = append(notes, ExportNote{Path: []string{"yaml"}, Comment: "the unpublished draft; applying publishes it as version 1"})
	}
	return spec, notes, nil
}

// FleetSpecFromServer maps a fleet to a Fleet spec; fleetConfigRef names the exported FleetConfig of its configuration, or is empty.
func FleetSpecFromServer(f Fleet, fleetConfigRef string) (o2operator.OpenObserveFleetSpec, []ExportNote) {
	spec := o2operator.OpenObserveFleetSpec{Name: f.Name, Settings: FleetSettingsValuesFromAPI(f.Settings), Adopt: true}
	notes := []ExportNote{{Path: []string{"adopt"}, Comment: "the fleet exists on the server; adopt lets the operator manage it"}}
	if d := f.Desired(); d != nil {
		version := d.Version
		spec.ConfigVersion = &version
		if fleetConfigRef != "" {
			spec.FleetConfigRef = fleetConfigRef
		} else {
			spec.ConfigID = d.Config
		}
	}
	return spec, notes
}

// OncallRoutingSpecFromServer maps the routing config to a spec in Observe mode, by teamRef when set, else by team name; ok is false when no default team is set.
func OncallRoutingSpecFromServer(cfg OncallRoutingConfig, teamRef string) (o2operator.OpenObserveOncallRoutingConfigSpec, []ExportNote, bool) {
	if cfg.DefaultTeamID == nil || *cfg.DefaultTeamID == "" {
		return o2operator.OpenObserveOncallRoutingConfigSpec{}, nil, false
	}
	spec := o2operator.OpenObserveOncallRoutingConfigSpec{ManagementPolicy: orgObservePolicy}
	switch {
	case teamRef != "":
		spec.DefaultTeamRef = teamRef
	case cfg.DefaultTeamName != nil && *cfg.DefaultTeamName != "":
		spec.DefaultTeamName = *cfg.DefaultTeamName
	default:
		spec.DefaultTeamID = *cfg.DefaultTeamID
	}
	return spec, []ExportNote{orgObserveNote}, true
}
