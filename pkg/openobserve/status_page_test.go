package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// statusPageServer records each request with its body and answers from route; buildType answers /config.
func statusPageServer(t *testing.T, buildType string, route func(w http.ResponseWriter, r *http.Request, body string)) (*Client, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			fmt.Fprintf(w, `{"build_type":%q}`, buildType)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(raw)))
		route(w, r, string(raw))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "u", "p", "", true), &calls
}

func TestStatusPageClientRequests(t *testing.T) {
	c, calls := statusPageServer(t, "opensource", func(w http.ResponseWriter, r *http.Request, _ string) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/o/status_pages":
			fmt.Fprint(w, `{"pages":[{"id":"P1","name":"Acme","slug":"s1","visibility":2,"password_set":true,"description":null}],"total":1}`)
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `{"id":"P2","name":"New","slug":"s2","visibility":0,"noindex":true,"show_uptime_percent":true,"confirm_failures":2}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/o/status_pages/P1":
			fmt.Fprint(w, `{"id":"P1","name":"Acme","slug":"s1","visibility":1,"password_set":false,"brand_name":"B","logo_img":null,"confirm_after_secs":60,
				"components":[{"id":"C1","name":"API","description":null,"check_ids":["K1","K2"]}]}`)
		case r.URL.Path == "/api/o/status_pages/GONE":
			http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
		case r.Method == http.MethodPut && r.URL.Path == "/api/o/status_pages/P1":
			fmt.Fprint(w, `{"id":"P1","name":"Acme","slug":"s1","visibility":2,"password_set":true}`)
		default:
			fmt.Fprint(w, `{"code":200,"message":"ok"}`)
		}
	})
	ctx := context.Background()
	pages, err := c.ListStatusPages(ctx, "o")
	if err != nil || len(pages) != 1 || pages[0].Visibility != "password" || !pages[0].PasswordSet {
		t.Fatalf("list = %+v, %v", pages, err)
	}
	created, err := c.CreateStatusPage(ctx, "o", "New", "")
	if err != nil || created.ID != "P2" || created.Slug != "s2" || created.Visibility != "draft" {
		t.Fatalf("create = %+v, %v", created, err)
	}
	got, err := c.GetStatusPage(ctx, "o", "P1")
	if err != nil || got.Visibility != "public" || got.BrandName != "B" || *got.ConfirmAfterSecs != 60 ||
		len(got.Components) != 1 || got.Components[0].ID != "C1" || len(got.Components[0].CheckIDs) != 2 {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := c.GetStatusPage(ctx, "o", "GONE"); !IsNotFoundError(err) || IsFeatureDisabled(err) {
		t.Fatalf("a missing page is IsNotFoundError and not FeatureDisabled, got %v", err)
	}
	vis, pw, empty, n := "password", "s3cret", "", 3
	if _, err := c.UpdateStatusPage(ctx, "o", "P1", StatusPageSettings{Visibility: &vis, Password: &pw, BrandName: &empty, ConfirmFailures: &n}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateStatusPage(ctx, "o", "P1", StatusPageSettings{Visibility: &vis}); err != nil {
		t.Fatal(err)
	}
	if err := c.PutStatusPageComponents(ctx, "o", "P1", []StatusPageComponent{{ID: "C1", Name: "API", CheckIDs: []string{"K1"}},
		{Name: "Web", Description: "site"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteStatusPage(ctx, "o", "GONE"); err != nil {
		t.Fatalf("deleting a missing page succeeds, got %v", err)
	}
	// A 404 counts as a missing page only once the list confirms it, and a password write is read back without the password.
	want := []string{
		"GET /api/o/status_pages",
		`POST /api/o/status_pages {"name":"New"}`,
		"GET /api/o/status_pages/P1",
		"GET /api/o/status_pages/GONE",
		"GET /api/o/status_pages",
		`PUT /api/o/status_pages/P1 {"visibility":2,"password":"s3cret","confirm_failures":3,"brand_name":""}`,
		"GET /api/o/status_pages/P1",
		`PUT /api/o/status_pages/P1 {"visibility":2}`,
		`PUT /api/o/status_pages/P1/components {"components":[{"id":"C1","name":"API","check_ids":["K1"]},{"name":"Web","description":"site","check_ids":[]}]}`,
		"DELETE /api/o/status_pages/GONE",
		"GET /api/o/status_pages",
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestStatusPageVisibilityMapping(t *testing.T) {
	for n, name := range []string{"draft", "public", "password"} {
		if got := StatusPageVisibility(n); got != name {
			t.Fatalf("StatusPageVisibility(%d) = %q, want %q", n, got, name)
		}
		if got, err := statusPageVisibilityNumber(name); err != nil || got != n {
			t.Fatalf("statusPageVisibilityNumber(%q) = %d, %v", name, got, err)
		}
	}
	if _, err := statusPageVisibilityNumber("hidden"); err == nil {
		t.Fatal("an unknown visibility must be refused before anything is sent")
	}
}

func TestStatusPageMissingRouteIsFeatureDisabledOnEveryBuild(t *testing.T) {
	for _, build := range []string{"opensource", "enterprise", "cloud"} {
		c, _ := statusPageServer(t, build, func(w http.ResponseWriter, _ *http.Request, _ string) {
			w.WriteHeader(http.StatusNotFound)
		})
		_, err := c.ListStatusPages(context.Background(), "o")
		if !IsFeatureDisabled(err) || IsEnterpriseRequired(err) {
			t.Fatalf("%s: a missing route means synthetics are off or the server is too old, got %v", build, err)
		}
		if !strings.Contains(err.Error(), "ZO_SYNTHETICS_ENABLED") || !strings.Contains(err.Error(), "v1.1.0") {
			t.Fatalf("%s: the message must name both causes, got %v", build, err)
		}
		if err := c.DeleteStatusPage(context.Background(), "o", "P1"); err == nil {
			t.Fatalf("%s: a delete the server could not run must not count as done", build)
		}
	}
}

func TestStatusPageUnreadableCheckIsAPlainError(t *testing.T) {
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		http.Error(w, `{"code":403,"message":"you do not have read access to the folder of check K9 SERVERTEXT"}`, http.StatusForbidden)
	})
	err := c.PutStatusPageComponents(context.Background(), "o", "P1", []StatusPageComponent{{Name: "API", CheckIDs: []string{"K9"}}})
	code, _ := APIStatus(err)
	if err == nil || IsEnterpriseRequired(err) || IsFeatureDisabled(err) || code != http.StatusForbidden || strings.Contains(err.Error(), "SERVERTEXT") ||
		!strings.Contains(err.Error(), "cannot read the folder") {
		t.Fatalf("an unreadable check is the caller's permission, said in fixed text: %v", err)
	}
}

func TestStatusPageSpecFromServer(t *testing.T) {
	after := int64(30)
	spec, notes := StatusPageSpecFromServer(&StatusPage{ID: "P1", Name: "Acme Status!", Description: "d", Visibility: "password", PasswordSet: true,
		Noindex: true, ShowUptimePercent: true, ConfirmFailures: 3, ConfirmRecovery: 2, ConfirmAfterSecs: &after, AccentColor: "#112233",
		Components: []StatusPageComponent{{ID: "C1", Name: "API", CheckIDs: []string{"K1"}}, {ID: "C2", Name: "Docs"}}})
	if spec.PasswordSecretRef == nil || spec.PasswordSecretRef.Name != "acme-status-fbeae7c1-password" || spec.PasswordSecretRef.Key != "password" {
		t.Fatalf("a password page names a Secret to create, got %+v", spec.PasswordSecretRef)
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Comment, "create Secret acme-status-fbeae7c1-password with key password") {
		t.Fatalf("the note must say which Secret to create, got %+v", notes)
	}
	if spec.Branding == nil || spec.Branding.AccentColor != "#112233" || spec.ConfirmFailures != 3 || *spec.ConfirmAfterSecs != 30 {
		t.Fatalf("settings not exported: %+v", spec)
	}
	if *spec.Display.Noindex != true || *spec.Display.ShowTimelineBars != false {
		t.Fatalf("display flags are exported as stored, got %+v", spec.Display)
	}
	if len(spec.Components) != 2 || spec.Components[0].SyntheticIDs[0] != "K1" || spec.Components[1].SyntheticIDs != nil ||
		spec.Components[0].SyntheticRefs != nil {
		t.Fatalf("components name checks by ID and never invent references, got %+v", spec.Components)
	}
	raw, _ := json.Marshal(spec)
	if strings.Contains(string(raw), `"id"`) || strings.Contains(string(raw), "C1") {
		t.Fatalf("component IDs belong to the server, not the spec: %s", raw)
	}
	if public, _ := StatusPageSpecFromServer(&StatusPage{Name: "x", Visibility: "public"}); public.PasswordSecretRef != nil || public.Branding != nil {
		t.Fatalf("a public page has no password Secret or empty branding, got %+v", public)
	}
}

func TestStatusPagePasswordSecretNameFormat(t *testing.T) {
	// The o2 CLI exports with this name; changing it orphans the Secrets users created from earlier exports.
	for _, tc := range []struct{ name, id, want string }{
		{"Acme Status!", "P1", "acme-status-fbeae7c1-password"},
		{"Acme Status!", "P2", "acme-status-acbbb742-password"},
		{"a__b--c", "P1", "a-b-c-fbeae7c1-password"},
		{"状态", "P1", "status-page-6320b4a8-fbeae7c1-password"},
		{strings.Repeat("a", 70), "P1", strings.Repeat("a", 54) + "-fbeae7c1-password"},
		{strings.Repeat("a", 53) + "-b", "P1", strings.Repeat("a", 53) + "-fbeae7c1-password"},
	} {
		if got := StatusPagePasswordSecretName(tc.name, tc.id); got != tc.want {
			t.Errorf("StatusPagePasswordSecretName(%q, %q) = %q, want %q", tc.name, tc.id, got, tc.want)
		}
	}
}

func TestStatusPageSettingsFromSpec(t *testing.T) {
	s := StatusPageSettingsFromSpec(o2operator.OpenObserveStatusPageSpec{Name: "Acme"})
	if *s.Name != "Acme" || *s.Visibility != "draft" || *s.Noindex != true || *s.ShowUptimePercent != true || *s.ShowTimelineBars != true ||
		*s.ShowResponseTime != false || *s.ConfirmFailures != 2 || *s.ConfirmRecovery != 2 || s.ConfirmAfterSecs != nil {
		t.Fatalf("an empty spec takes the server's defaults for a new page: %+v", s)
	}
	for field, v := range map[string]*string{"description": s.Description, "brand_name": s.BrandName, "accent_color": s.AccentColor,
		"logo_img": s.LogoImg, "favicon_img": s.FaviconImg} {
		if v == nil || *v != "" {
			t.Fatalf("%s: a removed optional string is sent as \"\" so the server clears it, got %v", field, v)
		}
	}
	if s.Password != nil {
		t.Fatal("the password is the caller's decision, never set from the spec")
	}

	off, after := false, int64(30)
	spec := o2operator.OpenObserveStatusPageSpec{Name: "Acme", Description: "d", Visibility: "password",
		PasswordSecretRef: &o2operator.StatusPageSecretKeyRef{Name: "pw"},
		Branding:          &o2operator.StatusPageBranding{BrandName: "B", AccentColor: "#112233", LogoImage: "aGk=", FaviconImage: "aGk="},
		Display:           &o2operator.StatusPageDisplay{Noindex: &off, ShowTimelineBars: &off},
		ConfirmFailures:   5, ConfirmRecovery: 1, ConfirmAfterSecs: &after}
	s = StatusPageSettingsFromSpec(spec)
	if *s.Visibility != "password" || *s.Description != "d" || *s.BrandName != "B" || *s.AccentColor != "#112233" || *s.LogoImg != "aGk=" ||
		*s.Noindex != false || *s.ShowTimelineBars != false || *s.ShowUptimePercent != true || *s.ConfirmFailures != 5 ||
		*s.ConfirmRecovery != 1 || *s.ConfirmAfterSecs != 30 || s.Password != nil {
		t.Fatalf("the spec's values are sent as given: %+v", s)
	}
	if s.ConfirmAfterSecs == spec.ConfirmAfterSecs {
		t.Fatal("the settings must not share the spec's pointers")
	}
	body, err := s.wire()
	if err != nil || *body.Visibility != 2 {
		t.Fatalf("visibility maps to the API's number: %+v %v", body.Visibility, err)
	}
}

func TestStatusPageUpdateNeverReturnsThePassword(t *testing.T) {
	// Any encoding of the password, such as JSON's escaped slash, is dropped with the rest of the reply.
	pw, vis := `p@ss/word"<&`, "password"
	for _, tc := range []struct {
		name, build, body string
		code              int
		is                func(error) bool
	}{
		{"escaped echo", "enterprise", `{"code":400,"message":"invalid p@ss\/word\"\u003c\u0026 SERVERTEXT"}`, http.StatusBadRequest,
			func(err error) bool {
				code, _ := APIStatus(err)
				return code == http.StatusBadRequest && !IsFeatureDisabled(err)
			}},
		{"missing route", "enterprise", `404 page not found p@ss/word SERVERTEXT`, http.StatusNotFound, IsFeatureDisabled},
		{"missing page", "opensource", `{"code":404,"message":"not found"} p@ss SERVERTEXT`, http.StatusNotFound,
			func(err error) bool { return IsNotFoundError(err) && !IsFeatureDisabled(err) }},
		{"open source", "opensource", `{"code":403,"message":"Not Supported p@ss SERVERTEXT"}`, http.StatusForbidden, IsEnterpriseRequired},
		{"forbidden", "enterprise", `{"code":403,"message":"no access p@ss SERVERTEXT"}`, http.StatusForbidden,
			func(err error) bool {
				code, _ := APIStatus(err)
				return code == http.StatusForbidden && !IsEnterpriseRequired(err)
			}},
		{"server error", "enterprise", `p@ss SERVERTEXT`, http.StatusInternalServerError,
			func(err error) bool { code, _ := APIStatus(err); return code == http.StatusInternalServerError }},
	} {
		// Only the missing page case has a page list that answers, which is what confirms its 404.
		missingPage := tc.name == "missing page"
		c, _ := statusPageServer(t, tc.build, func(w http.ResponseWriter, r *http.Request, _ string) {
			if missingPage && r.Method == http.MethodGet && r.URL.Path == "/api/o/status_pages" {
				fmt.Fprint(w, `{"pages":[],"total":0}`)
				return
			}
			http.Error(w, tc.body, tc.code)
		})
		_, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &vis, Password: &pw})
		if err == nil || strings.Contains(err.Error(), "SERVERTEXT") || strings.Contains(err.Error(), "p@ss") || strings.Contains(err.Error(), "/word") {
			t.Fatalf("%s: nothing of the reply to a password request is kept: %v", tc.name, err)
		}
		if !tc.is(err) || !strings.Contains(err.Error(), "API error (status ") {
			t.Fatalf("%s: the status and the classification are kept, with a fixed message: %v", tc.name, err)
		}
	}
	// A request without a password keeps no reply text either.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		http.Error(w, `{"code":400,"message":"accent color is invalid SERVERTEXT"}`, http.StatusBadRequest)
	})
	if _, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &vis}); err == nil ||
		strings.Contains(err.Error(), "SERVERTEXT") || !strings.Contains(err.Error(), "(status 400)") {
		t.Fatalf("a refusal keeps only its status and fixed text: %v", err)
	}
}

