package openobserve

import (
	"context"
	"strings"
	"testing"
)

func TestFleetOrgSettingsPutSendsEveryField(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/acme/fleet/settings": `{"target_collector_version":null,"restricted_components":[],"fleet_defaults":{"heartbeat_interval_secs":30}}`,
		"PUT /api/acme/fleet/settings": `{}`,
	})
	ctx := context.Background()
	got, err := c.GetFleetOrgSettings(ctx, "acme")
	if err != nil || *got.FleetDefaults.HeartbeatIntervalSecs != 30 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := c.PutFleetOrgSettings(ctx, "acme", FleetOrgSettings{}); err != nil {
		t.Fatal(err)
	}
	b := f.all()[1].Body
	if comps, ok := b["restricted_components"].([]interface{}); !ok || len(comps) != 0 {
		t.Fatalf("restricted_components = %v; the server needs a list", b["restricted_components"])
	}
	if _, ok := b["target_collector_version"]; !ok || b["target_collector_version"] != nil {
		t.Fatalf("body = %v; a null target means the built-in default and must be sent", b)
	}
}

func TestFleetSwitchedOffIsFeatureDisabled(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{
		"GET /config":                         `{"build_type":"enterprise"}`,
		"PUT /api/default/fleet/settings":     `503 fleet management is disabled`,
		"DELETE /api/default/fleet/fleets/F1": `503 fleet management is disabled`,
	})
	ctx := context.Background()
	if err := c.PutFleetOrgSettings(ctx, "default", FleetOrgSettings{}); !IsFeatureDisabled(err) || !strings.Contains(err.Error(), "O2_FLEET_ENABLED is false") {
		t.Fatalf("put err = %v", err)
	}
	if err := c.DeleteFleet(ctx, "default", "F1"); !IsFeatureDisabled(err) {
		t.Fatalf("delete err = %v", err)
	}
}

func TestFleetOnOpenSourceIsEnterpriseRequired(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /config": `{"build_type":"opensource"}`})
	if _, err := c.GetFleetOrgSettings(context.Background(), "default"); !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestFleetLifecycleCalls(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"POST /api/acme/fleet/fleets":            `{"id":"F1","name":"edge","settings":{}}`,
		"GET /api/acme/fleet/fleets/F1":          `{"id":"F1","name":"edge","settings":{"heartbeat_interval_secs":10},"state":{"desired":{"config":"otel","version":2}}}`,
		"PATCH /api/acme/fleet/fleets/F1":        `{}`,
		"PUT /api/acme/fleet/fleets/F1/settings": `{}`,
		"PUT /api/acme/fleet/fleets/F1/desired":  `{}`,
		"DELETE /api/acme/fleet/fleets/F1":       ``,
		"GET /api/acme/fleet/fleets/GONE":        `404 {"code":404,"message":"fleet not found"}`,
		"GET /api/acme/fleet/fleets":             `{"total":2,"items":[{"id":"default","name":"default"},{"id":"F1","name":"edge"}]}`,
	})
	ctx := context.Background()
	id, err := c.CreateFleet(ctx, "acme", "edge")
	if err != nil || id != "F1" {
		t.Fatalf("create = %q, %v", id, err)
	}
	fl, err := c.GetFleet(ctx, "acme", "F1")
	if err != nil || *fl.Settings.HeartbeatIntervalSecs != 10 || *fl.Desired() != (FleetVersion{"otel", 2}) {
		t.Fatalf("get = %+v, %v", fl, err)
	}
	if gone, err := c.GetFleet(ctx, "acme", "GONE"); gone != nil || err != nil {
		t.Fatalf("missing fleet = %+v, %v", gone, err)
	}
	if found, _ := c.FindFleet(ctx, "acme", "edge"); found == nil || found.ID != "F1" {
		t.Fatalf("find = %+v", found)
	}
	hb := int64(5)
	_ = c.RenameFleet(ctx, "acme", "F1", "edge2")
	_ = c.PutFleetSettings(ctx, "acme", "F1", FleetSettings{HeartbeatIntervalSecs: &hb})
	_ = c.SetFleetDesired(ctx, "acme", "F1", FleetVersion{"otel", 3})
	if err := c.DeleteFleet(ctx, "acme", "F1"); err != nil {
		t.Fatal(err)
	}
	calls := f.all()
	want := []string{"POST /api/acme/fleet/fleets", "GET /api/acme/fleet/fleets/F1", "GET /api/acme/fleet/fleets/GONE", "GET /api/acme/fleet/fleets",
		"PATCH /api/acme/fleet/fleets/F1", "PUT /api/acme/fleet/fleets/F1/settings", "PUT /api/acme/fleet/fleets/F1/desired", "DELETE /api/acme/fleet/fleets/F1"}
	for i, w := range want {
		if calls[i].Method+" "+calls[i].Path != w {
			t.Fatalf("call %d = %s %s, want %s", i, calls[i].Method, calls[i].Path, w)
		}
	}
	if calls[0].Body["name"] != "edge" || calls[4].Body["name"] != "edge2" || calls[5].Body["heartbeat_interval_secs"] != 5.0 ||
		calls[5].Body["gate"] != nil || calls[6].Body["config"] != "otel" || calls[6].Body["version"] != 3.0 {
		t.Fatalf("bodies = %+v", calls)
	}
}

