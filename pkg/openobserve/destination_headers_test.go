package openobserve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func headerFrom(name string) o2operator.HeaderFromSecret {
	return o2operator.HeaderFromSecret{Name: name, ValueFrom: o2operator.SecretKeyRef{Name: "s", Key: "k"}}
}

func TestIsHTTPToken(t *testing.T) {
	for _, ok := range []string{"Authorization", "X-Api-Key", "DD-API-KEY", "a!#$%&'*+-.^_`|~9"} {
		if !IsHTTPToken(ok) {
			t.Fatalf("%q is a token", ok)
		}
	}
	for _, bad := range []string{"", "X Api", "X:Api", "X-Ä", "X\r\nY", "a/b", `"q"`, "(x)"} {
		if IsHTTPToken(bad) {
			t.Fatalf("%q is not a token", bad)
		}
	}
}

func TestHeaderValueProblem(t *testing.T) {
	for v, want := range map[string]string{
		"":                        "empty",
		"short-7":                 "shorter than 8 bytes",
		"\xffabcdefgh":            "UTF-8",
		"abcdefgh\rb":             "control",
		"abcdefgh\nb":             "control",
		"abcdefgh\tb":             "control",
		"abcdefgh\x00":            "control",
		"abcdefgh\x7f":            "control",
		"abcdefgh\u0085":          "control",
		strings.Repeat("a", 8193): "8192",
	} {
		if got := HeaderValueProblem([]byte(v)); !strings.Contains(got, want) {
			t.Fatalf("%q: %q, want %q", v, got, want)
		}
	}
	// F13 (round 3), F15 (round 4): neither refusal tells the value's length.
	if got := HeaderValueProblem([]byte("abc")); strings.Contains(got, "3") {
		t.Fatalf("the refusal tells the length: %s", got)
	}
	if got := HeaderValueProblem([]byte(strings.Repeat("a", 9001))); strings.Contains(got, "9001") || !strings.Contains(got, "more than 8192 bytes") {
		t.Fatalf("the refusal tells the length: %s", got)
	}
	for _, v := range []string{"Bearer abc", "Splunk 0f-ü", strings.Repeat("a", 8192)} {
		if got := HeaderValueProblem([]byte(v)); got != "" {
			t.Fatalf("%.20q is sendable: %s", v, got)
		}
	}
}

func TestHeadersFromErrors(t *testing.T) {
	http := func(headers map[string]string, from ...o2operator.HeaderFromSecret) o2operator.OpenObserveDestinationSpec {
		return o2operator.OpenObserveDestinationSpec{Type: "http", Headers: headers, HeadersFrom: from}
	}
	for name, tc := range map[string]struct {
		spec o2operator.OpenObserveDestinationSpec
		want string
	}{
		"repeated":             {http(nil, headerFrom("X-Key"), headerFrom("X-Key")), "repeats headersFrom[0]"},
		"repeated, any case":   {http(nil, headerFrom("X-Key"), headerFrom("x-key")), "repeats headersFrom[0]"},
		"in headers too":       {http(map[string]string{"X-Key": "v"}, headerFrom("X-Key")), "both headers"},
		"in headers, any case": {http(map[string]string{"authorization": "v"}, headerFrom("Authorization")), "both headers"},
		"not a token":          {http(nil, headerFrom("X Key")), "not an HTTP header name"},
		"email":                {o2operator.OpenObserveDestinationSpec{Type: "email", HeadersFrom: []o2operator.HeaderFromSecret{headerFrom("X")}}, "only for http"},
		"sns":                  {o2operator.OpenObserveDestinationSpec{Type: "sns", HeadersFrom: []o2operator.HeaderFromSecret{headerFrom("X")}}, "only for http"},
	} {
		errs := HeadersFromErrors(tc.spec)
		if len(errs) == 0 || !strings.Contains(strings.Join(errs, "\n"), tc.want) {
			t.Fatalf("%s: %v, want %q", name, errs, tc.want)
		}
	}
	if errs := HeadersFromErrors(http(map[string]string{"Content-Type": "application/json"}, headerFrom("Authorization"), headerFrom("X-Key"))); errs != nil {
		t.Fatalf("distinct names are admitted: %v", errs)
	}
	if errs := HeadersFromErrors(o2operator.OpenObserveDestinationSpec{Type: "email"}); errs != nil {
		t.Fatalf("an email destination without headersFrom is as on main: %v", errs)
	}
}

