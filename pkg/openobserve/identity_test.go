package openobserve

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-logr/logr/funcr"
)

// identityCall is one request the fake server received.
type identityCall struct {
	Method, Path, Query, Body string
}

// identityAnswer is a status and body the fake server sends.
type identityAnswer struct {
	status int
	body   string
}

// identityServer answers from handlers keyed by "METHOD /path" and records every request; unknown routes get 404.
func identityServer(t *testing.T, answers map[string]identityAnswer) (*Client, *[]identityCall) {
	t.Helper()
	var mu sync.Mutex
	calls := &[]identityCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		*calls = append(*calls, identityCall{r.Method, r.URL.Path, r.URL.RawQuery, string(raw)})
		mu.Unlock()
		a, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if a.status == 0 {
			a.status = http.StatusOK
		}
		w.WriteHeader(a.status)
		fmt.Fprint(w, a.body)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "u", "p", "", true), calls
}

func ok(body string) identityAnswer { return identityAnswer{http.StatusOK, body} }

func findCalls(calls *[]identityCall, method, path string) []identityCall {
	var out []identityCall
	for _, c := range *calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

const tokenList = `{"data":[{"name":"default","token":"SECRET-aaaa","is_default":true,"enabled":true},{"name":"ship","token":"SECRET-bbbb","description":"d","enabled":false}]}`

func TestIngestionTokenCallsSendTheExactRequests(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{
		"GET /api/default/ingestion-tokens":        ok(tokenList),
		"POST /api/default/ingestion-tokens":       ok(`{"data":{"name":"ship","token":"o2oi_SECRETNEW","enabled":true}}`),
		"PATCH /api/default/ingestion-tokens/ship": ok(`{"code":200,"message":"{\"message\":\"Token disabled successfully\",\"splunk_token\":\"SPLUNKSECRET\"}"}`),
	})
	ctx := context.Background()
	created, err := c.CreateIngestionToken(ctx, "default", "ship", "for collectors")
	if err != nil || created.Token != "o2oi_SECRETNEW" {
		t.Fatalf("create: %v %v", created, err)
	}
	if post := findCalls(calls, "POST", "/api/default/ingestion-tokens"); len(post) != 1 || post[0].Body != `{"description":"for collectors","name":"ship"}` {
		t.Fatalf("create request = %+v", post)
	}
	if _, err := c.CreateIngestionToken(ctx, "default", "ship", ""); err != nil {
		t.Fatal(err)
	}
	if post := findCalls(calls, "POST", "/api/default/ingestion-tokens"); post[1].Body != `{"name":"ship"}` {
		t.Fatalf("an empty description must not be sent: %s", post[1].Body)
	}
	if err := c.SetIngestionTokenEnabled(ctx, "default", "ship", false); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "PATCH", "/api/default/ingestion-tokens/ship"); len(p) != 1 || p[0].Body != `{"enabled":false}` {
		t.Fatalf("disable request = %+v", p)
	}
	got, err := c.GetIngestionToken(ctx, "default", "ship")
	if err != nil || got == nil || got.Enabled || got.Token != "SECRET-bbbb" {
		t.Fatalf("get: %v %v", got, err)
	}
	if missing, err := c.GetIngestionToken(ctx, "default", "none"); err != nil || missing != nil {
		t.Fatalf("missing token: %v %v", missing, err)
	}
}

func TestIngestionTokenValuesNeverReachErrorsOrPrints(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{
		"GET /api/default/ingestion-tokens":  ok(`{"data":[{"name":"x","token":"o2oi_SECRET","enabled":"not a bool"}]}`),
		"POST /api/default/ingestion-tokens": ok(`{"data":{"name":"x","token":""},"echo":"o2oi_SECRET"}`),
	})
	ctx := context.Background()
	_, listErr := c.ListIngestionTokens(ctx, "default")
	_, createErr := c.CreateIngestionToken(ctx, "default", "x", "")
	for _, err := range []error{listErr, createErr} {
		if err == nil || strings.Contains(err.Error(), "o2oi_SECRET") {
			t.Fatalf("error must exist and carry no token: %v", err)
		}
	}
	tok := IngestionToken{Name: "x", Token: "o2oi_SECRET"}
	sa := ServiceAccount{Email: "a@example.com", Token: "SATOKEN"}
	pair := ServiceAccountToken{User: "a@example.com", Token: "SATOKEN"}
	for _, s := range []string{fmt.Sprint(tok), fmt.Sprintf("%+v %#v", tok, tok), fmt.Sprintf("%v %+v %#v", sa, sa, sa), fmt.Sprintf("%v %#v", pair, []ServiceAccountToken{pair})} {
		if strings.Contains(s, "SECRET") || strings.Contains(s, "SATOKEN") {
			t.Fatalf("printed a token: %s", s)
		}
	}
}

