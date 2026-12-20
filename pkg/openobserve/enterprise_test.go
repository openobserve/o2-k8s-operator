package openobserve

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// enterpriseServer answers /config with buildType and every other path with status and body.
func enterpriseServer(t *testing.T, buildType string, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			fmt.Fprintf(w, `{"build_type":%q}`, buildType)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "u", "p", "", true)
}

func TestEnterpriseFeaturesOnServersWithoutThem(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, build string
		status      int
		body        string
		call        func(*Client) error
		required    bool
		disabled    bool
	}{
		{"downtimes on open source", "opensource", 403, `{"code":403,"message":"Not Supported"}`,
			func(c *Client) error { _, err := c.ListDowntimes(ctx, "default"); return err }, true, false},
		{"anomaly route missing on open source", "opensource", 401, `Unauthorized Access`,
			func(c *Client) error { _, err := c.ListAnomalies(ctx, "default"); return err }, true, false},
		{"anomaly get on open source is not a missing object", "opensource", 404, `{"code":404,"message":"Organization not found"}`,
			func(c *Client) error { _, err := c.GetAnomaly(ctx, "default", "A1"); return err }, true, false},
		{"on-call route missing on an enterprise build", "enterprise", 404, ``,
			func(c *Client) error { _, err := c.FindOncallTeam(ctx, "default", "t"); return err }, false, true},
		{"incidents switched off", "enterprise", 403, `{"code":403,"message":"External alert sources not enabled"}`,
			func(c *Client) error { _, err := c.IncidentIntegrationExists(ctx, "default", "I1"); return err }, false, true},
		{"anomaly detection switched off", "enterprise", 403, `{"code":403,"message":"Anomaly detection is disabled"}`,
			func(c *Client) error { _, err := c.ListAnomalies(ctx, "default"); return err }, false, true},
		{"regex patterns on open source", "opensource", 401, `Unauthorized Access`,
			func(c *Client) error { _, err := c.ListRegexPatterns(ctx, "default"); return err }, true, false},
		{"bad credentials on an enterprise server stay an error", "enterprise", 401, `Unauthorized Access`,
			func(c *Client) error { _, err := c.ListRegexPatterns(ctx, "default"); return err }, false, false},
	}
	for _, tc := range cases {
		err := tc.call(enterpriseServer(t, tc.build, tc.status, tc.body))
		if err == nil {
			t.Errorf("%s: want an error", tc.name)
			continue
		}
		if IsEnterpriseRequired(err) != tc.required || IsFeatureDisabled(err) != tc.disabled {
			t.Errorf("%s: required=%v disabled=%v, want %v %v: %v", tc.name, IsEnterpriseRequired(err), IsFeatureDisabled(err), tc.required, tc.disabled, err)
		}
	}
}

func TestMissingObjectsReadAsNil(t *testing.T) {
	ctx := context.Background()
	if a, err := enterpriseServer(t, "enterprise", 404, `{"code":404,"message":"Anomaly config not found: A1"}`).GetAnomaly(ctx, "default", "A1"); a != nil || err != nil {
		t.Errorf("missing anomaly config: %v %v", a, err)
	}
	if d, err := enterpriseServer(t, "enterprise", 404, `{"code":404,"message":"Downtime not found"}`).GetDowntime(ctx, "default", "D1"); d != nil || err != nil {
		t.Errorf("missing downtime: %v %v", d, err)
	}
	if team, err := enterpriseServer(t, "enterprise", 404, `{"code":404,"message":"on-call team x not found"}`).GetOncallTeam(ctx, "default", "x"); team != nil || err != nil {
		t.Errorf("missing team: %v %v", team, err)
	}
	if ok, err := enterpriseServer(t, "enterprise", 404, `{"code":404,"message":"Integration not found"}`).IncidentIntegrationExists(ctx, "default", "I1"); ok || err != nil {
		t.Errorf("missing integration: %v %v", ok, err)
	}
}

func TestAnomalyFromSpec(t *testing.T) {
	fire, recoverPct := 50.0, 25.0
	spec := &o2operator.OpenObserveAnomalyAlertSpec{Name: "a", StreamName: "app", DetectionFunction: "avg", DetectionFunctionField: "took",
		HistogramInterval: "5m", ScheduleInterval: "10m", DetectionWindowSeconds: 900, TrainingWindowDays: 1, AlertWindowFirePct: &fire,
		AlertWindowRecoverPct: &recoverPct, Filters: []o2operator.AnomalyFilter{{Field: "level", Operator: "=", Value: "error"}}}
	create := AnomalyFromSpec(spec, "F1", true, true)
	if create.StreamName != "app" || create.StreamType != "logs" || create.ScheduleInterval != "10m" || create.QueryMode != "filters" ||
		len(*create.Filters) != 1 || *create.DetectionFunctionField != "took" || create.RetrainIntervalDays != 7 || !create.AlertEnabled ||
		create.AlertDirection != "both" || create.AlertWindowBuckets != 1 || create.AlertWindowFirePct != 50 || create.FolderID != "F1" {
		t.Fatalf("create body = %+v", create)
	}
	update := AnomalyFromSpec(spec, "F1", false, false)
	if update.StreamName != "" || update.ScheduleInterval != "" {
		t.Fatalf("an update must not send the stream or an unchanged schedule: %+v", update)
	}
	spec.CustomSQL = "SELECT 1"
	if sql := AnomalyFromSpec(spec, "F1", false, false); sql.QueryMode != "custom_sql" || sql.Filters != nil || *sql.CustomSQL != "SELECT 1" {
		t.Fatalf("custom sql body = %+v", sql)
	}
}

func TestDowntimeFromSpec(t *testing.T) {
	spec := &o2operator.OpenObserveDowntimeSpec{Name: "d", Schedule: o2operator.DowntimeSchedule{StartsAt: "2030-01-01T00:00:00Z", EndsAt: "2030-01-01T01:00:00Z"},
		Notifications: &o2operator.DowntimeNotifications{Destinations: []string{"d1"}, Events: []string{"started", "ending_soon"}}}
	got, err := DowntimeFromSpec(spec, "F1", []DowntimeTarget{{Module: "alerts", Folders: DowntimeTargetFolders{Kind: "all"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Schedule.Repeat != "none" || got.Schedule.Timezone != "UTC" || got.Schedule.StartsAt != 1893456000000000 || *got.Schedule.EndsAt != 1893459600000000 ||
		!got.ShowBanner || got.Notifications.EndingSoonLeadSecs != 600 || !got.Notifications.Events.EndingSoon || got.Notifications.Events.Ended {
		t.Fatalf("downtime = %+v %+v", got, got.Schedule)
	}
	if _, err := DowntimeFromSpec(&o2operator.OpenObserveDowntimeSpec{Schedule: o2operator.DowntimeSchedule{StartsAt: "tomorrow"}}, "", nil); err == nil ||
		!strings.Contains(err.Error(), "startsAt") {
		t.Fatalf("a bad start must be refused, got %v", err)
	}
}
