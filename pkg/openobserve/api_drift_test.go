package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// recorded is one request the fake server received
type recorded struct {
	Method, Path, Query string
	Body                []byte
}

// recorder is a fake OpenObserve that logs every request and answers from handlers keyed by "METHOD /path"
type recorder struct {
	mu       sync.Mutex
	requests []recorded
	handlers map[string]http.HandlerFunc
}

func newRecorder(t *testing.T, handlers map[string]http.HandlerFunc) (*recorder, *Client) {
	t.Helper()
	rec := &recorder{handlers: handlers}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.requests = append(rec.requests, recorded{r.Method, r.URL.Path, r.URL.RawQuery, body})
		rec.mu.Unlock()
		if h, ok := rec.handlers[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL+"/", "user@example.com", "pass", "", true)
	c.sleep = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	return rec, c
}

// find returns the requests matching method and path
func (r *recorder) find(method, path string) []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recorded
	for _, req := range r.requests {
		if req.Method == method && req.Path == path {
			out = append(out, req)
		}
	}
	return out
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func decodeBody(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("request body is not a JSON object: %v: %s", err, raw)
	}
	return m
}

func baseAlert() *o2operator.OpenObserveAlert {
	return &o2operator.OpenObserveAlert{Spec: o2operator.OpenObserveAlertSpec{
		Name:           "a1",
		StreamName:     "app",
		StreamType:     "logs",
		Enabled:        true,
		Destinations:   []string{"d1"},
		QueryCondition: o2operator.QueryCondition{Type: "sql", SQL: "select count(*) from app"},
		TriggerCondition: o2operator.TriggerCondition{
			Frequency: 5, FrequencyType: "minutes", Period: 5, Operator: ">=", Threshold: 3,
		},
	}}
}

func buildPayload(t *testing.T, alert *o2operator.OpenObserveAlert) map[string]interface{} {
	t.Helper()
	c := NewClient("http://unused", "u", "p", "", true)
	payload, err := c.buildAlertPayload("default", alert)
	if err != nil {
		t.Fatalf("buildAlertPayload: %v", err)
	}
	m, err := toJSONMap(payload)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestNewClientTrimsTrailingSlash(t *testing.T) {
	c := NewClient("https://o2.example.com///", "u", "p", "", true)
	if c.BaseURL != "https://o2.example.com" {
		t.Fatalf("BaseURL = %q", c.BaseURL)
	}
}

func TestRateLimitedRequestIsRetried(t *testing.T) {
	var calls int
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"POST /api/default/functions": func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"code":429,"error":"rate_limit_exceeded"}`)
				return
			}
			fmt.Fprint(w, `{}`)
		},
	})
	fn := &o2operator.OpenObserveFunction{Spec: o2operator.OpenObserveFunctionSpec{Name: "fn", Function: ".x = 1"}}
	if err := c.CreateFunction(context.Background(), "default", fn); err != nil {
		t.Fatalf("expected success after one 429, got %v", err)
	}
	reqs := rec.find("POST", "/api/default/functions")
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	if string(reqs[0].Body) != string(reqs[1].Body) || len(reqs[1].Body) == 0 {
		t.Fatalf("retried request must resend the same body: %q vs %q", reqs[0].Body, reqs[1].Body)
	}
}

func TestRateLimitRetryGivesUpAfterMaxRetries(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": reply(http.StatusTooManyRequests, `{"error":"rate_limit_exceeded"}`),
	})
	_, err := c.ListFunctions(context.Background(), "default")
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected a 429 error, got %v", err)
	}
	if n := rec.count(); n != maxRateLimitRetries+1 {
		t.Fatalf("expected %d requests, got %d", maxRateLimitRetries+1, n)
	}
}

func TestRateLimitRetriesFollowMaxRetries(t *testing.T) {
	for _, tc := range []struct{ maxRetries, wantRequests int }{{0, maxRateLimitRetries + 1}, {2, 3}, {-1, 1}} {
		rec, c := newRecorder(t, map[string]http.HandlerFunc{
			"GET /api/default/functions": reply(http.StatusTooManyRequests, `{"error":"rate_limit_exceeded"}`),
		})
		c.MaxRetries = tc.maxRetries
		if _, err := c.ListFunctions(context.Background(), "default"); err == nil {
			t.Fatalf("MaxRetries %d: expected a 429 error", tc.maxRetries)
		}
		if n := rec.count(); n != tc.wantRequests {
			t.Fatalf("MaxRetries %d: %d requests, want %d", tc.maxRetries, n, tc.wantRequests)
		}
	}
}

func TestOtherTooManyRequestsIsNotRetried(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": reply(http.StatusTooManyRequests, `{"error":"too many login attempts"}`),
	})
	if _, err := c.ListFunctions(context.Background(), "default"); err == nil {
		t.Fatal("expected an error")
	}
	if n := rec.count(); n != 1 {
		t.Fatalf("a non rate-limiter 429 must not be retried, got %d requests", n)
	}
}

func TestRateLimitRetryHonoursContext(t *testing.T) {
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": reply(http.StatusTooManyRequests, `{"error":"rate_limit_exceeded"}`),
	})
	c.sleep = sleepCtx
	// A cancel without a deadline: the retry sleeps and must wake when the context ends.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := c.ListFunctions(ctx, "default")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the context cancellation, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("retry did not stop when the context ended")
	}
}

func TestRetryDelay(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "3")
	if d, ok := retryDelay(h, 0); !ok || d != 3*time.Second {
		t.Fatalf("Retry-After 3 gave %v %v", d, ok)
	}
	h.Set("Retry-After", "600")
	if _, ok := retryDelay(h, 0); ok {
		t.Fatal("a Retry-After above the cap must not be waited out")
	}
	if d, ok := retryDelay(http.Header{}, 10); !ok || d > retryMaxDelay || d < retryMaxDelay/2 {
		t.Fatalf("backoff must cap at %v, got %v", retryMaxDelay, d)
	}
}

func TestAllClientCallsGoThroughRetryPath(t *testing.T) {
	// GetAlert used to call HTTPClient.Do directly and skipped the retry.
	var calls int
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts/abc": func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":"rate_limit_exceeded"}`)
				return
			}
			fmt.Fprint(w, `{"id":"abc"}`)
		},
	})
	if _, err := c.GetAlert("default", "abc"); err != nil || calls != 2 {
		t.Fatalf("GetAlert: err=%v calls=%d", err, calls)
	}
}

