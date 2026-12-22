package e2e

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeServer is the part of OpenObserve that remote.sh reaches before it needs a cluster: probes, listings, ingest and
// stream deletes. Synthetics and status pages are off, and it is an open source build.
type fakeServer struct {
	mu      sync.Mutex
	streams map[string][]string
	deletes []string
	// refuseDeletes answers every stream delete with 403, as for an account that may not delete streams.
	refuseDeletes bool
}

func newFakeServer() *fakeServer {
	return &fakeServer{
		streams: map[string][]string{"logs": {"theirs", "o2e2e_20200101000000_aaaa_old"}, "metrics": {}, "traces": {}, "metadata": {}, "file_list": {}},
	}
}

func (f *fakeServer) addStream(t, name string) {
	if !slices.Contains(f.streams[t], name) {
		f.streams[t] = append(f.streams[t], name)
	}
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	reply := func(body string) { _, _ = io.WriteString(w, body) }
	switch {
	case r.Method == http.MethodGet && p == "/config":
		reply(`{"build_type":"opensource"}`)
	case r.Method == http.MethodGet && (p == "/api/default/status_pages" || strings.HasPrefix(p, "/api/default/synthetics")):
		http.Error(w, "404 page not found", http.StatusNotFound)
	case r.Method == http.MethodGet && p == "/api/default/slos/o2e2e-preflight-missing":
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	case r.Method == http.MethodGet && (p == "/api/default/anomaly_detection" || p == "/api/v2/default/downtimes" || p == "/api/default/re_patterns" ||
		p == "/api/default/oncall/teams" || strings.HasPrefix(p, "/api/v2/default/incidents/")):
		http.Error(w, `{"code":403,"message":"Not Supported"}`, http.StatusForbidden)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v2/default/folders/"):
		reply(`{"list":[{"folderId":"default","name":"default"}]}`)
	case r.Method == http.MethodGet && p == "/api/default/dashboards":
		reply(`{"dashboards":[]}`)
	case r.Method == http.MethodGet && (p == "/api/v2/default/alerts" || p == "/api/default/functions" || p == "/api/default/pipelines" || p == "/api/default/slos"):
		reply(`{"list":[]}`)
	case r.Method == http.MethodGet && (p == "/api/default/alerts/templates" || p == "/api/default/alerts/destinations"):
		reply(`[]`)
	case r.Method == http.MethodGet && p == "/api/default/savedviews":
		reply(`{"views":[]}`)
	case r.Method == http.MethodGet && p == "/api/default/streams":
		var list []map[string]string
		for _, n := range f.streams[r.URL.Query().Get("type")] {
			list = append(list, map[string]string{"name": n})
		}
		raw, _ := json.Marshal(map[string]interface{}{"list": append([]map[string]string{}, list...)})
		_, _ = w.Write(raw)
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/_json") && p != "/api/default/ingest/metrics/_json":
		name := strings.TrimSuffix(strings.TrimPrefix(p, "/api/default/"), "/_json")
		f.addStream("logs", name)
		reply(`{"code":200}`)
	case r.Method == http.MethodPost && p == "/api/default/ingest/metrics/_json":
		var rows []map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&rows)
		for _, row := range rows {
			f.addStream("metrics", fmt.Sprint(row["__name__"]))
		}
		reply(`{"code":200}`)
	case r.Method == http.MethodPost && p == "/api/default/v1/traces":
		f.addStream("traces", r.Header.Get("stream-name"))
		reply(`{"code":200}`)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/default/streams/") && f.refuseDeletes:
		http.Error(w, `{"code":403,"message":"forbidden"}`, http.StatusForbidden)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/default/streams/"):
		t, name := r.URL.Query().Get("type"), strings.TrimPrefix(p, "/api/default/streams/")
		// A pipeline of the run wrote to an output stream the run never recorded, while the run went on.
		if strings.HasSuffix(name, "_pipein") {
			f.addStream("logs", strings.TrimSuffix(name, "_pipein")+"_pipeout")
		}
		f.deletes = append(f.deletes, t+"/"+name)
		// A metrics stream stays listed after its delete, as OpenObserve deletes streams asynchronously.
		if t != "metrics" {
			f.streams[t] = slices.DeleteFunc(f.streams[t], func(s string) bool { return s == name })
		}
		reply(`{"code":200}`)
	default:
		http.Error(w, `{"code":404,"message":"no such route in the fake"}`, http.StatusNotFound)
	}
}