func TestStatusPageUpdateWithAPasswordKeepsNothingOfAMalformedOrMissingReply(t *testing.T) {
	pw, vis := "s3cret", "password"
	for name, reply := range map[string]func(http.ResponseWriter){
		"another page": func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"id":"s3cret","name":"Acme","slug":"s","visibility":2,"password_set":true}`)
		},
		"incomplete page": func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"id":"P1","name":"s3cret","visibility":2,"password_set":true}`)
		},
		"no reply": func(w http.ResponseWriter) {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		},
	} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { reply(w) })
		_, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &vis, Password: &pw})
		if err == nil || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "127.0.0.1") {
			t.Fatalf("%s: a failed password request keeps only fixed text: %v", name, err)
		}
	}
	// Without a password the reply's own words explain the failure.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"id":"P2","name":"Acme","slug":"s","visibility":0,"password_set":false}`)
	})
	if _, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &vis}); err == nil || !strings.Contains(err.Error(), "another page") {
		t.Fatalf("a mismatched reply without a password is reported: %v", err)
	}
}

func TestStatusPageReadsMustBeTheRequestedCompletePage(t *testing.T) {
	const page = `"name":"Acme","slug":"s"`
	for _, tc := range []struct{ name, body string }{
		{"another page", `{"id":"P2",` + page + `,"visibility":0,"password_set":false,"components":[]}`},
		{"null", `null`},
		{"no components", `{"id":"P1",` + page + `,"visibility":0,"password_set":false}`},
		{"null components", `{"id":"P1",` + page + `,"visibility":0,"password_set":false,"components":null}`},
		{"null component", `{"id":"P1",` + page + `,"visibility":0,"password_set":false,"components":[null]}`},
		{"no check ids", `{"id":"P1",` + page + `,"visibility":0,"password_set":false,"components":[{"id":"C1","name":"API"}]}`},
		{"no visibility", `{"id":"P1",` + page + `,"password_set":false,"components":[]}`},
		{"no password state", `{"id":"P1",` + page + `,"visibility":2,"components":[]}`},
		{"no name", `{"id":"P1","slug":"s","visibility":0,"password_set":false,"components":[]}`},
		{"null name", `{"id":"P1","name":null,"slug":"s","visibility":0,"password_set":false,"components":[]}`},
		{"no slug", `{"id":"P1","name":"Acme","visibility":0,"password_set":false,"components":[]}`},
	} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, tc.body) })
		if p, err := c.GetStatusPage(context.Background(), "o", "P1"); err == nil || IsNotFoundError(err) {
			t.Fatalf("%s: a read that is not the whole requested page is an error, not a page or a missing one: %+v %v", tc.name, p, err)
		}
	}
	for _, tc := range []struct{ name, body string }{
		{"another page", `{"id":"P2",` + page + `,"visibility":2,"password_set":true}`},
		{"null", `null`},
		{"no visibility", `{"id":"P1",` + page + `,"password_set":true}`},
		{"no password state", `{"id":"P1",` + page + `,"visibility":2}`},
		{"no slug", `{"id":"P1","name":"Acme","visibility":2,"password_set":true}`},
		{"null slug", `{"id":"P1","name":"Acme","slug":null,"visibility":2,"password_set":true}`},
	} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, tc.body) })
		vis := "public"
		if p, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &vis}); err == nil {
			t.Fatalf("update %s: the reply must be the updated page with its visibility: %+v", tc.name, p)
		}
	}
	for _, body := range []string{`{"pages":[{"name":"Acme"}],"total":1}`, `{"pages":[{"id":"P1"}],"total":1}`,
		`{"pages":[{"id":"P1","name":null}],"total":1}`, `{"pages":[{"id":"P1","name":""}],"total":1}`, `{"pages":[null],"total":1}`} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, body) })
		if pages, err := c.ListStatusPages(context.Background(), "o"); err == nil {
			t.Fatalf("%s: a listed page without its id or name cannot be matched by name, read or adopted: %+v", body, pages)
		}
	}
	c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, `{"pages":[],"total":0}`) })
	if _, err := c.GetStatusPage(context.Background(), "o", ""); err == nil || len(*calls) != 0 {
		t.Fatalf("an empty id is refused before the list route is read as a page: %v %v", err, *calls)
	}
}