func TestConfigFallsBackToOrgConfig(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/myorg/config": reply(http.StatusOK, `{"build_type":"opensource","version":"v0.50.0"}`),
	})
	info, err := c.GetConfigInfoForOrg(context.Background(), "myorg")
	if err != nil {
		t.Fatalf("expected fallback to /api/myorg/config, got %v", err)
	}
	if info.BuildType != "opensource" || info.Version != "v0.50.0" {
		t.Fatalf("unexpected config %+v", info)
	}
	if len(rec.find("GET", "/config")) != 1 {
		t.Fatal("expected /config to be tried first")
	}
}

func TestAlertRowTemplateType(t *testing.T) {
	for in, want := range map[string]string{"json": "Json", "Json": "Json", "String": "String", "": "String"} {
		alert := baseAlert()
		alert.Spec.RowTemplate = "{level}"
		alert.Spec.RowTemplateType = in
		if got := buildPayload(t, alert)["row_template_type"]; got != want {
			t.Errorf("rowTemplateType %q sent as %v, want %q", in, got, want)
		}
	}
}

func TestAlertFrequencyType(t *testing.T) {
	cases := []struct {
		freqType, cron string
		freq           int64
		wantType       string
		wantFreq       float64
	}{
		{"minutes", "", 5, "minutes", 5},
		{"hours", "", 2, "minutes", 120},
		{"days", "", 1, "minutes", 1440},
		{"cron", "0 */5 * * * *", 1, "cron", 1},
	}
	for _, tc := range cases {
		alert := baseAlert()
		alert.Spec.TriggerCondition.FrequencyType = tc.freqType
		alert.Spec.TriggerCondition.Frequency = tc.freq
		alert.Spec.TriggerCondition.Cron = tc.cron
		trigger := buildPayload(t, alert)["trigger_condition"].(map[string]interface{})
		if trigger["frequency_type"] != tc.wantType || trigger["frequency"] != tc.wantFreq {
			t.Errorf("%s/%d sent as %v/%v, want %s/%v", tc.freqType, tc.freq,
				trigger["frequency_type"], trigger["frequency"], tc.wantType, tc.wantFreq)
		}
		if trigger["cron"] != tc.cron {
			t.Errorf("cron sent as %v, want %q", trigger["cron"], tc.cron)
		}
	}
}