func TestRedactValuesRemovesEveryForm(t *testing.T) {
	const v = `p<a>s&s"w/o rd+é`
	jsonHTML, _ := json.Marshal(v)
	forms := []string{v, strings.Trim(string(jsonHTML), `"`), `p<a>s&s\"w/o rd+é`, url.QueryEscape(v), url.PathEscape(v),
		base64.StdEncoding.EncodeToString([]byte(v)), base64.URLEncoding.EncodeToString([]byte(v)),
		base64.RawStdEncoding.EncodeToString([]byte(v)), base64.RawURLEncoding.EncodeToString([]byte(v))}
	text := "reply: " + strings.Join(forms, " | ")
	got := RedactValues(text, []string{v, ""})
	for _, f := range forms {
		if strings.Contains(got, f) {
			t.Fatalf("form %q survives: %s", f, got)
		}
	}
	if strings.Count(got, RedactedValue) < len(forms)-2 || !strings.HasPrefix(got, "reply: ") {
		t.Fatalf("each form is replaced and the rest kept: %s", got)
	}
	if RedactValues("nothing here", []string{v}) != "nothing here" {
		t.Fatal("text without a value is unchanged")
	}
}

func TestRedactValuesKeepsTheTextAroundAQuoteEndedValue(t *testing.T) {
	// R05 (round 2): only the enclosing quotes of an encoded form are removed, so a value ending in a quote is matched whole.
	const v = `s3cret-value"`
	jsonForm, _ := json.Marshal(v)
	text := `setting="` + string(jsonForm[1:len(jsonForm)-1]) + `" other s3cret-value\green`
	if got, want := RedactValues(text, []string{v}), `setting="[REDACTED]" other s3cret-value\green`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRedactValuesNeverRewritesItsOwnMarkers(t *testing.T) {
	// R06, F2 (round 2): one pass over the original text; a value inside the marker does not rewrite it.
	if got := RedactValues("northwind1 westerlies", []string{"northwind1", "westerlies", "REDACTED"}); got != "[REDACTED] [REDACTED]" {
		t.Fatalf("got %s", got)
	}
}

func TestRedactValuesScrubsAValueEchoedUnquotedAndInsideEscapedJSON(t *testing.T) {
	// F6 (round 2): every value, now at least 8 bytes, is scrubbed in every form, wherever it appears.
	const v = "tok-0001-abc"
	text := `{"message":"invalid header value tok-0001-abc"} body {\"X-Api-Key\":\"tok-0001-abc\"}`
	if got, want := RedactValues(text, []string{v}), `{"message":"invalid header value [REDACTED]"} body {\"X-Api-Key\":\"[REDACTED]\"}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestClientRefusesUnresolvedHeadersFrom(t *testing.T) {
	// R04 (round 2): a destination whose headersFrom is not resolved into headers is never sent, so no header is dropped.
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sent++; fmt.Fprint(w, `{}`) }))
	defer srv.Close()
	c := NewClient(srv.URL, "u", "p", "", true)
	dest := &o2operator.OpenObserveDestination{Spec: o2operator.OpenObserveDestinationSpec{Name: "d", Type: "http", URL: "https://x.example.com",
		HeadersFrom: []o2operator.HeaderFromSecret{headerFrom("X-Region")}}}
	if err := c.CreateDestination(context.Background(), "default", dest); err == nil || !strings.Contains(err.Error(), "headersFrom") {
		t.Fatalf("create refuses: %v", err)
	}
	if err := c.UpdateDestination(context.Background(), "default", "d", dest); err == nil || !strings.Contains(err.Error(), "headersFrom") {
		t.Fatalf("update refuses: %v", err)
	}
	if sent != 0 {
		t.Fatalf("nothing is sent: %d requests", sent)
	}
}

func TestDropReplyKeepsOnlyTheClassification(t *testing.T) {
	// Round 5: an error for a destination with headersFrom is told by its class and status; checks still see the cause.
	body := `{"message":"HOSTILE-REPLY tok-0001-abc"}`
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"refused":    {apiErrorf(400, "failed to update destination: %s (status 400)", body), "status 400"},
		"conflict":   {apiErrorf(409, "destination is currently in use: %s (status 409)", body), "status 409"},
		"enterprise": {&EnterpriseRequiredError{Feature: "x", Err: apiErrorf(403, "%s (status 403)", body)}, "Enterprise"},
		"redirect":   {fmt.Errorf("failed to send request: %w: Location https://evil.example.com/?k=tok-0001-abc", ErrRedirect), "redirected"},
		"read":       {&ReplyReadError{Method: "GET", Status: 500, Err: fmt.Errorf("cut %s", body)}, "HTTP 500"},
		"cut write":  {&ReplyReadError{Method: "POST", Status: 201, Err: fmt.Errorf("cut %s", body)}, "may have been applied"},
		"other":      {fmt.Errorf("weird %s", body), "failed"},
		"wrong read": {CheckDestinationRead("d1", &Destination{Name: "tok-0001-abc"}), "another destination"},
	} {
		got := DropReply(tc.err)
		if strings.Contains(got.Error(), "HOSTILE") || strings.Contains(got.Error(), "tok-0001-abc") || strings.Contains(got.Error(), "evil") ||
			!strings.Contains(got.Error(), tc.want) || !errors.Is(got, tc.err) {
			t.Fatalf("%s: %q", name, got.Error())
		}
	}
	if !IsConflictError(DropReply(apiErrorf(409, "%s (status 409)", body))) || !IsNotFoundError(DropReply(apiErrorf(404, "%s (status 404)", body))) ||
		!IsTemporary(DropReply(apiErrorf(503, "%s (status 503)", body))) {
		t.Fatal("the classification checks still see the cause")
	}
	if DropReply(nil) != nil {
		t.Fatal("nil stays nil")
	}
}

func TestUpdateDestinationRefusesAReadThatCannotBeKept(t *testing.T) {
	// R04 (round 5), F16, F18 (round 4): a read that is another destination, none, or one without its type sends no PUT.
	for read, want := range map[string]string{`null`: "no destination", `{}`: "no destination", `{"name":"d1"}`: "no type",
		`{"name":"d2","type":"http"}`: `named "d2"`,
		`{"name":"d1","type":"  "}`:   "no type", `{"name":"d1","type":"\t"}`: "no type"} {
		puts := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				puts++
			}
			fmt.Fprint(w, read)
		}))
		c := NewClient(srv.URL, "u", "p", "", true)
		dest := &o2operator.OpenObserveDestination{Spec: o2operator.OpenObserveDestinationSpec{Name: "d1", Type: "http", URL: "https://x.example.com"}}
		err := c.UpdateDestination(context.Background(), "default", "d1", dest)
		srv.Close()
		if err == nil || !errors.Is(err, ErrNotThisDestination) || !strings.Contains(err.Error(), want) || puts != 0 {
			t.Fatalf("%s: %v, %d PUTs", read, err, puts)
		}
	}
}

func TestDropReplyOfACutShortReplyIsNotAStatusClaim(t *testing.T) {
	// R01, R04, R05, F30 (round 7): a cut-short 404 or 409 is neither absence nor in use once dropped, and a successful
	// write cut short or over the size limit keeps its warning.
	for _, code := range []int{404, 409} {
		cut := DropReply(&ReplyReadError{Method: "GET", Status: code, Err: fmt.Errorf("unexpected EOF")})
		if IsNotFoundError(cut) || IsConflictError(cut) || !IsTemporary(cut) {
			t.Fatalf("cut-short %d: %q", code, cut.Error())
		}
	}
	big := DropReply(&ReplyReadError{Method: "POST", Status: 201, Err: ErrResponseTooLarge})
	if !strings.Contains(big.Error(), "may have been applied") || !strings.Contains(big.Error(), "O2_MAX_RESPONSE_BYTES") || !strings.Contains(big.Error(), "201") {
		t.Fatalf("an oversized 201 keeps its warning: %q", big.Error())
	}
}

func TestDropReplyRestatesAJoinedError(t *testing.T) {
	// R06 (round 7): only an error that is itself dropped is returned as it is; a join is restated whole.
	joined := errors.Join(DropReply(apiErrorf(503, "first (status 503)")), apiErrorf(400, "second HOSTILE-REPLY (status 400)"))
	if got := DropReply(joined).Error(); strings.Contains(got, "HOSTILE") {
		t.Fatalf("the second reply is dropped too: %q", got)
	}
}
