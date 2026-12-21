package openobserve

import (
	"context"
	"strings"
	"testing"
)

func TestOrgRenameSendsTheNewName(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{"PUT /api/acme/rename": `{"name":"Acme Inc"}`})
	if err := c.OrgRename(context.Background(), "acme", "Acme Inc"); err != nil {
		t.Fatal(err)
	}
	if calls := f.all(); len(calls) != 1 || calls[0].Body["new_name"] != "Acme Inc" {
		t.Fatalf("calls = %+v", calls)
	}
	if err := c.OrgRename(context.Background(), "acme", " "); err == nil || len(f.all()) != 1 {
		t.Fatalf("an empty name must be refused before the request: %v", err)
	}
	c2, _ := orgKindServer(t, map[string]string{"PUT /api/acme/rename": `400 {"code":400,"message":"not allowed"}`})
	if err := c2.OrgRename(context.Background(), "acme", "x"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("err = %v", err)
	}
}

func TestPasswordPolicyKeepsUnknownFieldsAndUsesMeta(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/_meta/settings/password_policy": `{"min_length":15,"lockout":{"threshold":5},"new_field":"x"}`,
		"PUT /api/_meta/settings/password_policy": `{"policy":{},"users_flagged":3}`,
	})
	ctx := context.Background()
	p, err := c.PasswordPolicyGet(ctx)
	if err != nil || p["new_field"] != "x" {
		t.Fatalf("got %v, %v", p, err)
	}
	p["min_length"] = 12.0
	flagged, err := c.PasswordPolicyPut(ctx, p)
	if err != nil || flagged != 3 {
		t.Fatalf("put: %d %v", flagged, err)
	}
	put := f.all()[1]
	if put.Path != "/api/_meta/settings/password_policy" || put.Body["new_field"] != "x" || put.Body["min_length"] != 12.0 {
		t.Fatalf("put = %+v", put)
	}
}

func TestPasswordPolicyOnOpenSourceIsEnterpriseRequired(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /config": `{"build_type":"opensource"}`})
	_, err := c.PasswordPolicyGet(context.Background())
	if !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}