func TestAlertConditionsPassThrough(t *testing.T) {
	v1 := `{"and":[{"column":"level","operator":"=","value":"error","ignore_case":false}]}`
	v2 := `{"version":2,"conditions":{"filterType":"group","logicalOperator":"AND","conditions":[]}}`
	for _, raw := range []string{v1, v2} {
		alert := baseAlert()
		alert.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom", Conditions: &runtime.RawExtension{Raw: []byte(raw)}}
		got, _ := json.Marshal(buildPayload(t, alert)["query_condition"].(map[string]interface{})["conditions"])
		var want interface{}
		_ = json.Unmarshal([]byte(raw), &want)
		wantJSON, _ := json.Marshal(want)
		if string(got) != string(wantJSON) {
			t.Errorf("conditions changed in transit:\n got %s\nwant %s", got, wantJSON)
		}
	}
	for _, raw := range []string{`{}`, `null`} {
		alert := baseAlert()
		alert.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom", Conditions: &runtime.RawExtension{Raw: []byte(raw)}}
		if _, ok := buildPayload(t, alert)["query_condition"].(map[string]interface{})["conditions"]; ok {
			t.Errorf("conditions %s must be omitted", raw)
		}
	}
}

func TestPromQLAlertSendsPromQLCondition(t *testing.T) {
	alert := baseAlert()
	alert.Spec.StreamType = "metrics"
	alert.Spec.QueryCondition = o2operator.QueryCondition{
		Type:            "promql",
		PromQL:          "up",
		PromQLCondition: &runtime.RawExtension{Raw: []byte(`{"column":"value","operator":"<","value":1,"ignoreCase":false}`)},
	}
	alert.Spec.TriggerCondition.Threshold = 0
	p := buildPayload(t, alert)
	cond := p["query_condition"].(map[string]interface{})["promql_condition"].(map[string]interface{})
	if cond["operator"] != "<" || cond["value"] != float64(1) || cond["ignore_case"] != false {
		t.Fatalf("promql_condition not sent from spec: %v", cond)
	}
	if trig := p["trigger_condition"].(map[string]interface{}); trig["threshold"] != float64(1) {
		t.Fatalf("trigger threshold must default to the series-count gate 1, got %v", trig["threshold"])
	}

	legacy := baseAlert()
	legacy.Spec.StreamType = "metrics"
	legacy.Spec.QueryCondition = o2operator.QueryCondition{Type: "promql", PromQL: "cpu"}
	legacy.Spec.TriggerCondition.Operator = ">"
	legacy.Spec.TriggerCondition.Threshold = 80
	p = buildPayload(t, legacy)
	cond = p["query_condition"].(map[string]interface{})["promql_condition"].(map[string]interface{})
	trig := p["trigger_condition"].(map[string]interface{})
	if cond["operator"] != ">" || cond["value"] != float64(80) {
		t.Fatalf("legacy threshold must become the value comparison, got %v", cond)
	}
	if trig["threshold"] != float64(1) || trig["operator"] != ">=" {
		t.Fatalf("legacy trigger must be >= 1, got %v %v", trig["operator"], trig["threshold"])
	}
}

func TestCustomAlertVRLIsBase64(t *testing.T) {
	alert := baseAlert()
	alert.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom", VRLFunction: ".x = 1"}
	vrl := buildPayload(t, alert)["query_condition"].(map[string]interface{})["vrl_function"]
	if vrl != "LnggPSAx" {
		t.Fatalf("vrl_function = %v, want base64 LnggPSAx", vrl)
	}
}