func TestStatusPageListRejectsAMalformedList(t *testing.T) {
	for _, body := range []string{`{"total":1}`, `{"pages":null,"total":0}`, `{"pages":[],"total":1}`, `null`} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, body) })
		if pages, err := c.ListStatusPages(context.Background(), "o"); err == nil {
			t.Fatalf("%s: a list without its pages must not read as empty, got %+v", body, pages)
		}
	}
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, `{"pages":[]}`) })
	if pages, err := c.ListStatusPages(context.Background(), "o"); err != nil || len(pages) != 0 {
		t.Fatalf("an empty list is empty: %+v %v", pages, err)
	}
}

func TestStatusPageErrorsNeverCarryTheReply(t *testing.T) {
	// DP-01: a proxy that echoes the request, its Authorization header included, into a 502.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		http.Error(w, "upstream echo: Authorization: "+r.Header.Get("Authorization"), http.StatusBadGateway)
	})
	_, err := c.ListStatusPages(context.Background(), "o")
	if err == nil || strings.Contains(err.Error(), "Basic") || strings.Contains(err.Error(), "Authorization") {
		t.Fatalf("an error must not carry the reply: %v", err)
	}
	if code, _ := APIStatus(err); code != http.StatusBadGateway {
		t.Fatalf("the status is kept: %v", err)
	}
}

