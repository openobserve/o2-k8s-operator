package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// queryServer answers result_schema and parse_tree with status and body, and records what each check sent.
type queryServer struct {
	mu     sync.Mutex
	calls  []string
	bodies []map[string]interface{}
	url    string
}

func newQueryServer(t *testing.T, status int, body string) *queryServer {
	t.Helper()
	qs := &queryServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/organizations":
			fmt.Fprint(w, `{"data":[{"identifier":"default","name":"default"}]}`)
			return
		case "/api/default/streams":
			fmt.Fprint(w, `{"list":[{"name":"app","stream_type":"logs"}],"total":1}`)
			return
		case "/api/default/alerts/destinations":
			fmt.Fprint(w, `[{"name":"d1","type":"http"}]`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(raw, &parsed)
		qs.mu.Lock()
		qs.calls = append(qs.calls, r.Method+" "+r.URL.RequestURI())
		qs.bodies = append(qs.bodies, parsed)
		qs.mu.Unlock()
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	qs.url = srv.URL
	return qs
}

func (qs *queryServer) client() *openobserve.Client {
	return openobserve.NewClient(qs.url, "user@example.com", "pass", "", true)
}

func sqlAlert(sql string) *v1.OpenObserveAlert {
	a := newCustomAlert("")
	a.Spec.QueryCondition = v1.QueryCondition{Type: "sql", SQL: sql}
	return a
}

func TestQueryCheckRefusesOnlyTheServersBadRequest(t *testing.T) {
	cases := []struct {
		name, body string
		promql     bool
		want       string
	}{
		{"sql", `{"code":400,"message":"Schema error: No field named nope"}`, false, "spec.q: Schema error: No field named nope"},
		{"sql error code", `{"code":400,"message":"ErrorCode# {\"code\":20003,\"message\":\"Search field not found: nope\",\"inner\":\"nope\"}"}`, false, "spec.q: Search field not found: nope"},
		{"stream not found only in the text", `{"code":400,"message":"sql parser error: Expected end of statement, found: 'stream not found'"}`, false,
			"spec.q: sql parser error: Expected end of statement, found: 'stream not found'"},
		{"promql", `{"status":"error","errorType":"bad_data","error":"unexpected <EOF>"}`, true, "spec.q: unexpected <EOF>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qs := newQueryServer(t, http.StatusBadRequest, tc.body)
			errs, warnings := checkQueries(context.Background(), qs.client(), "default", []serverQuery{{path: "spec.q", promql: tc.promql, text: "x", streamType: "logs"}}, nil)
			if len(errs) != 1 || errs[0] != tc.want || len(warnings) != 0 {
				t.Fatalf("errors %q warnings %q, want %q", errs, warnings, tc.want)
			}
		})
	}
}

func TestQueryCheckAllowsWithAWarningWithoutAVerdict(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			qs := newQueryServer(t, status, `{"code":0,"message":"no"}`)
			errs, warnings := checkQueries(context.Background(), qs.client(), "default", []serverQuery{{path: "spec.q", text: "select 1", streamType: "logs"}}, nil)
			if len(errs) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], fmt.Sprintf("status %d", status)) {
				t.Fatalf("status %d: errors %q warnings %q", status, errs, warnings)
			}
		})
	}
	t.Run("outage", func(t *testing.T) {
		qs := newQueryServer(t, http.StatusOK, `{}`)
		c := qs.client()
		c.BaseURL = "http://127.0.0.1:1"
		c.MaxRetries = -1
		errs, warnings := checkQueries(context.Background(), c, "default", []serverQuery{{path: "spec.q", promql: true, text: "up"}}, nil)
		if len(errs) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "could not be reached") {
			t.Fatalf("errors %q warnings %q", errs, warnings)
		}
	})
	t.Run("stream without schema", func(t *testing.T) {
		qs := newQueryServer(t, http.StatusBadRequest, `{"code":400,"message":"ErrorCode# {\"code\":20002,\"message\":\"Search stream not found: fresh\",\"inner\":\"fresh\"}"}`)
		errs, warnings := checkQueries(context.Background(), qs.client(), "default", []serverQuery{{path: "spec.q", text: "select * from fresh", streamType: "logs", stream: "fresh"}}, nil)
		if len(errs) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "no schema") {
			t.Fatalf("errors %q warnings %q", errs, warnings)
		}
	})
}