func TestUpdateAlertKeepsUnmanagedServerFields(t *testing.T) {
	stored := `{"id":"A1","name":"a1","owner":"x@y","last_triggered_at":1,
		"runbook_url":"https://runbook","recovery_destinations":["r1"],"notify_on_recovery":true,"priority":2,
		"description":"old","stream_name":"app","stream_type":"logs","is_real_time":false,
		"query_condition":{"type":"sql","sql":"old","aggregation":null},
		"trigger_condition":{"frequency":1,"warning_threshold":2,"notify_on_warning":true}}`
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts/A1": reply(http.StatusOK, stored),
		"PUT /api/v2/default/alerts/A1": reply(http.StatusOK, `{}`),
	})
	if err := c.UpdateAlert(context.Background(), "default", "A1", baseAlert()); err != nil {
		t.Fatalf("UpdateAlert: %v", err)
	}
	puts := rec.find("PUT", "/api/v2/default/alerts/A1")
	if len(puts) != 1 || puts[0].Query != "folder=default" {
		t.Fatalf("expected one PUT with ?folder=default, got %+v", puts)
	}
	body := decodeBody(t, puts[0].Body)
	for k, want := range map[string]interface{}{"runbook_url": "https://runbook", "notify_on_recovery": true, "priority": float64(2)} {
		if body[k] != want {
			t.Errorf("%s = %v, want the server's %v", k, body[k], want)
		}
	}
	if _, ok := body["description"]; ok {
		t.Error("a description the spec dropped must be cleared, not kept")
	}
	for _, k := range []string{"id", "owner", "last_triggered_at"} {
		if _, ok := body[k]; ok {
			t.Errorf("read-only field %s must not be sent", k)
		}
	}
	qc := body["query_condition"].(map[string]interface{})
	if qc["sql"] != "select count(*) from app" {
		t.Errorf("CRD-owned sql not overlaid: %v", qc["sql"])
	}
	tc := body["trigger_condition"].(map[string]interface{})
	if tc["warning_threshold"] != float64(2) || tc["threshold"] != float64(3) || tc["frequency"] != float64(5) {
		t.Errorf("trigger merge wrong: %v", tc)
	}
}

func TestUpdateAlertNotFound(t *testing.T) {
	_, c := newRecorder(t, nil)
	err := c.UpdateAlert(context.Background(), "default", "gone", baseAlert())
	if !IsNotFoundError(err) {
		t.Fatalf("expected a 404 error so the controller recreates, got %v", err)
	}
}

func TestFindAlertFolderScansFolders(t *testing.T) {
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("folder") {
			case "f2":
				fmt.Fprint(w, `{"list":[{"alert_id":"A1","name":"a1"}]}`)
			default:
				fmt.Fprint(w, `{"list":[{"alert_id":"B","name":"a1","folder_id":"other"}]}`)
			}
		},
		"GET /api/v2/default/folders/alerts": reply(http.StatusOK, `{"list":[{"folderId":"default"},{"folderId":"f2"}]}`),
	})
	got, err := c.FindAlertFolder(context.Background(), "default", "A1", "default")
	if err != nil || got != "f2" {
		t.Fatalf("FindAlertFolder = %q, %v; want f2", got, err)
	}
	same, err := c.FindAlertByNameInFolder("default", "f2", "a1")
	if err != nil || same == nil || same.AlertID != "A1" {
		t.Fatalf("FindAlertByNameInFolder must match only inside the folder, got %+v %v", same, err)
	}
}

func TestListAlertFoldersUsesFoldersAPI(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/folders/alerts": reply(http.StatusOK, `{"list":[{"folderId":"f1","name":"team"}]}`),
	})
	folders, err := c.ListAlertFolders("default")
	if err != nil || len(folders) != 1 || folders[0].FolderID != "f1" {
		t.Fatalf("ListAlertFolders = %+v, %v", folders, err)
	}
	if len(rec.find("GET", "/api/v2/default/folders/alerts")) != 1 {
		t.Fatal("expected GET /api/v2/default/folders/alerts")
	}
}

func snsDestination() *o2operator.OpenObserveDestination {
	return &o2operator.OpenObserveDestination{Spec: o2operator.OpenObserveDestinationSpec{
		Name: "sns1", Type: "sns", Template: "t1",
		SNSTopicArn: "arn:aws:sns:us-east-1:123:topic", AWSRegion: "us-east-1",
	}}
}

func TestSNSDestinationCreateAndUpdate(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"POST /api/default/alerts/destinations":     reply(http.StatusOK, `{}`),
		"GET /api/default/alerts/destinations/sns1": reply(http.StatusOK, `{"name":"sns1","type":"sns"}`),
		"PUT /api/default/alerts/destinations/sns1": reply(http.StatusOK, `{}`),
	})
	ctx := context.Background()
	if err := c.CreateDestination(ctx, "default", snsDestination()); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateDestination(ctx, "default", "sns1", snsDestination()); err != nil {
		t.Fatal(err)
	}
	for _, req := range append(rec.find("POST", "/api/default/alerts/destinations"), rec.find("PUT", "/api/default/alerts/destinations/sns1")...) {
		body := decodeBody(t, req.Body)
		if body["type"] != "sns" || body["sns_topic_arn"] != "arn:aws:sns:us-east-1:123:topic" ||
			body["aws_region"] != "us-east-1" || body["template"] != "t1" {
			t.Errorf("%s body missing SNS fields: %v", req.Method, body)
		}
	}
}