func TestStatusPageUnknownVisibilityIsRefused(t *testing.T) {
	// DP-02: a visibility number OpenObserve never sends, such as a numeric password echoed there, is an error with fixed text.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"id":"P1","name":"Acme","slug":"s","visibility":918273,"password_set":true,"components":[]}`)
	})
	p, err := c.GetStatusPage(context.Background(), "o", "P1")
	if err == nil || strings.Contains(err.Error(), "918273") {
		t.Fatalf("an unknown visibility is refused without repeating it: %+v %v", p, err)
	}
}

func TestStatusPagePasswordWriteReturnsTheReadNotTheReply(t *testing.T) {
	// DP-03: the reply to a password write repeats the password as the name; only a read without the password is returned.
	c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.Method == http.MethodPut {
			fmt.Fprint(w, `{"id":"P1","name":"s3cret","slug":"s3cret","visibility":2,"password_set":true}`)
			return
		}
		fmt.Fprint(w, `{"id":"P1","name":"Acme","slug":"s","visibility":0,"password_set":true}`)
	})
	pw, draft := "s3cret", "draft"
	p, err := c.UpdateStatusPage(context.Background(), "o", "P1", StatusPageSettings{Visibility: &draft, Password: &pw})
	if err != nil || p.Name != "Acme" || p.Slug != "s" {
		t.Fatalf("the page returned is the read: %+v %v", p, err)
	}
	if spec, _ := StatusPageSpecFromServer(p); spec.Name != "Acme" {
		t.Fatalf("the export takes the read: %+v", spec)
	}
	if len(*calls) != 2 || !strings.HasPrefix((*calls)[1], "GET /api/o/status_pages/P1") || strings.Contains((*calls)[1], "s3cret") {
		t.Fatalf("the read carries no password: %v", *calls)
	}
}