func TestIngestionTokenNameTakenIsRecognized(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{
		"POST /api/default/ingestion-tokens": {http.StatusBadRequest, `{"code":400,"message":"Token with name 'ship' already exists in this org"}`},
	})
	_, err := c.CreateIngestionToken(context.Background(), "default", "ship", "")
	if !IsIngestionTokenExists(err) {
		t.Fatalf("want IsIngestionTokenExists, got %v", err)
	}
}

func TestServiceAccountCallsSendTheExactRequests(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{
		"POST /api/default/service_accounts":                  ok(`{"code":200,"message":"User saved successfully","token":"SATOKEN1","user":"ci@example.com"}`),
		"PUT /api/default/service_accounts/ci@example.com":    ok(`{"token":"SATOKEN2","user":"ci@example.com"}`),
		"GET /api/default/service_accounts":                   ok(`{"data":[{"email":"ci@example.com","first_name":"C","role":"service_account","token":"SATOKEN2"}]}`),
		"DELETE /api/default/service_accounts/ci@example.com": ok(`{"code":200}`),
	})
	ctx := context.Background()
	created, err := c.CreateServiceAccount(ctx, "default", "CI@Example.com", "C", "I")
	if err != nil || created.Token != "SATOKEN1" {
		t.Fatalf("create: %v %v", created, err)
	}
	if p := findCalls(calls, "POST", "/api/default/service_accounts"); p[0].Body != `{"email":"ci@example.com","first_name":"C","last_name":"I"}` {
		t.Fatalf("create body = %s", p[0].Body)
	}
	if err := c.UpdateServiceAccount(ctx, "default", "CI@example.com", "C2", ""); err != nil {
		t.Fatal(err)
	}
	rotated, err := c.RotateServiceAccountToken(ctx, "default", "ci@example.com")
	if err != nil || rotated.Token != "SATOKEN2" {
		t.Fatalf("rotate: %v %v", rotated, err)
	}
	puts := findCalls(calls, "PUT", "/api/default/service_accounts/ci@example.com")
	if len(puts) != 2 || puts[0].Query != "" || puts[0].Body != `{"first_name":"C2","last_name":""}` || puts[1].Query != "rotateToken=true" || puts[1].Body != `{}` {
		t.Fatalf("update and rotate requests = %+v", puts)
	}
	got, err := c.GetServiceAccount(ctx, "default", "Ci@Example.COM")
	if err != nil || got == nil || got.Token != "SATOKEN2" {
		t.Fatalf("lookup must ignore case: %v %v", got, err)
	}
	if err := c.DeleteServiceAccount(ctx, "default", "ci@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteServiceAccount(ctx, "default", "gone@example.com"); err != nil {
		t.Fatalf("an account already gone counts as deleted: %v", err)
	}
}

func TestServiceAccountCustomRolesAreNeverSentToOpenSource(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{"GET /config": ok(`{"build_type":"opensource"}`)})
	err := c.SetServiceAccountCustomRoles(context.Background(), "default", "ci@example.com", []string{"r"})
	if !IsEnterpriseRequired(err) {
		t.Fatalf("want EnterpriseRequired, got %v", err)
	}
	if len(findCalls(calls, "PUT", "/api/default/users/ci@example.com")) != 0 {
		t.Fatal("an open source server makes the account an admin on a role update; nothing may be sent")
	}
	c, calls = identityServer(t, map[string]identityAnswer{
		"GET /config":                           ok(`{"build_type":"enterprise"}`),
		"PUT /api/default/users/ci@example.com": ok(`{"code":200}`),
	})
	if err := c.SetServiceAccountCustomRoles(context.Background(), "default", "CI@example.com", []string{"r1", "r2"}); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "PUT", "/api/default/users/ci@example.com"); len(p) != 1 ||
		p[0].Body != `{"change_password":false,"custom_role":["r1","r2"],"role":"service_account"}` {
		t.Fatalf("role update = %+v", p)
	}
}