func TestUpdateDestinationKeepsServerFields(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/hook": reply(http.StatusOK,
			`{"name":"hook","type":"http","output_format":"nested","destination_type_name":"slack","metadata":{"channel":"ops"}}`),
		"PUT /api/default/alerts/destinations/hook": reply(http.StatusOK, `{}`),
	})
	dest := &o2operator.OpenObserveDestination{Spec: o2operator.OpenObserveDestinationSpec{
		Name: "hook", Type: "http", URL: "https://hooks.example.com", Template: "t1",
	}}
	if err := c.UpdateDestination(context.Background(), "default", "hook", dest); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, rec.find("PUT", "/api/default/alerts/destinations/hook")[0].Body)
	if body["output_format"] != "nested" || body["destination_type_name"] != "slack" {
		t.Fatalf("server output_format/destination_type_name not re-sent: %v", body)
	}
	if md, _ := body["metadata"].(map[string]interface{}); md["channel"] != "ops" {
		t.Fatalf("server metadata not re-sent: %v", body["metadata"])
	}
}

func TestListPipelineDestinationsObjectOutputFormat(t *testing.T) {
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations": reply(http.StatusOK,
			`[{"name":"es","output_format":{"esbulk":{"index":"logs"}}},{"name":"plain","output_format":"json"}]`),
	})
	dests, err := c.ListPipelineDestinations(context.Background(), "default")
	if err != nil || len(dests) != 2 {
		t.Fatalf("ListPipelineDestinations = %+v, %v", dests, err)
	}
	if !strings.Contains(string(dests[0].OutputFormat), "esbulk") || string(dests[1].OutputFormat) != `"json"` {
		t.Fatalf("output formats not kept raw: %s %s", dests[0].OutputFormat, dests[1].OutputFormat)
	}
}

func TestDashboardGetDecodesEnvelope(t *testing.T) {
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/dashboards/D1": reply(http.StatusOK,
			`{"v8":{"dashboardId":"D1","title":"T","description":"d"},"version":8,"hash":"h1","updatedAt":1}`),
	})
	d, err := c.GetDashboard(context.Background(), "default", "D1")
	if err != nil || d == nil {
		t.Fatalf("GetDashboard: %v %v", d, err)
	}
	if d.DashboardID != "D1" || d.Title != "T" || d.Hash != "h1" {
		t.Fatalf("envelope not decoded: %+v", d)
	}
}

func TestCreateDashboardReadsIDFromResponse(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"POST /api/default/dashboards": reply(http.StatusOK, `{"v8":{"dashboardId":"NEW","title":"T"},"version":8,"hash":"h"}`),
	})
	dash := &o2operator.OpenObserveDashboard{Spec: o2operator.OpenObserveDashboardSpec{
		Title: "T", Dashboard: runtime.RawExtension{Raw: []byte(`{"version":8,"tabs":[]}`)},
	}}
	resp, err := c.CreateDashboard(context.Background(), "default", "default", dash)
	if err != nil || resp.DashboardID != "NEW" || resp.Hash != "h" {
		t.Fatalf("CreateDashboard = %+v, %v", resp, err)
	}
	if n := len(rec.find("GET", "/api/default/dashboards")); n != 0 {
		t.Fatalf("the ID must come from the create response, not a title lookup (%d list calls)", n)
	}
}

func TestMoveDashboard(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"PUT /api/default/folders/dashboards/D1": reply(http.StatusOK, `{}`),
	})
	if err := c.MoveDashboard(context.Background(), "default", "D1", "default", "f2"); err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, rec.find("PUT", "/api/default/folders/dashboards/D1")[0].Body)
	if body["from"] != "default" || body["to"] != "f2" {
		t.Fatalf("move body = %v", body)
	}
}