func TestStatusPageSettingsFormatHidesThePassword(t *testing.T) {
	// DP-04: formatting settings with any verb never prints the password.
	pw, vis := "s3cret", "password"
	s := StatusPageSettings{Visibility: &vis, Password: &pw}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(verb, s); strings.Contains(out, "s3cret") {
			t.Fatalf("%s printed the password: %s", verb, out)
		}
	}
}

func TestStatusPageNestedNotFoundTextIsNotAMissingPage(t *testing.T) {
	// DP-22: a 503 whose reply says "(status 404)" is a failed delete, never a page already gone.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		http.Error(w, `upstream said (status 404): not found`, http.StatusServiceUnavailable)
	})
	err := c.DeleteStatusPage(context.Background(), "o", "P1")
	if err == nil || IsNotFoundError(err) {
		t.Fatalf("a 503 is a failed delete: %v", err)
	}
	// A bare 404 while the list still shows the page is not a missing page either.
	c, _ = statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/o/status_pages" {
			fmt.Fprint(w, `{"pages":[{"id":"P1","name":"Acme"}],"total":1}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	if err := c.DeleteStatusPage(context.Background(), "o", "P1"); err == nil || IsNotFoundError(err) {
		t.Fatalf("a 404 for a page the list still shows is a failed delete: %v", err)
	}
}

func TestStatusPageListWithRepeatedIDsIsIncomplete(t *testing.T) {
	// DP-38: a repeated ID can stand in for a page the reply left out.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"pages":[{"id":"P1","name":"A"},{"id":"P1","name":"A"}],"total":2}`)
	})
	if pages, err := c.ListStatusPages(context.Background(), "o"); err == nil {
		t.Fatalf("a list repeating an ID is not complete: %+v", pages)
	}
	c, _ = statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `[{"id":"D1","domain":"a.example.com","verification_state":0},{"id":"D1","domain":"a.example.com","verification_state":0}]`)
	})
	if claims, err := c.ListStatusPageDomains(context.Background(), "o", "P1"); err == nil {
		t.Fatalf("a claim list repeating an ID is not complete: %+v", claims)
	}
}