func TestRoleCallsSendTheExactRequests(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{
		"GET /api/default/roles":               ok(`["b","a"]`),
		"POST /api/default/roles":              ok(`{"code":200}`),
		"GET /api/default/roles/a/permissions": ok(`[{"object":"stream:_all_default","permission":"AllowList"}]`),
		"GET /api/default/roles/a/users":       ok(`["z@example.com","a@example.com"]`),
		"PUT /api/default/roles/a":             ok(`{"code":200}`),
		"DELETE /api/default/roles/a":          ok(`{"code":200}`),
	})
	ctx := context.Background()
	if exists, err := c.FGARoleExists(ctx, "default", "a"); err != nil || !exists {
		t.Fatalf("exists: %v %v", exists, err)
	}
	if err := c.CreateFGARole(ctx, "default", "a"); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "POST", "/api/default/roles"); p[0].Body != `{"role":"a"}` {
		t.Fatalf("create body = %s", p[0].Body)
	}
	perms, err := c.FGARolePermissions(ctx, "default", "a")
	if err != nil || len(perms) != 1 || perms[0].Permission != "AllowList" {
		t.Fatalf("permissions: %v %v", perms, err)
	}
	users, err := c.FGARoleUsers(ctx, "default", "a")
	if err != nil || strings.Join(users, ",") != "a@example.com,z@example.com" {
		t.Fatalf("users: %v %v", users, err)
	}
	if err := c.UpdateFGARole(ctx, "default", "a", FGARoleUpdate{AddUsers: []string{"n@example.com"}}); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "PUT", "/api/default/roles/a"); p[0].Body != `{"add":[],"remove":[],"add_users":["n@example.com"]}` {
		t.Fatalf("update body = %s", p[0].Body)
	}
	if err := c.DeleteFGARole(ctx, "default", "a"); err != nil {
		t.Fatal(err)
	}
}

func TestGroupCallsSendTheExactRequests(t *testing.T) {
	c, calls := identityServer(t, map[string]identityAnswer{
		"GET /api/default/groups":        ok(`["sre"]`),
		"POST /api/default/groups":       ok(`{"code":200}`),
		"GET /api/default/groups/sre":    ok(`{"name":"sre","users":["b@example.com","a@example.com"],"roles":["r"]}`),
		"GET /api/default/groups/none":   ok(`{"name":"none","users":[],"roles":[]}`),
		"PUT /api/default/groups/sre":    ok(`{"code":200}`),
		"DELETE /api/default/groups/sre": ok(`{"code":200}`),
	})
	ctx := context.Background()
	if err := c.CreateFGAGroup(ctx, "default", "sre"); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "POST", "/api/default/groups"); p[0].Body != `{"name":"sre","users":[],"roles":[]}` {
		t.Fatalf("a group must be created empty: %s", p[0].Body)
	}
	g, err := c.GetFGAGroup(ctx, "default", "sre")
	if err != nil || g == nil || strings.Join(g.Users, ",") != "a@example.com,b@example.com" {
		t.Fatalf("group: %+v %v", g, err)
	}
	if none, err := c.GetFGAGroup(ctx, "default", "none"); err != nil || none != nil {
		t.Fatalf("a group missing from the list is absent although its details answer 200: %+v %v", none, err)
	}
	if len(findCalls(calls, "GET", "/api/default/groups/none")) != 0 {
		t.Fatal("the details of a group not in the list must not be read")
	}
	if err := c.UpdateFGAGroup(ctx, "default", "sre", FGAGroupUpdate{AddRoles: []string{"r2"}, RemoveUsers: []string{"b@example.com"}}); err != nil {
		t.Fatal(err)
	}
	if p := findCalls(calls, "PUT", "/api/default/groups/sre"); p[0].Body != `{"remove_users":["b@example.com"],"add_roles":["r2"]}` {
		t.Fatalf("update body = %s", p[0].Body)
	}
	if err := c.DeleteFGAGroup(ctx, "default", "sre"); err != nil {
		t.Fatal(err)
	}
}

