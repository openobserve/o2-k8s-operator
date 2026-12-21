package openobserve

import (
	"context"
	"testing"
)

func TestOncallRoutingSetAndClear(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/acme/oncall/routing/config": `{"org_id":"acme","default_team_id":null,"default_team_name":null}`,
		"PUT /api/acme/oncall/routing/config": `{"org_id":"acme","default_team_id":"T1","default_team_name":"ops"}`,
	})
	ctx := context.Background()
	got, err := c.GetOncallRoutingConfig(ctx, "acme")
	if err != nil || got.DefaultTeamID != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	team := "T1"
	if err := c.SetOncallRoutingConfig(ctx, "acme", &team); err != nil {
		t.Fatal(err)
	}
	if err := c.SetOncallRoutingConfig(ctx, "acme", nil); err != nil {
		t.Fatal(err)
	}
	calls := f.all()
	if calls[1].Body["default_team_id"] != "T1" {
		t.Fatalf("set body = %v", calls[1].Body)
	}
	if _, ok := calls[2].Body["default_team_id"]; ok || calls[2].Method != "PUT" {
		t.Fatalf("clear = %+v; a clear sends no default_team_id", calls[2])
	}
}

func TestOncallRoutingOnOpenSourceIsEnterpriseRequired(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /config": `{"build_type":"opensource"}`})
	if _, err := c.GetOncallRoutingConfig(context.Background(), "default"); !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}