func TestFleetConfigValidatePublishDelete(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"POST /api/acme/fleet/configs":               `{}`,
		"POST /api/acme/fleet/configs/validate":      `{"issues":{"":[{"severity":"error","text":"no pipelines"}],"p1":[{"severity":"warning","text":"w"}]}}`,
		"POST /api/acme/fleet/configs/otel/versions": `{"version":2,"warnings":{}}`,
		"GET /api/acme/fleet/configs/otel":           `{"id":"otel","description":"d","latest_version":2}`,
		"DELETE /api/acme/fleet/configs/otel":        `409 {"code":409,"message":"configuration otel is in use","references":{"fleets":1,"collectors":0,"rollouts":0,"tokens":0}}`,
	})
	ctx := context.Background()
	if err := c.CreateFleetConfig(ctx, "acme", "otel", "d", "receivers: {}"); err != nil {
		t.Fatal(err)
	}
	issues, err := c.ValidateFleetConfig(ctx, "acme", "receivers: {}")
	if err != nil || len(issues.Errors()) != 1 || issues.Errors()[0] != "no pipelines" {
		t.Fatalf("issues = %v, %v", issues, err)
	}
	v, err := c.PublishFleetConfigVersion(ctx, "acme", "otel", "y", "m")
	if err != nil || v != 2 {
		t.Fatalf("publish = %d, %v", v, err)
	}
	if got, _ := c.GetFleetConfig(ctx, "acme", "otel"); got == nil || got.LatestVersion != 2 {
		t.Fatalf("get = %+v", got)
	}
	err = c.DeleteFleetConfig(ctx, "acme", "otel")
	if !IsFleetInUse(err) {
		t.Fatalf("delete err = %v, want in use", err)
	}
	calls := f.all()
	if calls[0].Body["id"] != "otel" || calls[0].Body["yaml"] != "receivers: {}" || calls[2].Body["message"] != "m" || calls[2].Body["yaml"] != "y" {
		t.Fatalf("bodies = %+v", calls)
	}
}

func TestFleetPublishRefusalCarriesIssues(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{
		"POST /api/acme/fleet/configs/otel/versions": `422 {"code":422,"message":"invalid","issues":{"p":[{"severity":"error","text":"bad exporter"}]}}`,
	})
	_, err := c.PublishFleetConfigVersion(context.Background(), "acme", "otel", "y", "")
	issues, ok := FleetValidationIssues(err)
	if !ok || issues.Errors()[0] != "pipeline p: bad exporter" {
		t.Fatalf("issues = %v, %v (%v)", issues, ok, err)
	}
}

func TestFleetTokenSecretNeverInErrorsAndRevoke(t *testing.T) {
	const secret = "o2ft_supersecretvalue"
	c, f := orgKindServer(t, map[string]string{
		"POST /api/acme/fleet/tokens":           `{"id":"K1","name":"edge","prefix":"o2ft_sup","token":"` + secret + `","fleet":{"id":"F1"},"expires_at":1700000000000}`,
		"GET /api/acme/fleet/tokens":            `{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_sup","revoked":true,"fleet":{"id":"F1"}}]}`,
		"POST /api/acme/fleet/tokens/K1/revoke": `{}`,
	})
	ctx := context.Background()
	days := int64(7)
	tok, err := c.CreateFleetToken(ctx, "acme", FleetTokenRequest{Name: "edge", Fleet: "F1", ExpiresInDays: &days})
	if err != nil || tok.Token != secret || tok.ID != "K1" {
		t.Fatalf("create = %+v, %v", tok, err)
	}
	found, err := c.FindFleetToken(ctx, "acme", "K1")
	if err != nil || found == nil || !found.Revoked || found.Token != "" {
		t.Fatalf("find = %+v, %v", found, err)
	}
	if err := c.RevokeFleetToken(ctx, "acme", "K1"); err != nil {
		t.Fatal(err)
	}
	calls := f.all()
	if calls[0].Body["fleet"] != "F1" || calls[0].Body["expires_in_days"] != 7.0 || calls[1].Query != "offset=0&limit=1000" || calls[2].Path != "/api/acme/fleet/tokens/K1/revoke" {
		t.Fatalf("calls = %+v", calls)
	}

	bad, _ := orgKindServer(t, map[string]string{"POST /api/acme/fleet/tokens": `{"name":"edge","token":"` + secret + `"}`})
	_, err = bad.CreateFleetToken(ctx, "acme", FleetTokenRequest{Name: "edge", Fleet: "F1"})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("err = %v; a malformed create answer must fail without quoting the token", err)
	}
}
