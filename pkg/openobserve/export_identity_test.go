package openobserve

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIdentityMappersNeverCarryTokens(t *testing.T) {
	tok, tnotes := IngestionTokenSpecFromServer(IngestionToken{Name: "ci", Token: "ingest-token-value", Description: "d", Enabled: false})
	sa, snotes := ServiceAccountSpecFromServer(ServiceAccount{Email: "Bot@Example.com", FirstName: "b", Token: "sa-token-value"}, []string{"z", "a"})
	for _, v := range []interface{}{tok, sa} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "token-value") {
			t.Fatalf("a mapper copied the token: %s", raw)
		}
	}
	if tok.Enabled == nil || *tok.Enabled || tok.Description != "d" || len(tnotes) != 1 {
		t.Fatalf("ingestion token spec = %+v", tok)
	}
	if sa.Email != "bot@example.com" || strings.Join(sa.CustomRoles, ",") != "a,z" || !strings.Contains(snotes[0].Comment, "token not exported") {
		t.Fatalf("service account spec = %+v %v", sa, snotes)
	}
	if bare, _ := ServiceAccountSpecFromServer(ServiceAccount{Email: "b@example.com"}, nil); bare.CustomRoles != nil {
		t.Fatal("unknown custom roles must stay unset")
	}
}

func TestRoleAndGroupMappers(t *testing.T) {
	role := RoleSpecFromServer("r1", "o1", []FGAPermission{{"stream:app", "AllowGet"}, {"dashboard:_all_o1", "AllowAll"}}, []string{"B@example.com", "a@example.com"})
	if len(role.Permissions) != 2 || role.Permissions[0].Object != "dashboard" || role.Permissions[1].Object != "stream:app" {
		t.Fatalf("permissions = %+v", role.Permissions)
	}
	if role.Users == nil || strings.Join(*role.Users, ",") != "a@example.com,b@example.com" {
		t.Fatalf("users = %v", role.Users)
	}
	if empty := RoleSpecFromServer("r2", "o1", nil, nil); empty.Users == nil || len(*empty.Users) != 0 || empty.Permissions != nil {
		t.Fatalf("an empty role must own an empty user list: %+v", empty)
	}
	g := GroupSpecFromServer(FGAGroup{Name: "g", Users: []string{"x@example.com"}, Roles: []string{"r2", "r1"}})
	if g.Users == nil || len(*g.Users) != 1 || strings.Join(g.Roles, ",") != "r1,r2" || g.RoleRefs != nil {
		t.Fatalf("group = %+v", g)
	}
}
