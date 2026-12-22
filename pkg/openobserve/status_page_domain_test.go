package openobserve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestStatusPageDomainClientRequests(t *testing.T) {
	c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/o/status_pages":
			fmt.Fprint(w, `{"pages":[{"id":"P1","name":"Acme"}],"total":1}`)
		case r.Method == http.MethodGet:
			fmt.Fprint(w, `[{"id":"D1","domain":"status.acme.com","verification_state":2,"verification_failure_reason":0,
				"txt_name":"_o2-verify.status.acme.com","verification_token":"o2v_x","is_holder":false,"serving_state":"pending",
				"last_checked_at":1766400000000000,"expires_at":1767000000000000},
				{"id":"D0","domain":"old.acme.com","verification_state":0,"serving_state":"expired","released_at":1766300000000000}]`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/verify"):
			fmt.Fprint(w, `{"id":"D1","domain":"status.acme.com","verification_state":1,"is_holder":true,"serving_state":"verified",
				"verified_at":1766400000000000,"txt_name":"_o2-verify.status.acme.com","verification_token":"o2v_x"}`)
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `{"id":"D2","domain":"new.acme.com","txt_name":"_o2-verify.new.acme.com","txt_value":"o2v_y","cname_target":null}`)
		case r.URL.Path == "/api/o/status_pages/domains/GONE":
			http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
		default:
			fmt.Fprint(w, `{"code":200,"message":"deleted"}`)
		}
	})
	ctx := context.Background()
	list, err := c.ListStatusPageDomains(ctx, "o", "P1")
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	d := list[0]
	if d.StatusPageID != "P1" || d.VerificationState != "failed" || d.FailureReason != "record_missing" || d.TXTValue != "o2v_x" ||
		d.LastCheckedAt == nil || d.LastCheckedAt.Unix() != 1766400000 || !d.Live() {
		t.Fatalf("claim = %+v", d)
	}
	if typ, name, value := d.DNSRecord(); typ != "TXT" || name != "_o2-verify.status.acme.com" || value != "o2v_x" {
		t.Fatalf("record = %s %s %s", typ, name, value)
	}
	if list[1].Live() {
		t.Fatal("an expired claim the list still shows is not live")
	}
	created, err := c.CreateStatusPageDomain(ctx, "o", "P1", "new.acme.com")
	if err != nil || created.ID != "D2" || created.TXTValue != "o2v_y" || created.VerificationState != "pending" || created.StatusPageID != "P1" {
		t.Fatalf("create = %+v, %v", created, err)
	}
	verified, err := c.VerifyStatusPageDomain(ctx, "o", "D1")
	if err != nil || verified.VerificationState != "verified" || !verified.IsHolder || verified.VerifiedAt == nil {
		t.Fatalf("verify = %+v, %v", verified, err)
	}
	if err := c.DeleteStatusPageDomain(ctx, "o", "GONE"); err != nil {
		t.Fatalf("deleting a released claim succeeds, got %v", err)
	}
	want := []string{
		"GET /api/o/status_pages/P1/domains",
		`POST /api/o/status_pages/P1/domains {"domain":"new.acme.com"}`,
		"POST /api/o/status_pages/domains/D1/verify",
		"DELETE /api/o/status_pages/domains/GONE",
		"GET /api/o/status_pages",
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestStatusPageDomainBuiltInTLSRecordIsACNAME(t *testing.T) {
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"id":"D3","domain":"status.acme.com","txt_name":null,"txt_value":null,"cname_target":"k3x.domains.o2.example"}`)
	})
	d, err := c.CreateStatusPageDomain(context.Background(), "o", "P1", "status.acme.com")
	if err != nil {
		t.Fatal(err)
	}
	if typ, name, value := d.DNSRecord(); typ != "CNAME" || name != "status.acme.com" || value != "k3x.domains.o2.example" {
		t.Fatalf("record = %s %s %s", typ, name, value)
	}
}

func TestStatusPageDomainFeatureErrors(t *testing.T) {
	for _, tc := range []struct {
		build, body string
		code        int
		enterprise  bool
		disabled    string
	}{
		{"opensource", `{"code":403,"message":"Notices and Custom Domains require an enterprise license"}`, 403, true, ""},
		{"enterprise", `{"code":400,"message":"validation: custom domains are not enabled on this installation"}`, 400, false, "ZO_STATUS_PAGE_DOMAIN_TLS"},
		{"cloud", `{"code":400,"message":"validation: custom domains are being set up for this region"}`, 400, false, "Cloud region"},
		{"cloud", `{"code":400,"message":"validation: custom domains need an active subscription"}`, 400, false, "paid"},
		{"enterprise", `{"code":400,"message":"validation: an organization may have at most 20 custom domains"}`, 400, false, ""},
	} {
		c, _ := statusPageServer(t, tc.build, func(w http.ResponseWriter, _ *http.Request, _ string) {
			http.Error(w, tc.body, tc.code)
		})
		_, err := c.CreateStatusPageDomain(context.Background(), "o", "P1", "status.acme.com")
		switch {
		case IsEnterpriseRequired(err) != tc.enterprise:
			t.Fatalf("%s: EnterpriseRequired = %v, want %v (%v)", tc.body, IsEnterpriseRequired(err), tc.enterprise, err)
		case (tc.disabled != "") != IsFeatureDisabled(err) || !strings.Contains(err.Error(), tc.disabled):
			t.Fatalf("%s: FeatureDisabled = %v, want hint %q (%v)", tc.body, IsFeatureDisabled(err), tc.disabled, err)
		}
	}
}

func TestStatusPageDomainOnAServerWithoutStatusPagesSaysWhy(t *testing.T) {
	// F6: with synthetics off every /status_pages route answers 404, which is the page list's reason, not custom domains.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusNotFound) })
	_, err := c.ListStatusPageDomains(context.Background(), "o", "P1")
	if !IsFeatureDisabled(err) || !strings.Contains(err.Error(), "ZO_SYNTHETICS_ENABLED") || strings.Contains(err.Error(), "custom domains") {
		t.Fatalf("a server without status pages is reported as such: %v", err)
	}
}

func TestStatusPageDomainDeleteNotFoundNeedsTheClaimGoneFromItsPage(t *testing.T) {
	// S2: a 404 from the delete is trusted only when the page's claim list no longer shows the claim live.
	for name, tc := range map[string]struct {
		list    string
		deleted bool
	}{
		"still listed live":  {`[{"id":"D1","domain":"status.acme.com","verification_state":0}]`, false},
		"listed as released": {`[{"id":"D1","domain":"status.acme.com","verification_state":0,"released_at":1766300000000000}]`, true},
		"no longer listed":   {`[]`, true},
	} {
		c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, tc.list)
		})
		err := c.DeleteStatusPageDomainOfPage(context.Background(), "o", "P1", "D1")
		if (err == nil) != tc.deleted || !strings.Contains(strings.Join(*calls, "\n"), "GET /api/o/status_pages/P1/domains") {
			t.Fatalf("%s: deleted = %v, want %v (calls %v)", name, err, tc.deleted, *calls)
		}
	}
}

func TestStatusPageRedirectNeverShowsItsTarget(t *testing.T) {
	// S3: a redirect is refused, and its Location, which the server chose, reaches no error text.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		http.Redirect(w, r, "https://elsewhere.example/landing?token=SECRETTOKEN", http.StatusFound)
	})
	_, err := c.GetStatusPage(context.Background(), "o", "P1")
	if err == nil || !errors.Is(err, ErrRedirect) || strings.Contains(err.Error(), "elsewhere") || strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("a redirect is refused without its target: %v", err)
	}
}

func TestStatusPageDomainGone(t *testing.T) {
	// Only a 404 a list confirmed counts; reply text, such as "domain not found", never does.
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"confirmed", &StatusPageAPIError{Code: 404, Missing: true}, true},
		{"bare 404", &StatusPageAPIError{Code: 404}, false},
		{"reply text", fmt.Errorf("API error (status 400): %s", `{"code":400,"message":"validation: domain not found"}`), false},
		{"nested text", fmt.Errorf("API error (status 503): %s", `(status 404) not found`), false},
		{"feature off", &FeatureDisabledError{Feature: "x", Err: &StatusPageAPIError{Code: 404, Missing: true}}, false},
	} {
		if got := IsStatusPageDomainGone(tc.err); got != tc.want {
			t.Fatalf("%s: gone = %v, want %v", tc.name, got, tc.want)
		}
	}
	if spec := StatusPageDomainSpecFromServer(StatusPageDomain{ID: "D1", Domain: "status.acme.com", StatusPageID: "P1"}); spec.StatusPageID != "P1" ||
		spec.Domain != "status.acme.com" || spec.StatusPageRef != "" {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestStatusPageDomainListRejectsNull(t *testing.T) {
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, `null`) })
	if list, err := c.ListStatusPageDomains(context.Background(), "o", "P1"); err == nil {
		t.Fatalf("a null list must not read as no claims, got %+v", list)
	}
}

func TestStatusPageDomainCheckReadsOneClaim(t *testing.T) {
	c, calls := statusPageServer(t, "enterprise", func(w http.ResponseWriter, r *http.Request, _ string) {
		if strings.Contains(r.URL.Path, "GONE") {
			http.Error(w, `{"code":400,"message":"validation: domain not found"}`, http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"id":"D1","domain":"status.acme.com","verification_state":0,"serving_state":"expired","released_at":1766300000000000}`)
	})
	d, err := c.CheckStatusPageDomain(context.Background(), "o", "D1")
	if err != nil || d.ID != "D1" || d.Live() {
		t.Fatalf("check = %+v, %v", d, err)
	}
	// A refusal of the ID is only a hint: the caller confirms the claim gone from its page's list.
	if _, err := c.CheckStatusPageDomain(context.Background(), "o", "GONE"); IsStatusPageDomainGone(err) || strings.Contains(err.Error(), "domain not found") {
		t.Fatalf("a 400 is not proof the claim is gone, and its text is not kept: %v", err)
	}
	if (*calls)[0] != "POST /api/o/status_pages/domains/D1/check" {
		t.Fatalf("calls = %v", *calls)
	}
}

