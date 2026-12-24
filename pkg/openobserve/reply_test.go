package openobserve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/go-logr/logr/funcr"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// cutShort answers status with a Content-Length longer than the body it sends, then closes the connection.
func cutShort(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"leak\":\"partial", status,
			http.StatusText(status))
		_ = buf.Flush()
		_ = conn.Close()
	}
}

// replyServer is a client of a fake OpenObserve that answers from handlers.
func replyServer(t *testing.T, handlers map[string]http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := handlers[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "u", "p", "", true)
	c.MaxRetries = -1
	return c
}

func replyDestination() *o2operator.OpenObserveDestination {
	return &o2operator.OpenObserveDestination{Spec: o2operator.OpenObserveDestinationSpec{Name: "d1", Type: "http",
		URL: "https://example.com/hook", Template: "tmpl"}}
}

func TestCutShortWriteRepliesFail(t *testing.T) {
	const path = "/api/default/alerts/destinations"
	c := replyServer(t, map[string]http.HandlerFunc{
		"POST " + path:                cutShort(http.StatusOK),
		"GET " + path + "/d1":         reply(http.StatusOK, `{"name":"d1","type":"http","url":"https://example.com/hook"}`),
		"PUT " + path + "/d1":         cutShort(http.StatusOK),
		"DELETE " + path + "/d1":      cutShort(http.StatusOK),
		"POST /api/default/functions": cutShort(http.StatusOK),
	})
	ctx := context.Background()
	fn := &o2operator.OpenObserveFunction{Spec: o2operator.OpenObserveFunctionSpec{Name: "fn", Function: "."}}
	for name, call := range map[string]struct {
		run    func() error
		method string
		path   string
	}{
		"create":          {func() error { return c.CreateDestination(ctx, "default", replyDestination()) }, "POST", path},
		"update":          {func() error { return c.UpdateDestination(ctx, "default", "d1", replyDestination()) }, "PUT", path + "/d1"},
		"delete":          {func() error { return c.DeleteDestination(ctx, "default", "d1") }, "DELETE", path + "/d1"},
		"function create": {func() error { return c.CreateFunction(ctx, "default", fn) }, "POST", "/api/default/functions"},
	} {
		err := call.run()
		var reply *ReplyReadError
		if err == nil || !errors.As(err, &reply) {
			t.Fatalf("%s: a 2xx reply cut short must fail: %v", name, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, call.method+" "+call.path) || !strings.Contains(msg, "(HTTP 200)") ||
			!strings.Contains(msg, "the write may have been applied") || strings.Contains(msg, "partial") {
			t.Fatalf("%s: the error names the request and status and says the write may have applied, never the body: %s", name, msg)
		}
		if !IsTemporary(err) {
			t.Fatalf("%s: a reply cut short is temporary", name)
		}
	}
}

func TestCutShortErrorRepliesAreNotTheirStatus(t *testing.T) {
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/busy": cutShort(http.StatusInternalServerError),
		"GET /api/default/alerts/destinations":      cutShort(http.StatusBadGateway),
	})
	ctx := context.Background()
	_, err := c.ListDestinationsWithContext(ctx, "default")
	var reply *ReplyReadError
	if !errors.As(err, &reply) || reply.Status != http.StatusBadGateway || !strings.Contains(err.Error(), "could not be read") ||
		strings.Contains(err.Error(), "partial") {
		t.Fatalf("an error reply that cannot be read keeps its status and drops the body: %v", err)
	}
	if _, err := c.GetDestinationByName(ctx, "default", "busy"); !errors.As(err, &reply) || IsNotFoundError(err) {
		t.Fatalf("a 500 cut short is a read error: %v", err)
	}
}

func TestTypedAPIErrorsKeepTheirText(t *testing.T) {
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/templates":          reply(http.StatusServiceUnavailable, `busy`),
		"DELETE /api/default/alerts/destinations/d1": reply(http.StatusConflict, `in use`),
	})
	_, err := c.ListAlertTemplates(context.Background(), "default")
	if HTTPStatus(err) != http.StatusServiceUnavailable || err.Error() != "API error (status 503): busy" || !IsTemporary(err) {
		t.Fatalf("an error reply carries its status as a type and keeps its text: %v (%d)", err, HTTPStatus(err))
	}
	err = c.DeleteDestination(context.Background(), "default", "d1")
	if HTTPStatus(err) != http.StatusConflict || !IsConflictError(err) || IsTemporary(err) {
		t.Fatalf("a 409 is typed, still a conflict, and not temporary: %v", err)
	}
}

