package openobserve

import (
	"reflect"
	"testing"
)

func TestOrgSingletonMappersRoundTrip(t *testing.T) {
	interval, trace, empty := int64(15), "trace_id", ""
	links := []OrgSettingsCrossLink{{Name: "t", URL: "https://example.com/{trace_id}", Fields: []OrgSettingsCrossLinkField{{Name: "trace_id"}}}}
	ro := true
	server := OrgSettings{ScrapeInterval: &interval, TraceIDFieldName: &trace, ClaimParserFunction: &empty, CrossLinks: &links, StreamingAggregationEnabled: &ro}
	spec, notes := OrgSettingsSpecFromServer(server)
	if spec.ManagementPolicy != "Observe" || len(notes) != 1 || notes[0].Path[0] != "managementPolicy" || spec.ClaimParserFunction != nil {
		t.Fatalf("spec %+v notes %+v", spec, notes)
	}
	back := OrgSettingsFromSpec(&spec)
	server.ClaimParserFunction, server.StreamingAggregationEnabled = nil, nil
	if !reflect.DeepEqual(OrgSettingsFields(back), OrgSettingsFields(server)) {
		t.Fatalf("round trip %v != %v", OrgSettingsFields(back), OrgSettingsFields(server))
	}
	cal := AlertCalibrationConfig{Enabled: false, FrequencyMinutes: 60, WindowMinutes: 10}
	cspec, _ := AlertCalibrationSpecFromServer(cal)
	if AlertCalibrationFromSpec(&cspec) != cal || cspec.ManagementPolicy != "Observe" {
		t.Fatalf("calibration %+v", cspec)
	}
	v := int64(45)
	fs := FleetOrgSettings{RestrictedComponents: []string{"debug"}, FleetDefaults: FleetSettings{HeartbeatIntervalSecs: &v}}
	fspec, _ := FleetSettingsSpecFromServer(fs)
	if got := FleetOrgSettingsFromSpec(&fspec); !reflect.DeepEqual(got, fs) {
		t.Fatalf("fleet settings %+v != %+v", got, fs)
	}
	if d := FleetSettingsWithDefaults(FleetSettings{HeartbeatIntervalSecs: &v}); *d.HeartbeatIntervalSecs != 45 || *d.OfflineHeartbeats != 3 || d.Gate.PassPercent != 95 {
		t.Fatalf("defaults %+v", d)
	}
	if FleetSettingsValuesFromAPI(FleetSettings{}) != nil {
		t.Fatal("all-null settings map to nil")
	}
}

func TestFleetAndRoutingMappers(t *testing.T) {
	f := Fleet{ID: "1", Name: "edge"}
	f.State = &struct {
		Desired *FleetVersion `json:"desired"`
	}{Desired: &FleetVersion{Config: "c", Version: 3}}
	spec, _ := FleetSpecFromServer(f, "")
	if spec.ConfigID != "c" || *spec.ConfigVersion != 3 || spec.FleetConfigRef != "" || !spec.Adopt {
		t.Fatalf("spec %+v", spec)
	}
	spec, _ = FleetSpecFromServer(f, "c-ref")
	if spec.ConfigID != "" || spec.FleetConfigRef != "c-ref" {
		t.Fatalf("spec %+v", spec)
	}
	d := FleetConfigDetail{FleetConfigSummary: FleetConfigSummary{ID: "c", Description: "x"}}
	cspec, notes, err := FleetConfigSpecFromServer(d, "a: 1\n")
	if err != nil || cspec.ConfigID != "c" || cspec.YAML != "a: 1\n" || len(notes) != 2 {
		t.Fatalf("config %+v %+v", cspec, notes)
	}
	id, name := "T1", "team"
	if _, _, ok := OncallRoutingSpecFromServer(OncallRoutingConfig{}, ""); ok {
		t.Fatal("no default team exports nothing")
	}
	r, _, ok := OncallRoutingSpecFromServer(OncallRoutingConfig{DefaultTeamID: &id, DefaultTeamName: &name}, "")
	if !ok || r.DefaultTeamName != "team" || r.ManagementPolicy != "Observe" {
		t.Fatalf("routing %+v", r)
	}
	r, _, _ = OncallRoutingSpecFromServer(OncallRoutingConfig{DefaultTeamID: &id, DefaultTeamName: &name}, "team-ref")
	if r.DefaultTeamRef != "team-ref" || r.DefaultTeamName != "" {
		t.Fatalf("routing %+v", r)
	}
}