func TestStatusPageDomainRepliesMustBeTheRequestedClaim(t *testing.T) {
	const other = `{"id":"D1","domain":"other.acme.com","verification_state":1,"is_holder":true,"serving_state":"verified"}`
	for _, tc := range []struct{ name, body string }{
		{"another claim", other},
		{"null", `null`},
		{"no id", `{"domain":"status.acme.com","verification_state":0}`},
		{"no state", `{"id":"D2","domain":"status.acme.com","serving_state":"pending"}`},
		{"no hostname", `{"id":"D2","verification_state":0}`},
	} {
		c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { fmt.Fprint(w, tc.body) })
		if d, err := c.VerifyStatusPageDomain(context.Background(), "o", "D2"); err == nil {
			t.Fatalf("verify %s: only claim D2 with its state is a verification: %+v", tc.name, d)
		}
		if d, err := c.CheckStatusPageDomain(context.Background(), "o", "D2"); err == nil {
			t.Fatalf("check %s: only claim D2 with its state is a read of it: %+v", tc.name, d)
		}
	}
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `[{"id":"D1","domain":"status.acme.com"}]`)
	})
	if list, err := c.ListStatusPageDomains(context.Background(), "o", "P1"); err == nil {
		t.Fatalf("a listed claim without its state is not pending: %+v", list)
	}
	c, _ = statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"id":"D9","domain":"other.acme.com","txt_name":"_o2-verify.other.acme.com","txt_value":"o2v_z"}`)
	})
	if d, err := c.CreateStatusPageDomain(context.Background(), "o", "P1", "status.acme.com"); err == nil {
		t.Fatalf("a claim returned for another hostname is not this claim: %+v", d)
	}
}

func TestStatusPageDomainTakenIsClassifiedWithoutTheReply(t *testing.T) {
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) {
		http.Error(w, `{"code":400,"message":"validation: domain is already claimed SERVERTEXT"}`, http.StatusBadRequest)
	})
	_, err := c.CreateStatusPageDomain(context.Background(), "o", "P1", "status.acme.com")
	if !IsStatusPageDomainTaken(err) || strings.Contains(err.Error(), "SERVERTEXT") {
		t.Fatalf("a taken hostname is classified in fixed text: %v", err)
	}
}

func TestStatusPageDomainBareDeleteNotFoundNeedsTheServer(t *testing.T) {
	// A 404 counts as deleted only while the same server answers its page list; otherwise it proves nothing.
	c, _ := statusPageServer(t, "enterprise", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusNotFound) })
	if err := c.DeleteStatusPageDomain(context.Background(), "o", "D1"); err == nil {
		t.Fatal("a 404 from a server that serves no status pages is not a deleted claim")
	}
}
