package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// storedAnomaly is an anomaly config as the server answers a GET
const storedAnomaly = `{"anomaly_id":"A1","name":"an","description":"d","stream_name":"s","stream_type":"logs","query_mode":"filters",
"filters":[{"field":"service","operator":"=","value":"api"}],"custom_sql":null,"detection_function":"p95(latency)",
"histogram_interval":"5m","schedule_interval":"1h","detection_window_seconds":3900,"training_window_days":1,"retrain_interval_days":0,
"alert_budget_per_day":2.0,"band_width":null,"alert_direction":"above","alert_window_buckets":2,"alert_window_fire_pct":50.0,
"alert_window_recover_pct":null,"alert_enabled":false,"alert_destinations":["d1"],"folder_id":"f1","owner":"o@example.com",
"priority":3,"tags":["prod"],"enabled":false,"status":"waiting"}`

func TestAnomalyAlertSpecRoundTrip(t *testing.T) {
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(storedAnomaly), &raw); err != nil {
		t.Fatal(err)
	}
	spec, notes, err := AnomalyAlertSpecFromServer(raw, "Team")
	if err != nil {
		t.Fatal(err)
	}
	if spec.DetectionFunction != "p95" || spec.DetectionFunctionField != "latency" || spec.FolderName != "Team" || *spec.RetrainIntervalDays != 0 ||
		*spec.AlertEnabled || spec.Enabled || *spec.AlertWindowFirePct != 50 || spec.BandWidth != nil || *spec.Priority != 3 || spec.Owner != "" {
		t.Fatalf("unexpected spec %+v", spec)
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Comment, "owner") {
		t.Fatalf("want an owner note, got %+v", notes)
	}
	canonical, err := AnomalyAlertSpecCanonical(&spec)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(canonical, spec) {
		t.Fatalf("export then canonical form differ:\n%+v\n%+v", canonical, spec)
	}
	count := map[string]interface{}{"name": "c", "detection_function": "count(*)"}
	spec, _, _ = AnomalyAlertSpecFromServer(count, "")
	if spec.DetectionFunction != "count" || spec.DetectionFunctionField != "" || spec.FolderName != "" || *spec.RetrainIntervalDays != 7 || spec.TrainingWindowDays != 28 {
		t.Fatalf("count(*) and defaults: %+v", spec)
	}
}

func TestDowntimeSpecRoundTripAndFinishedSkipped(t *testing.T) {
	end := int64(1801216865000000)
	d := &Downtime{ID: "D1", Name: "dt", FolderID: "f1", Targets: []DowntimeTarget{{Module: "alerts", Folders: DowntimeTargetFolders{Kind: "some", FolderIDs: []string{"f1"}}, IDs: []string{"a1"}}},
		Schedule:      DowntimeSchedule{Repeat: "none", StartsAt: 1801213265000000, EndsAt: &end, Timezone: "UTC", DurationSecs: 3600, Weekdays: []int64{}},
		Notifications: &DowntimeNotifications{Destinations: []string{"x"}, Events: DowntimeEvents{Started: true, Ended: true}, EndingSoonLeadSecs: 600},
		Status:        "scheduled"}
	spec, notes, err := DowntimeSpecFromServer(d, "Ops")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Schedule.DurationSecs != 0 || spec.Schedule.StartsAt != "2027-01-29T09:01:05Z" || spec.FolderName != "Ops" ||
		!reflect.DeepEqual(spec.Notifications.Events, []string{"started", "ended"}) || len(notes) != 1 {
		t.Fatalf("unexpected spec %+v notes %+v", spec, notes)
	}
	canonical, err := DowntimeSpecCanonical(&spec, d.Targets)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(canonical, spec) {
		t.Fatalf("export then canonical form differ:\n%+v\n%+v", canonical, spec)
	}
	d.Status = "cancelled"
	if _, _, err := DowntimeSpecFromServer(d, ""); !errors.Is(err, ErrNotExportable) {
		t.Fatalf("a cancelled downtime must not be exported, got %v", err)
	}
}