// runRemoteScript runs remote.sh against fake until it needs a cluster (no chart is given, so it stops there) and returns
// its output; curl must reach the fake directly, whatever proxy the caller's environment names.
func runRemoteScript(t *testing.T, fake *fakeServer) string {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "curl", "perl", "od"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "remote.sh")
	cmd.Env = append(os.Environ(), "O2_E2E_ENDPOINT="+srv.URL, "O2_E2E_ORG=default",
		"O2_E2E_USERNAME=fake-user", "O2_E2E_PASSWORD=fake-password", "O2_E2E_CA_FILE="+ca, "CHART_DIR="+filepath.Join(dir, "no-chart"),
		"KIND_CLUSTER=o2e2e-never-created", "E2E_CALL_DELAY=0", "E2E_RETRY_SECONDS=0", "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err == nil || !strings.Contains(text, "no chart at") {
		t.Fatalf("the run stops where it needs a chart: %v\n%s", err, text)
	}
	if strings.Contains(text, "command not found") {
		t.Fatalf("a function remote.sh calls is not defined\n%s", text)
	}
	return text
}

// runPrefix is the run prefix of the streams the run ingested into fake.
func runPrefix(t *testing.T, fake *fakeServer, text string) string {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, suffix := range []string{"_pipeout", "_pipein"} {
		for _, n := range fake.streams["logs"] {
			if strings.HasSuffix(n, suffix) {
				return strings.TrimSuffix(n, suffix)
			}
		}
	}
	t.Fatalf("the run did not ingest\n%s", text)
	return ""
}

// TestRemoteScriptDeletesOnlyItsLedger checks that remote.sh's sources load, its preflight passes, and teardown deletes
// only the streams it recorded, excuses only those still listed, and fails for a prefixed stream it never recorded.
func TestRemoteScriptDeletesOnlyItsLedger(t *testing.T) {
	fake := newFakeServer()
	text := runRemoteScript(t, fake)
	for _, want := range []string{"objects: ", "ingested into logs/", "deleted stream", "that was there before the run is gone"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q: the helpers remote.sh sources must load and run\n%s", want, text)
		}
	}
	prefix := runPrefix(t, fake, text)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	want := []string{"logs/" + prefix + "_logs", "logs/" + prefix + "_pipein", "logs/" + prefix + "_redact", "metrics/" + prefix + "_metric",
		"traces/" + prefix + "_traces"}
	got := slices.Clone(fake.deletes)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("teardown deletes exactly the streams it recorded, never theirs, another run's or an unrecorded one of its own:\n got %v\nwant %v\n%s",
			got, want, text)
	}
	if !strings.Contains(text, "not deleted: streams_logs\t"+prefix+"_pipeout") || strings.Contains(text, "not deleted: streams_metrics") ||
		!strings.Contains(text, "teardown: objects of this run are still on the server") {
		t.Fatalf("an unrecorded stream of the run fails the run, and a recorded one still listed after its delete does not\n%s", text)
	}
	if strings.Contains(text, "fake-password") || strings.Contains(text, `"code"`) {
		t.Fatalf("the output holds a credential or a reply body\n%s", text)
	}
}

// TestRemoteScriptRefusedDeletesFailTheRun checks that when no stream delete is accepted, the closing check excuses
// nothing: every stream of the run left on the server is listed as not deleted, and the run fails.
func TestRemoteScriptRefusedDeletesFailTheRun(t *testing.T) {
	fake := newFakeServer()
	fake.refuseDeletes = true
	text := runRemoteScript(t, fake)
	prefix := runPrefix(t, fake, text)
	for _, want := range []string{"not deleted: streams_logs\t" + prefix + "_logs", "not deleted: streams_traces\t" + prefix + "_traces",
		"teardown: objects of this run are still on the server", "teardown: delete stream"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q: refused deletes must fail the run, never be excused\n%s", want, text)
		}
	}
	if strings.Contains(text, "only stream deletions of this run are still pending") {
		t.Fatalf("an empty record of stream deletes excused the leftovers\n%s", text)
	}
}
