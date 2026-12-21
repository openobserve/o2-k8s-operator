package openobserve

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestOrgUserCallsSendTheExactRequests(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{
		"GET /api/o1/users":                        ok(`{"data":[{"email":"jane@example.com","role":"admin","token":"user-token-value","created_at":1}]}`),
		"POST /api/o1/users":                       ok(`{"code":200}`),
		"PUT /api/o1/users/jane@example.com":       ok(`{"code":200}`),
		"POST /api/o2/users/jane@example.com":      ok(`{"code":200}`),
		"DELETE /api/o1/users/jane@example.com":    {http.StatusNotFound, `{"message":"gone"}`},
		"GET /api/o1/users/roles":                  ok(`[{"label":"Admin","value":"admin"}]`),
		"GET /api/o1/users/jane@example.com/roles": ok(`["b","a"]`),
	})
	ctx := context.Background()
	u, err := c.OrgUserGet(ctx, "o1", "Jane@Example.com")
	if err != nil || u == nil || u.Role != "admin" {
		t.Fatalf("get = %v, %v", u, err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", *u, *u, *u), "user-token-value") {
		t.Fatal("printing a user shows its token")
	}
	if err := c.OrgUserCreate(ctx, "o1", OrgUserCreateRequest{Email: "Jane@Example.com", Password: "pw-value", Role: "admin", CustomRoles: []string{"r"}}); err != nil {
		t.Fatal(err)
	}
	post := findCalls(calls, "POST", "/api/o1/users")
	if len(post) != 1 || !strings.Contains(post[0].Body, `"email":"jane@example.com"`) || !strings.Contains(post[0].Body, `"custom_role":["r"]`) {
		t.Fatalf("create = %+v", post)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", OrgUserCreateRequest{Password: "pw-value"}, OrgUserCreateRequest{Password: "pw-value"}, OrgUserCreateRequest{Password: "pw-value"}), "pw-value") {
		t.Fatal("printing a create request shows the password")
	}
	role, first, pw := "editor", "J", "new-pw"
	if err := c.OrgUserUpdate(ctx, "o1", "Jane@Example.com", OrgUserUpdateRequest{FirstName: &first, Role: &role, CustomRoles: []string{}, NewPassword: &pw}); err != nil {
		t.Fatal(err)
	}
	put := findCalls(calls, "PUT", "/api/o1/users/jane@example.com")
	for _, want := range []string{`"change_password":true`, `"new_password":"new-pw"`, `"role":"editor"`, `"custom_role":[]`, `"first_name":"J"`} {
		if len(put) != 1 || !strings.Contains(put[0].Body, want) {
			t.Fatalf("update body lacks %s: %+v", want, put)
		}
	}
	if strings.Contains(put[0].Body, "last_name") {
		t.Fatalf("an unset field was sent: %s", put[0].Body)
	}
	if err := c.OrgUserAddToOrg(ctx, "o2", "jane@example.com", "admin", nil); err != nil {
		t.Fatal(err)
	}
	if add := findCalls(calls, "POST", "/api/o2/users/jane@example.com"); len(add) != 1 || add[0].Body != `{"role":"admin"}` {
		t.Fatalf("add-to-org = %+v", add)
	}
	if err := c.OrgUserDelete(ctx, "o1", "jane@example.com"); err != nil {
		t.Fatalf("a user already gone must count as deleted: %v", err)
	}
	roles, err := c.OrgUserBuiltinRoles(ctx, "o1")
	if err != nil || len(roles) != 1 || roles[0].Value != "admin" {
		t.Fatalf("roles = %v, %v", roles, err)
	}
	custom, err := c.OrgUserCustomRoles(ctx, "o1", "jane@example.com")
	if err != nil || strings.Join(custom, ",") != "a,b" {
		t.Fatalf("custom roles = %v, %v", custom, err)
	}
}

func TestOrgUserUpdateNeverSendsCustomRolesWithoutARole(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{"PUT /api/o1/users/a@example.com": ok(`{}`)})
	if err := c.OrgUserUpdate(context.Background(), "o1", "a@example.com", OrgUserUpdateRequest{CustomRoles: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if body := (*calls)[0].Body; body != `{"change_password":false}` {
		t.Fatalf("body = %s", body)
	}
}

func TestOrgUserBuiltinRolesReadsBareNames(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{"GET /api/o1/users/roles": ok(`["admin","viewer"]`)})
	roles, err := c.OrgUserBuiltinRoles(context.Background(), "o1")
	if err != nil || len(roles) != 2 || roles[1].Value != "viewer" {
		t.Fatalf("roles = %v, %v", roles, err)
	}
}

func TestOrgUserListErrorsNeverQuoteTheBody(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{"GET /api/o1/users": ok(`{"data":"user-token-value"`)})
	_, err := c.OrgUsers(context.Background(), "o1")
	if err == nil || strings.Contains(err.Error(), "user-token-value") {
		t.Fatalf("err = %v", err)
	}
}

func TestOrgUserAlreadyExistsIsRecognized(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("x (status 409): {}"), true},
		{fmt.Errorf("x (status 400): User already exists"), true},
		{fmt.Errorf("x (status 400): bad email"), false},
		{nil, false},
	} {
		if got := OrgUserAlreadyExists(tc.err); got != tc.want {
			t.Errorf("OrgUserAlreadyExists(%v) = %t", tc.err, got)
		}
	}
}