func TestResolveOrgIdentifier(t *testing.T) {
	var orgs []string
	for i := 0; i < 120; i++ {
		orgs = append(orgs, fmt.Sprintf(`{"identifier":"id%d","name":"org%d"}`, i, i))
	}
	orgs = append(orgs, `{"identifier":"dupA","name":"shared"}`, `{"identifier":"dupB","name":"shared"}`,
		`{"identifier":"org5","name":"other"}`)
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/organizations": reply(http.StatusOK, `{"data":[`+strings.Join(orgs, ",")+`]}`),
	})
	ctx := context.Background()
	if got, err := c.ResolveOrgIdentifier(ctx, "org110"); err != nil || got != "id110" {
		t.Fatalf("org past the first 100: %q %v", got, err)
	}
	if got, err := c.ResolveOrgIdentifier(ctx, "org5"); err != nil || got != "id5" {
		t.Fatalf("a unique name match must win over an identifier match, as before: %q %v", got, err)
	}
	if got, err := c.ResolveOrgIdentifier(ctx, "id7"); err != nil || got != "id7" {
		t.Fatalf("an identifier must resolve when no name matches: %q %v", got, err)
	}
	if _, err := c.ResolveOrgIdentifier(ctx, "shared"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected an ambiguity error, got %v", err)
	}
	if q := rec.find("GET", "/api/organizations")[0].Query; !strings.Contains(q, "page_size=") {
		t.Fatalf("org list must pass page_size, query %q", q)
	}
}

func TestScheduledPipelineLegacyFrequency(t *testing.T) {
	pipeline := &o2operator.OpenObservePipeline{Spec: o2operator.OpenObservePipelineSpec{
		Name: "p1",
		Source: o2operator.PipelineSource{
			StreamType: "logs", SourceType: "scheduled",
			QueryCondition:   &o2operator.QueryCondition{Type: "sql", SQL: "select * from app"},
			TriggerCondition: &o2operator.TriggerCondition{Frequency: 2, FrequencyType: "hours", Period: 2},
		},
	}}
	c := NewClient("http://unused", "u", "p", "", true)
	payload := c.buildPipelinePayload("default", pipeline)
	tc := payload.Source.TriggerCondition
	if tc["frequency_type"] != "minutes" || tc["frequency"] != int64(120) {
		t.Fatalf("hours not converted to minutes: %v", tc)
	}
}

func TestUpdateAlertGroupBy(t *testing.T) {
	cases := []struct {
		name, stored string
		alert        func() *o2operator.OpenObserveAlert
		wantGroupBy  string
	}{
		{
			name:   "custom alert: an empty spec groupBy clears the stored one",
			stored: `{"query_condition":{"type":"custom","aggregation":{"group_by":["host"],"function":"count"}}}`,
			alert: func() *o2operator.OpenObserveAlert {
				a := baseAlert()
				a.Spec.QueryCondition = o2operator.QueryCondition{Type: "custom",
					Aggregation: &o2operator.Aggregation{Function: "count"}}
				return a
			},
			wantGroupBy: "<nil>",
		},
		{
			name:        "sql alert: the server-derived aggregation is kept",
			stored:      `{"query_condition":{"type":"sql","aggregation":{"group_by":["host"],"function":"count"}}}`,
			alert:       baseAlert,
			wantGroupBy: "[host]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, c := newRecorder(t, map[string]http.HandlerFunc{
				"GET /api/v2/default/alerts/A1": reply(http.StatusOK, tc.stored),
				"PUT /api/v2/default/alerts/A1": reply(http.StatusOK, `{}`),
			})
			if err := c.UpdateAlert(context.Background(), "default", "A1", tc.alert()); err != nil {
				t.Fatal(err)
			}
			qc := decodeBody(t, rec.find("PUT", "/api/v2/default/alerts/A1")[0].Body)["query_condition"].(map[string]interface{})
			agg, _ := qc["aggregation"].(map[string]interface{})
			if got := fmt.Sprint(agg["group_by"]); got != tc.wantGroupBy {
				t.Fatalf("group_by = %s, want %s", got, tc.wantGroupBy)
			}
		})
	}
}