func TestIsTemporary(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"429", &APIError{Code: http.StatusTooManyRequests}, true},
		{"502 wrapped", fmt.Errorf("x: %w", &APIError{Code: http.StatusBadGateway}), true},
		{"status page 503", &StatusPageAPIError{Code: http.StatusServiceUnavailable}, true},
		{"400", &APIError{Code: http.StatusBadRequest}, false},
		{"text mentioning 503", errors.New("API error (status 503): pasted"), false},
		{"reset", fmt.Errorf("x: %w", syscall.ECONNRESET), true},
		{"refused", fmt.Errorf("x: %w", syscall.ECONNREFUSED), true},
		{"unexpected EOF", io.ErrUnexpectedEOF, true},
		{"deadline", context.DeadlineExceeded, true},
		{"redirect", fmt.Errorf("x: %w", ErrRedirect), false},
		{"too large", &ReplyReadError{Method: "GET", Path: "/x", Status: 200, Err: ErrResponseTooLarge}, false},
	} {
		if got := IsTemporary(tc.err); got != tc.want {
			t.Errorf("%s: IsTemporary = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestConfigReadDebugLogNeverShowsARedirectTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/organizations" {
			_, _ = w.Write([]byte(`{"data":[{"identifier":"default","name":"default"}]}`))
			return
		}
		http.Redirect(w, r, "https://elsewhere.example.com/login?token=SECRET", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "u", "p", "", true)
	var buf bytes.Buffer
	c.Log = funcr.New(func(prefix, args string) { buf.WriteString(args + "\n") }, funcr.Options{Verbosity: 10})
	_ = c.ValidateConnection("default")
	if strings.Contains(buf.String(), "SECRET") || strings.Contains(buf.String(), "elsewhere") {
		t.Fatalf("a redirect target reached the log: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "Could not read OpenObserve config") {
		t.Fatalf("the failed read is still logged, with fixed fields: %s", buf.String())
	}
}

// sendsPart answers status and declares length bytes, sends only body, then closes the connection.
func sendsPart(status, length int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", status, http.StatusText(status), length, body)
		_ = buf.Flush()
		_ = conn.Close()
	}
}

func TestReadsOfIncompleteRepliesFail(t *testing.T) {
	// R11, R17: a complete JSON value or a bare status is not a complete reply when the declared body never arrived.
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/d1":   sendsPart(http.StatusOK, 200, `{"name":"d1"}`),
		"GET /api/default/alerts/destinations/gone": sendsPart(http.StatusNotFound, 100, `{`),
	})
	var reply *ReplyReadError
	if d, err := c.GetDestinationByName(context.Background(), "default", "d1"); !errors.As(err, &reply) || d != nil {
		t.Fatalf("a read of 13 of 200 bytes fails: %+v %v", d, err)
	}
	if _, err := c.GetDestinationByName(context.Background(), "default", "gone"); !errors.As(err, &reply) || IsNotFoundError(err) {
		t.Fatalf("a 404 whose body was cut short is not proof of absence: %v", err)
	}
}

func TestReplyCutShortAtTheSizeLimitFails(t *testing.T) {
	// R18: the probe past the limit must pass on the connection's error, not turn it into a clean end.
	c := replyServer(t, map[string]http.HandlerFunc{"POST /api/default/alerts/destinations": sendsPart(http.StatusOK, 100, `{}`)})
	c.MaxResponseBytes = 2
	var reply *ReplyReadError
	if err := c.CreateDestination(context.Background(), "default", replyDestination()); !errors.As(err, &reply) {
		t.Fatalf("2 of 100 bytes at a limit of 2 is a cut-short reply: %v", err)
	}
}

func TestMissingDestinationIsATyped404(t *testing.T) {
	// R19: callers classify by HTTPStatus, never by text.
	c := replyServer(t, nil)
	_, err := c.GetDestinationByName(context.Background(), "default", "d1")
	if HTTPStatus(err) != http.StatusNotFound || !IsNotFoundError(err) {
		t.Fatalf("a missing destination is a typed 404: %v (%d)", err, HTTPStatus(err))
	}
}