func TestOncallTeamSpecRoundTrip(t *testing.T) {
	tz, desc := "UTC", "desc"
	start := int64(1798761600000000)
	sched := &OncallSchedule{Timezone: &tz, Rotations: []OncallRotation{{ID: "primary", Name: "Primary", ShiftRules: []OncallShiftRule{{
		Name: "Base", Members: []string{"a@example.com"}, ShiftMicros: 604800000000, AnchorMicros: start,
		Restrictions: []OncallTimeWindow{{Days: []int64{0, 6}, StartMinute: 540, EndMinute: 1440}}}}}}}
	policy := &OncallPolicyState{OncallPolicy: OncallPolicy{L0: OncallL0Defaults(), Destinations: []string{}, Rungs: []OncallPolicyRung{{Priority: 1, Channels: []string{"email"},
		Steps: []OncallPolicyStep{{AfterMicros: 600000000, Targets: []OncallPolicyTarget{{Kind: "rotation", RotationID: "primary"}, {Kind: "user", Email: "a@example.com"}, {Kind: "whole_team"}}}}}}}}
	channel := &OncallChannelState{Destinations: []string{"hook"}, Source: "team"}
	team := OncallTeam{ID: "T1", Name: "team", Timezone: "UTC", Description: &desc}
	spec, notes := OncallTeamSpecFromServer(team, []string{"b@example.com", "a@example.com"}, sched, policy, channel)
	if spec.Schedule == nil || spec.Schedule.Timezone != "" || spec.Schedule.Rotations[0].ShiftRules[0].ShiftLength != "168h" ||
		!reflect.DeepEqual(spec.Schedule.Rotations[0].ShiftRules[0].Restrictions[0].Days, []string{"mon", "sun"}) ||
		spec.Schedule.Rotations[0].ShiftRules[0].Restrictions[0].EndTime != "24:00" || spec.Members[0].Email != "a@example.com" ||
		spec.EscalationPolicy == nil || !spec.EscalationPolicy.Rungs[0].Steps[0].WholeTeam || spec.Channel == nil || len(notes) != 1 {
		t.Fatalf("unexpected spec %+v", spec)
	}
	canonical, err := OncallTeamSpecCanonical(&spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(canonical, spec) {
		t.Fatalf("export then canonical form differ:\n%+v\n%+v", canonical, spec)
	}
	policy.Generated = true
	channel.Source = "policy"
	spec, _ = OncallTeamSpecFromServer(team, nil, nil, policy, channel)
	if spec.EscalationPolicy != nil || spec.Channel != nil || spec.Schedule != nil {
		t.Fatalf("the server's generated policy and an inherited channel are not exported: %+v", spec)
	}
	byFile := o2operator.OpenObserveOncallTeamSpec{Name: "t", Members: []o2operator.OncallPerson{{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "s", Key: "k"}}}}
	resolved, err := OncallTeamSpecCanonical(&byFile, func(_ string, p o2operator.OncallPerson) (string, error) { return " c@example.com\n", nil })
	if err != nil || resolved.Members[0].Email != "c@example.com" || resolved.Timezone != "UTC" {
		t.Fatalf("emailFrom: %+v %v", resolved, err)
	}
	if _, err := OncallTeamSpecCanonical(&byFile, nil); err == nil {
		t.Fatal("emailFrom without a resolver must fail")
	}
}

func TestAssociationOwnershipAndIntegrationMappers(t *testing.T) {
	sa := StreamAssociations{StreamName: "s", StreamType: "logs", Associations: []PatternAssociation{{Field: "m", PatternID: "p1", Policy: "Redact"}, {Field: "n", PatternID: "p2", Policy: "Hash", ApplyAt: "Both"}}}
	specs := StreamPatternAssociationSpecsFromServer(sa, func(id string) string {
		if id == "p1" {
			return "emails"
		}
		return ""
	})
	if len(specs) != 2 || specs[0].PatternRef != "emails" || specs[0].PatternID != "" || specs[0].ApplyAt != "AtIngestion" || specs[1].PatternID != "p2" || specs[1].PatternRef != "" {
		t.Fatalf("associations: %+v", specs)
	}
	rule := OncallOwnershipRule{ID: "R1", TeamID: "T1", Dimensions: map[string]string{"service": "api*"}}
	if s := OncallOwnershipRuleSpecFromServer(rule, "team"); s.TeamRef != "team" || s.TeamID != "" {
		t.Fatalf("ownership with teamRef: %+v", s)
	}
	if s := OncallOwnershipRuleSpecFromServer(rule, ""); s.TeamID != "T1" {
		t.Fatalf("ownership with teamId: %+v", s)
	}
	spec, notes := IncidentIntegrationSpecFromServer(IncidentIntegration{ID: "I1", Name: "ii", Token: "o2iat_secret", Config: json.RawMessage(`{}`), Enabled: false})
	out, _ := json.Marshal(spec)
	if strings.Contains(string(out), "o2iat_secret") || spec.TokenSecretRef != nil || spec.Config != nil || *spec.Enabled || len(notes) != 1 {
		t.Fatalf("integration: %s %+v", out, notes)
	}
}