func TestPromQLExplicitThresholdKept(t *testing.T) {
	alert := baseAlert()
	alert.Spec.QueryCondition = o2operator.QueryCondition{
		Type: "promql", PromQL: "up",
		PromQLCondition: &runtime.RawExtension{Raw: []byte(`{"column":"value","operator":"<","value":1}`)},
	}
	alert.Spec.TriggerCondition.Operator = "="
	alert.Spec.TriggerCondition.Threshold = 0
	_, op, threshold, err := AlertPromQLCondition(alert)
	if err != nil || op != "=" || threshold != 0 {
		t.Fatalf("an absent-series alert (= 0) must be sent as written, got %s %d %v", op, threshold, err)
	}
	alert.Spec.TriggerCondition.Operator = ">="
	if _, op, threshold, _ = AlertPromQLCondition(alert); op != ">=" || threshold != 1 {
		t.Fatalf("the always-true >= 0 must become >= 1, got %s %d", op, threshold)
	}
}

func TestRateLimitRetryStopsAtDeadline(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":"rate_limit_exceeded"}`)
		},
	})
	c.sleep = sleepCtx
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := c.ListFunctions(ctx, "default")
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected the 429 back, got %v", err)
	}
	if time.Since(start) > time.Second || rec.count() != 1 {
		t.Fatalf("a wait past the deadline must not be slept: %v, %d requests", time.Since(start), rec.count())
	}
}

func TestWithContextBoundsContextFreeMethods(t *testing.T) {
	rec, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/v2/default/alerts": reply(http.StatusTooManyRequests, `{"error":"rate_limit_exceeded"}`),
	})
	c.sleep = sleepCtx
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.WithContext(ctx).ListAlerts("default"); err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > time.Second || rec.count() != 1 {
		t.Fatalf("ListAlerts ignored the bound context: %v, %d requests", time.Since(start), rec.count())
	}
}

func TestResponseBodyIsBounded(t *testing.T) {
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": func(w http.ResponseWriter, r *http.Request) {
			// Streams a JSON list far past the client's limit.
			fmt.Fprint(w, `{"list":[`)
			for i := 0; i < 10000; i++ {
				fmt.Fprint(w, `{"name":"fn","function":".x = 1"},`)
			}
			fmt.Fprint(w, `{"name":"last"}]}`)
		},
		"GET /api/default/alerts/templates": reply(http.StatusOK, `[]`),
	})
	c.MaxResponseBytes = 1024
	_, err := c.ListFunctions(context.Background(), "default")
	if !errors.Is(err, ErrResponseTooLarge) && (err == nil || !strings.Contains(err.Error(), ErrResponseTooLarge.Error())) {
		t.Fatalf("expected ErrResponseTooLarge, got %v", err)
	}
	if _, err := c.ListAlertTemplates(context.Background(), "default"); err != nil {
		t.Fatalf("a body under the limit must read normally: %v", err)
	}
}

func TestLimitedBodyExactLimit(t *testing.T) {
	c := &Client{MaxResponseBytes: 4}
	if b, err := io.ReadAll(c.limitBody(io.NopCloser(strings.NewReader("abcd")))); err != nil || string(b) != "abcd" {
		t.Fatalf("a body of exactly the limit must read: %q %v", b, err)
	}
	if _, err := io.ReadAll(c.limitBody(io.NopCloser(strings.NewReader("abcde")))); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("one byte over must fail, got %v", err)
	}
}

func TestTransportsKeyedByCA(t *testing.T) {
	plain, err := getSharedTransport(true, nil)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := getSharedTransport(true, nil)
	if plain != again {
		t.Fatal("clients without a CA bundle must share one transport")
	}
	if _, err := getSharedTransport(true, []byte("not a certificate")); err == nil {
		t.Fatal("a CA bundle with no PEM certificate must be rejected")
	}
	insecure, _ := getSharedTransport(false, nil)
	if insecure == plain || !insecure.TLSClientConfig.InsecureSkipVerify || plain.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("tlsVerify settings must not share a transport")
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	var hits, authHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			authHits.Add(1)
		}
		fmt.Fprint(w, `{"list":[]}`)
	}))
	t.Cleanup(target.Close)
	_, c := newRecorder(t, map[string]http.HandlerFunc{
		"GET /api/default/functions": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/api/default/functions", http.StatusFound)
		},
	})
	_, err := c.ListFunctions(context.Background(), "default")
	if !errors.Is(err, ErrRedirect) || !strings.Contains(err.Error(), target.URL) {
		t.Fatalf("expected a redirect error naming %s, got %v", target.URL, err)
	}
	if hits.Load() != 0 || authHits.Load() != 0 {
		t.Fatalf("the redirect target was contacted (%d requests, %d with credentials)", hits.Load(), authHits.Load())
	}
}