func TestClientSideFailuresAreNotTemporary(t *testing.T) {
	// F17: a request the client refuses to send fails the same way every time.
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"invalid header value", &url.Error{Op: "Post", URL: "https://o2", Err: errors.New(`net/http: invalid header field value for "Authorization"`)}, false},
		{"dial refused", &url.Error{Op: "Post", URL: "https://o2", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}, true},
		{"DNS", &url.Error{Op: "Get", URL: "https://o2", Err: &net.DNSError{Err: "no such host", Name: "o2"}}, true},
		{"timeout", &url.Error{Op: "Get", URL: "https://o2", Err: context.DeadlineExceeded}, true},
		{"server closed", &url.Error{Op: "Get", URL: "https://o2", Err: io.EOF}, true},
		{"TLS alert from the server", &url.Error{Op: "Get", URL: "https://o2", Err: &net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}}, false},
	} {
		if got := IsTemporary(tc.err); got != tc.want {
			t.Errorf("%s: IsTemporary = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAlertFolderSearchKeepsATemporaryFailure(t *testing.T) {
	// R07: a refused org-wide list must not hide a folder list cut short, which a retry may get past.
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("folder") == "default" {
				_, _ = w.Write([]byte(`{"list":[]}`))
				return
			}
			http.Error(w, `{"message":"no"}`, http.StatusForbidden)
		},
		"GET /api/v2/default/folders/alerts": cutShort(http.StatusOK),
	})
	if _, err := c.FindAlertFolder(context.Background(), "default", "A1", "default"); !IsTemporary(err) {
		t.Fatalf("the cut-short folder list is the error a retry can fix: %v", err)
	}
}

func TestAlertFolderSearchKeepsATemporaryListFailureWhenNoFolderIsListed(t *testing.T) {
	// R05: an empty folder list covers neither the default folder nor the org-wide list that failed.
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts":         reply(http.StatusServiceUnavailable, `busy`),
		"GET /api/v2/default/folders/alerts": reply(http.StatusOK, `{"list":[]}`),
	})
	if _, err := c.FindAlertFolder(context.Background(), "default", "A1", "default"); !IsTemporary(err) {
		t.Fatalf("the failed lists are the error a retry can fix: %v", err)
	}
}

func TestConfigValidationNamesAStatusPageDomainHost(t *testing.T) {
	// RE2: a server in status page proxy mode answers a host other than its own URL as a custom domain, so every API call
	// gets 404; the Config must say how to fix that instead of showing a bare 404.
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/organizations": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("This domain isn't connected to a status page yet."))
		},
	})
	err := c.ValidateConnection("default")
	host, _, _ := strings.Cut(strings.TrimPrefix(c.BaseURL, "http://"), ":")
	if err == nil || !strings.Contains(err.Error(), "custom status page domain") || HTTPStatus(err) != http.StatusNotFound {
		t.Fatalf("the error explains the status page domain routing and keeps the 404: %v", err)
	}
	// F33: setting ZO_WEB_URL to the operator's endpoint would take the public hostname off the app hosts.
	if strings.Contains(err.Error(), "ZO_WEB_URL") || !strings.Contains(err.Error(), "add "+host+" to ZO_STATUS_PAGE_DOMAIN_APP_HOSTS") {
		t.Fatalf("the fix named is the app host list, with the host name the server matches: %v", err)
	}
}

func TestDestinationWritesTheOpenSourceEditionRefusesAreEnterpriseRequired(t *testing.T) {
	// KE1: today's open source server refuses pipeline destinations with 403 "Not supported in the open source version".
	const notSupported = `{"code":403,"message":"Not supported in the open source version"}`
	pipeline := replyDestination()
	pipeline.Spec.Template, pipeline.Spec.DestinationTypeName = "", "openobserve"
	c := replyServer(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/d1": reply(http.StatusOK, `{"name":"d1","type":"http"}`),
		"POST /api/default/alerts/destinations":   reply(http.StatusForbidden, notSupported),
		"PUT /api/default/alerts/destinations/d1": reply(http.StatusForbidden, notSupported),
		"POST /api/two/alerts/destinations":       reply(http.StatusForbidden, `{"code":403,"message":"Unauthorized Access"}`),
	})
	ctx := context.Background()
	for name, err := range map[string]error{
		"create": c.CreateDestination(ctx, "default", pipeline),
		"update": c.UpdateDestination(ctx, "default", "d1", pipeline),
	} {
		if !IsEnterpriseRequired(err) || HTTPStatus(err) != http.StatusForbidden || !strings.Contains(err.Error(), "Pipeline destinations") {
			t.Fatalf("%s: the edition's refusal is EnterpriseRequired and keeps the 403: %v", name, err)
		}
	}
	if err := c.CreateDestination(ctx, "two", pipeline); err == nil || IsEnterpriseRequired(err) {
		t.Fatalf("a permission refusal stays a plain 403: %v", err)
	}
}