func TestQueryCheckRefusesAStreamOtherThanTheSpecs(t *testing.T) {
	qs := newQueryServer(t, http.StatusBadRequest, `{"code":400,"message":"ErrorCode# {\"code\":20002,\"message\":\"Search stream not found: typo\",\"inner\":\"typo\"}"}`)
	errs, _ := checkQueries(context.Background(), qs.client(), "default", []serverQuery{{path: "spec.q", text: "select * from typo", streamType: "logs", stream: "app"}}, nil)
	if len(errs) != 1 || errs[0] != "spec.q: Search stream not found: typo" {
		t.Fatalf("SQL naming a stream the spec does not is a mistake, not a stream waiting for its schema: %q", errs)
	}
}

func TestAlertWebhookRefusesABlankQuery(t *testing.T) {
	qs := newQueryServer(t, http.StatusOK, `{}`)
	a := newCustomAlert("")
	a.Spec.StreamType = "metrics"
	a.Spec.QueryCondition = v1.QueryCondition{Type: "promql", PromQL: "  "}
	var warnings []string
	errs := (&AlertValidator{}).performComprehensiveValidation(context.Background(), a, nil, qs.client(), "default", &warnings)
	if !strings.Contains(strings.Join(errs, "\n"), "'promql' field cannot be empty") {
		t.Fatalf("a whitespace-only PromQL must be refused, got %q", errs)
	}
}

func TestQueryCheckSendsParseOnlyRequests(t *testing.T) {
	qs := newQueryServer(t, http.StatusOK, `{}`)
	_, _ = checkQueries(context.Background(), qs.client(), "default", []serverQuery{
		{path: "spec.a", text: "select * from app", streamType: "logs"},
		{path: "spec.b", promql: true, text: "rate(up[5m])"},
	}, nil)
	if len(qs.calls) != 2 || qs.calls[0] != "POST /api/default/result_schema?type=logs" || qs.calls[1] != "POST /api/default/prometheus/api/v1/parse_tree" {
		t.Fatalf("calls = %q; only the parse-only endpoints may be called, never _search", qs.calls)
	}
	q, _ := qs.bodies[0]["query"].(map[string]interface{})
	start, _ := q["start_time"].(float64)
	end, _ := q["end_time"].(float64)
	if q["sql"] != "select * from app" || end <= start || end-start > 3600e6 {
		t.Fatalf("result_schema body = %v; it needs the SQL and a short time range in microseconds", qs.bodies[0])
	}
	if qs.bodies[1]["query"] != "rate(up[5m])" {
		t.Fatalf("parse_tree body = %v", qs.bodies[1])
	}
}

func TestQueryCheckOffAndUnchangedQueriesSendNothing(t *testing.T) {
	qs := newQueryServer(t, http.StatusBadRequest, `{"code":400,"message":"bad"}`)
	q := []serverQuery{{path: "spec.q", text: "select", streamType: "logs"}}
	if errs, _ := checkQueries(context.Background(), qs.client(), "default", q, q); len(errs) != 0 {
		t.Fatalf("an update that keeps the query must not check it again, got %q", errs)
	}
	t.Setenv(EnvValidateQueries, "false")
	if errs, warnings := checkQueries(context.Background(), qs.client(), "default", q, nil); len(errs)+len(warnings) != 0 {
		t.Fatalf("VALIDATE_QUERIES=false must turn the checks off, got %q %q", errs, warnings)
	}
	if len(qs.calls) != 0 {
		t.Fatalf("calls = %q", qs.calls)
	}
}

func TestAlertWebhookQuotesTheServersSQLRefusal(t *testing.T) {
	qs := newQueryServer(t, http.StatusBadRequest, `{"code":400,"message":"Schema error: No field named nope"}`)
	var warnings []string
	errs := (&AlertValidator{}).performComprehensiveValidation(context.Background(), sqlAlert("select nope from app"), nil, qs.client(), "default", &warnings)
	if strings.Join(errs, "\n") != "spec.queryCondition.sql: Schema error: No field named nope" {
		t.Fatalf("errors = %q", errs)
	}
	ok := newQueryServer(t, http.StatusServiceUnavailable, `{}`)
	warnings = nil
	if errs := (&AlertValidator{}).performComprehensiveValidation(context.Background(), sqlAlert("select * from app"), nil, ok.client(), "default", &warnings); len(errs) != 0 || len(warnings) != 1 {
		t.Fatalf("an unavailable server must let the alert through with a warning: errors %q warnings %q", errs, warnings)
	}
}

