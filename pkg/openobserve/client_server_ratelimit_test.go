package openobserve

import (
	"context"
	"testing"
)

func TestServerRateLimitRoutesUseMetaAndQuery(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/_meta/ratelimit/api_modules": `["Alerts","Streams"]`,
		"GET /api/_meta/ratelimit/module_list": `{"Alerts":{"create":0,"list":5}}`,
		"GET /api/_meta/ratelimit/role_list":   `{"Alerts":{"create":1}}`,
		"PUT /api/_meta/ratelimit/update":      `{"code":200}`,
	})
	ctx := context.Background()
	mods, err := c.ServerRateLimitModules(ctx)
	if err != nil || len(mods) != 2 {
		t.Fatalf("modules %v %v", mods, err)
	}
	rules, err := c.ServerRateLimitRulesGet(ctx, ServerRateLimitQuery{Org: "acme"})
	if err != nil || rules["Alerts"]["list"] != 5 {
		t.Fatalf("rules %v %v", rules, err)
	}
	if _, err := c.ServerRateLimitRulesGet(ctx, ServerRateLimitQuery{Org: ServerRateLimitGlobal, Role: "editor", Interval: "minute"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ServerRateLimitUpdate(ctx, ServerRateLimitQuery{Org: "acme"}, ServerRateLimitRules{"Alerts": {"create": 10}}); err != nil {
		t.Fatal(err)
	}
	calls := f.all()
	if calls[1].Query != "org_id=acme" || calls[2].Query != "interval=minute&org_id=global_rules&user_role=editor" ||
		calls[3].Query != "org_id=acme&update_type=module" || calls[3].Body["Alerts"] == nil {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestServerRateLimitOnOpenSource(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /api/_meta/ratelimit/api_modules": `403 "Not Supported"`})
	if _, err := c.ServerRateLimitModules(context.Background()); !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}