func TestDeltasAddOnlyWhatIsMissingAndRemoveOnlyWhatIsExtra(t *testing.T) {
	cur := []FGAPermission{{"stream:_all_default", "AllowList"}, {"dashboard:d1", "AllowGet"}}
	want := []FGAPermission{{"stream:_all_default", "AllowList"}, {"alert:_all_default", "AllowAll"}}
	add, remove := DiffFGAPermissions(cur, want)
	if len(add) != 1 || add[0].Object != "alert:_all_default" || len(remove) != 1 || remove[0].Object != "dashboard:d1" {
		t.Fatalf("add %v remove %v", add, remove)
	}
	if add, remove := DiffFGAPermissions(cur, cur); add != nil || remove != nil {
		t.Fatalf("an unchanged list must give no delta: %v %v", add, remove)
	}
	addU, removeU := DiffFGAEmails([]string{"a@example.com", "Old@Example.com"}, []string{"A@Example.com", "new@example.com"})
	if strings.Join(addU, ",") != "new@example.com" || strings.Join(removeU, ",") != "Old@Example.com" {
		t.Fatalf("emails: add %v remove %v", addU, removeU)
	}
	if FGAPermissionObject("stream", "default") != "stream:_all_default" || FGAPermissionObject("stream:app", "default") != "stream:app" {
		t.Fatal("a bare type expands to the organization wildcard; an object stays as written")
	}
}

func TestFGAErrorsTellOpenSourceFromEnterpriseWithoutOpenFGA(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{
		"GET /config":            ok(`{"build_type":"opensource"}`),
		"GET /api/default/roles": {http.StatusForbidden, `{"code":403,"message":"Not Supported"}`},
	})
	if _, err := c.ListFGARoles(context.Background(), "default"); !IsEnterpriseRequired(err) {
		t.Fatalf("open source: want EnterpriseRequired, got %v", err)
	}
	c, _ = identityServer(t, map[string]identityAnswer{
		"GET /config":              ok(`{"build_type":"enterprise"}`),
		"GET /api/default/roles":   {http.StatusInternalServerError, `{"code":500,"message":"Failed to list roles"}`},
		"POST /api/default/groups": {http.StatusInternalServerError, `{"code":500,"message":"Failed to create group"}`},
	})
	_, err := c.ListFGARoles(context.Background(), "default")
	if !IsFeatureDisabled(err) || !strings.Contains(err.Error(), "O2_OPENFGA_ENABLED is not true") {
		t.Fatalf("Enterprise without OpenFGA: want FeatureDisabled with the hint, got %v", err)
	}
	if err := c.CreateFGAGroup(context.Background(), "default", "g"); !IsFeatureDisabled(err) {
		t.Fatalf("group create: want FeatureDisabled, got %v", err)
	}
	c, _ = identityServer(t, map[string]identityAnswer{
		"GET /config":            ok(`{"build_type":"enterprise"}`),
		"GET /api/default/roles": {http.StatusInternalServerError, `{"code":500,"message":"database is locked"}`},
	})
	if _, err := c.ListFGARoles(context.Background(), "default"); err == nil || IsFeatureDisabled(err) || IsEnterpriseRequired(err) {
		t.Fatalf("another 500 must stay a plain error, got %v", err)
	}
}

func TestIdentityClientLogsCarryNoTokens(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{
		"GET /api/default/ingestion-tokens":  ok(tokenList),
		"POST /api/default/service_accounts": ok(`{"token":"SATOKEN","user":"ci@example.com"}`),
	})
	var buf bytes.Buffer
	c.Log = funcr.New(func(prefix, args string) { buf.WriteString(args + "\n") }, funcr.Options{Verbosity: 10})
	_, _ = c.ListIngestionTokens(context.Background(), "default")
	_, _ = c.CreateServiceAccount(context.Background(), "default", "ci@example.com", "", "")
	if strings.Contains(buf.String(), "SECRET") || strings.Contains(buf.String(), "SATOKEN") {
		t.Fatalf("a token reached the log: %s", buf.String())
	}
}
