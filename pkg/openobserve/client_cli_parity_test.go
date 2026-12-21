package openobserve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recordServer answers every request with reply and records the last method, URL and body
func recordServer(t *testing.T, reply string) (*httptest.Server, *[3]string) {
	t.Helper()
	var got [3]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = [3]string{r.Method, r.URL.RequestURI(), string(body)}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestRawUpdatesSendTheBodyToTheRightEndpoint(t *testing.T) {
	srv, got := recordServer(t, `{}`)
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	v := int64(3)

	cases := []struct {
		name     string
		call     func() error
		wantURI  string
		wantKeys map[string]interface{}
	}{
		{"template", func() error { return c.UpdateTemplateRaw(ctx, "org1", "t 1", []byte(`{"name":"t 1"}`)) },
			"/api/org1/alerts/templates/t%201", map[string]interface{}{"name": "t 1"}},
		{"alert destination", func() error { return c.UpdateDestinationRaw(ctx, "org1", "d", false, []byte(`{"name":"d"}`)) },
			"/api/org1/alerts/destinations/d", map[string]interface{}{"name": "d"}},
		{"pipeline destination", func() error { return c.UpdateDestinationRaw(ctx, "org1", "d", true, []byte(`{"name":"d"}`)) },
			"/api/org1/alerts/destinations/d?module=pipeline", map[string]interface{}{"name": "d"}},
		{"function", func() error { return c.UpdateFunctionRaw(ctx, "org1", "f", []byte(`{"name":"f"}`)) },
			"/api/org1/functions/f", map[string]interface{}{"name": "f"}},
		{"pipeline", func() error { return c.UpdatePipelineRaw(ctx, "org1", "77", &v, []byte(`{"name":"p"}`)) },
			"/api/org1/pipelines", map[string]interface{}{"name": "p", "pipeline_id": "77", "version": float64(3)}},
		{"dashboard", func() error {
			return c.UpdateDashboardRaw(ctx, "org1", "123", "f1", "h9", []byte(`{"title":"x","version":8}`))
		}, "/api/org1/dashboards/123?folder=f1&hash=h9", map[string]interface{}{"title": "x", "dashboardId": "123"}},
	}
	for _, tc := range cases {
		if err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got[0] != http.MethodPut || got[1] != tc.wantURI {
			t.Fatalf("%s: sent %s %s, want PUT %s", tc.name, got[0], got[1], tc.wantURI)
		}
		var body map[string]interface{}
		if err := json.Unmarshal([]byte(got[2]), &body); err != nil {
			t.Fatalf("%s: body is not JSON: %s", tc.name, got[2])
		}
		for k, want := range tc.wantKeys {
			if body[k] != want {
				t.Fatalf("%s: body[%s] = %v, want %v (%s)", tc.name, k, body[k], want, got[2])
			}
		}
	}
}

func TestRawUpdateReportsServerErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"Function not found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "u", "p", "", true).UpdateFunctionRaw(context.Background(), "o", "f", []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("want a 404 error, got %v", err)
	}
}

func TestCompositeValidateAndReferences(t *testing.T) {
	srv, got := recordServer(t, `{"valid":false,"children":[{"alert_id":"a1","accessible":false}],"warnings":[{"code":"child_not_found","alert_id":"a1"}]}`)
	c := NewClient(srv.URL, "u", "p", "", true)
	res, err := c.ValidateCompositeCondition(context.Background(), "o", json.RawMessage(`{"expression":"a1 AND a2"}`), "c9")
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != http.MethodPost || got[1] != "/api/v2/o/alerts/composites/validate" {
		t.Fatalf("sent %s %s", got[0], got[1])
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(got[2]), &body)
	if string(body["composite_condition"]) != `{"expression":"a1 AND a2"}` || string(body["composite_id"]) != `"c9"` {
		t.Fatalf("body %s", got[2])
	}
	if res.Valid || len(res.Warnings) != 1 || res.Warnings[0].Code != "child_not_found" || len(res.Children) != 1 {
		t.Fatalf("decoded %+v", res)
	}

	srv2, got2 := recordServer(t, `{"references":[{"alert_id":"c1","name":"parent","folder_id":"default"}],"hidden_reference_count":2}`)
	refs, err := NewClient(srv2.URL, "u", "p", "", true).ListCompositeReferences(context.Background(), "o", "a/1")
	if err != nil {
		t.Fatal(err)
	}
	if got2[0] != http.MethodGet || got2[1] != "/api/v2/o/alerts/a%2F1/composite-references" {
		t.Fatalf("sent %s %s", got2[0], got2[1])
	}
	if len(refs.References) != 1 || refs.References[0].Name != "parent" || refs.HiddenReferenceCount != 2 {
		t.Fatalf("decoded %+v", refs)
	}
}

func TestGetRumToken(t *testing.T) {
	srv, got := recordServer(t, `{"data":{"user":"u@example.com","rum_token":"rumXYZ"}}`)
	tok, err := NewClient(srv.URL, "u", "p", "", true).GetRumToken(context.Background(), "o")
	if err != nil {
		t.Fatal(err)
	}
	if got[1] != "/api/o/rumtoken" || tok.User != "u@example.com" || tok.RumToken == nil || *tok.RumToken != "rumXYZ" {
		t.Fatalf("sent %s, decoded %+v", got[1], tok)
	}
}

func TestRawUpdatesRejectJSONNull(t *testing.T) {
	srv, got := recordServer(t, `{}`)
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	calls := map[string]func() error{
		"pipeline":  func() error { return c.UpdatePipelineRaw(ctx, "org1", "77", nil, []byte(`null`)) },
		"dashboard": func() error { return c.UpdateDashboardRaw(ctx, "org1", "123", "", "", []byte(` null `)) },
	}
	for name, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "not a JSON object") {
			t.Fatalf("%s: want a not-a-JSON-object error, got %v", name, err)
		}
		if got[0] != "" {
			t.Fatalf("%s: sent %s %s for a null body", name, got[0], got[1])
		}
	}
}

func TestRawUpdateKeepsLargeIntegersExact(t *testing.T) {
	srv, got := recordServer(t, `{}`)
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	v := int64(9007199254740993)
	const big = `1700000000000000001`
	// Each request is checked right after it is sent, since got records only the last one.
	calls := []struct {
		name, want string
		call       func() error
	}{
		{"pipeline", `"pipeline_id":"77"`, func() error {
			return c.UpdatePipelineRaw(ctx, "org1", "77", &v, []byte(`{"name":"p","nodes":[{"data":{"ts":`+big+`}}]}`))
		}},
		{"dashboard", `"dashboardId":"D1"`, func() error {
			return c.UpdateDashboardRaw(ctx, "org1", "D1", "", "", []byte(`{"title":"x","tabs":[{"panels":[{"config":{"timestampNs":`+big+`}}]}]}`))
		}},
	}
	for _, tc := range calls {
		if err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !strings.Contains(got[2], big) {
			t.Fatalf("%s: %s changed in the raw update: %s", tc.name, big, got[2])
		}
		if !strings.Contains(got[2], tc.want) {
			t.Fatalf("%s: %s not set: %s", tc.name, tc.want, got[2])
		}
	}
	if err := c.UpdatePipelineRaw(ctx, "org1", "77", &v, []byte(`{"name":"p"}`)); err != nil || !strings.Contains(got[2], `"version":9007199254740993`) {
		t.Fatalf("pipeline version not exact: %v %s", err, got[2])
	}
}