func TestEnterpriseReadCalls(t *testing.T) {
	ctx := context.Background()
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/org1/oncall/teams":                         func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[{"id":"T1","name":"t"}]`) },
		"GET /api/org1/oncall/teams/T1/schedule":             func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `null`) },
		"GET /api/org1/oncall/teams/T1/policy":               func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"rungs":[],"ladder_is_generated":true}`) },
		"GET /api/org1/oncall/teams/T1/channel":              func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"destinations":[],"source":"policy"}`) },
		"GET /api/v2/org1/incidents/integrations/I1/senders": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"senders":[]}`) },
		"GET /api/org1/streams": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"list":[{"name":"a","stream_type":"logs"},{"name":"b","stream_type":"logs","pattern_associations":[{"field":"m","pattern_id":"p1","policy":"Redact","apply_at":"AtSearch"}]}]}`)
		},
		"GET /api/org1/anomaly_detection/A1": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, storedAnomaly) },
	})
	teams, err := c.ListOncallTeams(ctx, "org1")
	if err != nil || len(teams) != 1 {
		t.Fatalf("teams: %v %v", teams, err)
	}
	if s, err := c.GetOncallSchedule(ctx, "org1", "T1"); err != nil || s != nil {
		t.Fatalf("a team without a schedule: %v %v", s, err)
	}
	if p, err := c.GetOncallPolicy(ctx, "org1", "T1"); err != nil || !p.Generated {
		t.Fatalf("policy: %+v %v", p, err)
	}
	if ch, err := c.GetOncallChannel(ctx, "org1", "T1"); err != nil || ch.Source != "policy" {
		t.Fatalf("channel: %+v %v", ch, err)
	}
	if s, err := c.IncidentIntegrationSenders(ctx, "org1", "I1"); err != nil || !strings.Contains(string(s), "senders") {
		t.Fatalf("senders: %s %v", s, err)
	}
	list, err := c.ListStreamPatternAssociations(ctx, "org1", "logs")
	if err != nil || len(list) != 1 || list[0].StreamName != "b" || list[0].Associations[0].ApplyAt != "AtSearch" {
		t.Fatalf("associations: %+v %v", list, err)
	}
	if got := rec.find("GET", "/api/org1/streams"); len(got) != 1 || !strings.Contains(got[0].Query, "type=logs") || !strings.Contains(got[0].Query, "fetchSchema=false") {
		t.Fatalf("stream list query: %+v", got)
	}
	a, err := c.GetAnomalyRaw(ctx, "org1", "A1")
	if err != nil || jsonString(a, "anomaly_id") != "A1" {
		t.Fatalf("anomaly: %v %v", a, err)
	}
	if missing, err := c.GetAnomalyRaw(ctx, "org1", "A2"); missing != nil || err != nil {
		t.Fatalf("a missing anomaly config reads as nil, got %v %v", missing, err)
	}
	for _, m := range rec.requests {
		if m.Method != http.MethodGet {
			t.Fatalf("a read sent %s %s", m.Method, m.Path)
		}
	}
}

func TestEnterpriseRawWrites(t *testing.T) {
	ctx := context.Background()
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"POST /api/org1/anomaly_detection":   func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"anomaly_id":"A9"}`) },
		"PUT /api/org1/anomaly_detection/A9": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) },
		"POST /api/v2/org1/downtimes":        func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"id":"D9"}`) },
		"PUT /api/v2/org1/downtimes/D9":      func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) },
	})
	if id, err := c.CreateAnomalyRaw(ctx, "org1", json.RawMessage(`{"name":"x"}`)); err != nil || id != "A9" {
		t.Fatalf("anomaly create: %s %v", id, err)
	}
	if err := c.UpdateAnomalyRaw(ctx, "org1", "A9", json.RawMessage(`{"name":"y"}`)); err != nil {
		t.Fatal(err)
	}
	if id, err := c.CreateDowntimeRaw(ctx, "org1", json.RawMessage(`{"name":"x"}`)); err != nil || id != "D9" {
		t.Fatalf("downtime create: %s %v", id, err)
	}
	if err := c.UpdateDowntimeRaw(ctx, "org1", "D9", json.RawMessage(`{"name":"y"}`)); err != nil {
		t.Fatal(err)
	}
	if got := rec.find("PUT", "/api/org1/anomaly_detection/A9"); len(got) != 1 || string(got[0].Body) != `{"name":"y"}` {
		t.Fatalf("anomaly update body: %+v", got)
	}
}