func TestStatusPageDotSegmentIDsAreNeverSent(t *testing.T) {
	// DP-33: "." and ".." would address another route once a path is normalized.
	c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, `{}`) })
	ctx := context.Background()
	for _, id := range []string{".", "..", "", "a b"} {
		_, getErr := c.GetStatusPage(ctx, "o", id)
		_, listErr := c.ListStatusPageDomains(ctx, "o", id)
		if getErr == nil || listErr == nil || c.DeleteStatusPage(ctx, "o", id) == nil || c.DeleteStatusPageDomain(ctx, "o", id) == nil {
			t.Fatalf("id %q must be refused", id)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("nothing is sent for an invalid id: %v", *calls)
	}
	if IsValidServerID("..") || !IsValidServerID("..x") || !IsValidServerID("P1") {
		t.Fatal("IsValidServerID refuses only dot segments and non-printable IDs")
	}
}

func TestStatusPageCreateMustReturnANewDraftOfTheName(t *testing.T) {
	// DP-13: a create answered with another page's ID and name is not this create's page.
	for _, body := range []string{`{"id":"P1","name":"Unrelated","slug":"s","visibility":0}`, `{"id":"P1","name":"New","slug":"s","visibility":1}`,
		`{"name":"New"}`, `{"id":"..","name":"New"}`} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, body) })
		if p, err := c.CreateStatusPage(context.Background(), "o", "New", ""); err == nil {
			t.Fatalf("%s: refused, got %+v", body, p)
		}
	}
}

func TestAuthenticationLogNamesNoAccount(t *testing.T) {
	// DP-32: the debug log says how a request authenticates, never as whom.
	var out strings.Builder
	for _, token := range []string{"", "tok"} {
		c := NewClient("https://o2.example.com", "admin@example.com", "pw", token, true)
		c.Log = funcr.New(func(prefix, args string) { out.WriteString(prefix + args + "\n") }, funcr.Options{Verbosity: 2})
		req, _ := http.NewRequest(http.MethodGet, "https://o2.example.com/api/o/status_pages", nil)
		c.SetAuthHeaders(req)
	}
	if !strings.Contains(out.String(), "auth") || strings.Contains(out.String(), "admin@example.com") {
		t.Fatalf("the log names the account: %s", out.String())
	}
}