func TestSLOWebhookChecksDualQuerySQLAndPromQL(t *testing.T) {
	qs := newQueryServer(t, http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"parse error"}`)
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	config := newTestConfig(qs.url, "")
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: config.Spec.CredentialsSecretRef.Name, Namespace: config.Namespace},
		Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	v := &SLOValidator{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(config, secret).Build()}
	slo := &v1.OpenObserveSLO{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: config.Namespace}, Spec: v1.OpenObserveSLOSpec{
		SLI: v1.SLOIndicator{Count: &v1.SLOCountIndicator{PromQL: &v1.SLOPromQLQuery{Good: "sum(", Total: "sum(rate(x[5m]))"}}}}}
	errs, _ := v.queryIssues(context.Background(), slo, nil, config)
	if len(errs) != 2 || errs[0] != "spec.sli.count.promql.good: parse error" || !strings.HasPrefix(errs[1], "spec.sli.count.promql.total: ") {
		t.Fatalf("errors = %q", errs)
	}
	dual := &v1.OpenObserveSLO{Spec: v1.OpenObserveSLOSpec{SLI: v1.SLOIndicator{Count: &v1.SLOCountIndicator{DualQuery: &v1.SLODualQuery{
		Good: v1.SLOCountQuery{Stream: "app", StreamType: "logs", SQL: "select 1"}, Total: v1.SLOCountQuery{Stream: "app", StreamType: "traces", SQL: "select 2"}}}}}}
	got := sloQueries(dual)
	if len(got) != 2 || got[0].path != "spec.sli.count.dualQuery.good.sql" || got[1].streamType != "traces" || got[0].promql {
		t.Fatalf("dual-query checks = %+v", got)
	}
}

func TestQueryCheckSharesOneBudgetAndStopsAfterNoAnswer(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	budget := queryValidationBudget
	queryValidationBudget = 300 * time.Millisecond
	t.Cleanup(func() { queryValidationBudget = budget })
	c := openobserve.NewClient(srv.URL, "u", "p", "", true)
	c.MaxRetries = -1
	start := time.Now()
	errs, warnings := checkQueries(context.Background(), c, "default", []serverQuery{
		{path: "spec.a", promql: true, text: "up"}, {path: "spec.b", promql: true, text: "down"},
	}, nil)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("query validation took %v; it must end within its budget", took)
	}
	if len(errs) != 0 || len(warnings) != 2 || !strings.Contains(warnings[1], "did not answer an earlier check") {
		t.Fatalf("errors %q warnings %q", errs, warnings)
	}
	mu.Lock()
	sent := calls
	mu.Unlock()
	if sent != 1 {
		t.Fatalf("%d checks sent; after one the server did not answer, the rest must not be", sent)
	}
}

func TestQueryBaselineIsDroppedWhenTheTargetMoves(t *testing.T) {
	q := []serverQuery{{path: "spec.q", text: "select"}}
	ref := v1.ConfigReference{Name: "o2"}
	if got := queryBaseline(q, ref, ref, "default", "default"); len(got) != 1 {
		t.Fatal("the same Config and organization keep the baseline")
	}
	if got := queryBaseline(q, ref, v1.ConfigReference{Name: "other"}, "default", "default"); got != nil {
		t.Fatal("another Config must check the query again")
	}
	if got := queryBaseline(q, ref, ref, "default", "team"); got != nil {
		t.Fatal("another organization must check the query again")
	}
}

func TestQueryCheckAcceptsTheFlatNoSchemaReply(t *testing.T) {
	qs := newQueryServer(t, http.StatusBadRequest, `{"code":20002,"message":"Search stream not found: Fresh","error_detail":""}`)
	errs, warnings := checkQueries(context.Background(), qs.client(), "default", []serverQuery{{path: "spec.q", text: "select * from fresh", streamType: "logs", stream: "fresh"}}, nil)
	if len(errs) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "no schema") {
		t.Fatalf("the flat reply for the spec's own stream must warn, not refuse: errors %q warnings %q", errs, warnings)
	}
}
