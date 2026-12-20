package openobserve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// streamCall is one request the fake server received.
type streamCall struct {
	Method, Path, Query, Body string
}

// streamServer answers from handlers keyed by "METHOD /path" (404 otherwise) and records every request.
func streamServer(t *testing.T, handlers map[string]http.HandlerFunc) (*Client, *[]streamCall) {
	t.Helper()
	var calls []streamCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, streamCall{r.Method, r.URL.Path, r.URL.RawQuery, string(body)})
		if h, ok := handlers[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.Error(w, `{"code":404,"message":"stream not found"}`, http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "u", "p", "", true), &calls
}

// streamTestPtr returns a pointer to v; its name keeps clear of helpers in other test files of the package.
func streamTestPtr[T any](v T) *T { return &v }

func TestGetStreamDetailsReturnsNilForAMissingStream(t *testing.T) {
	c, calls := streamServer(t, nil)
	got, err := c.GetStreamDetails(context.Background(), "default", "logs", "app")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
	want := streamCall{"GET", "/api/default/streams/app/schema", "type=logs", ""}
	if len(*calls) != 1 || (*calls)[0] != want {
		t.Fatalf("calls = %+v, want %+v", *calls, want)
	}
}

func TestStreamSettingsDecodeBothServerShapes(t *testing.T) {
	var s StreamSettings
	raw := `{"partition_keys":{"L10":{"field":"c","types":"value"},"L2":{"field":"b","types":{"hash":8}},"L0":{"field":"a"}},
		"distinct_value_fields":["x","y"],"flatten_level":null}`
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.PartitionKeys) != 3 || s.PartitionKeys[0].Field != "a" || s.PartitionKeys[1].Field != "b" || s.PartitionKeys[2].Field != "c" {
		t.Fatalf("level map must be read in level order, got %+v", s.PartitionKeys)
	}
	if !reflect.DeepEqual([]string(s.DistinctValueFields), []string{"x", "y"}) || s.FlattenLevel != nil {
		t.Fatalf("got %+v", s)
	}
	if err := json.Unmarshal([]byte(`{"distinct_value_fields":[{"name":"z","added_ts":1}]}`), &s); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual([]string(s.DistinctValueFields), []string{"z"}) {
		t.Fatalf("object form: got %v", s.DistinctValueFields)
	}
}

func TestStreamSettingsDeltaChangesOnlyWhatTheSpecSetsAndDiffers(t *testing.T) {
	current := &StreamSettings{
		DataRetention: 30, MaxQueryRange: 0, FlattenLevel: streamTestPtr(int64(3)), StoreOriginalData: true,
		FullTextSearchKeys: []string{"message", "log"}, IndexFields: []string{"level"},
		BloomFilterFields: []string{"trace_id"},
		PartitionKeys: StreamPartitionList{
			{Field: "ns", Types: "value"},
			{Field: "pod", Types: map[string]any{"hash": float64(16)}},
			{Field: "old", Types: "value", Disabled: true},
			{Field: "gone", Types: "prefix"},
		},
	}
	spec := &o2operator.OpenObserveStreamSpec{
		DataRetentionDays:  streamTestPtr(int64(30)),
		MaxQueryRange:      streamTestPtr(int64(24)),
		StoreOriginalData:  streamTestPtr(false),
		FullTextSearchKeys: &[]string{"message", "body"},
		IndexFields:        &[]string{},
		PartitionKeys: &[]o2operator.StreamPartitionKey{
			{Field: "ns"}, {Field: "pod", Type: "hash", HashBuckets: streamTestPtr(int64(8))}, {Field: "app", Type: "prefix"},
		},
	}
	update, changed := StreamSettingsDelta(spec, current)
	wantChanged := []string{"maxQueryRange", "storeOriginalData", "fullTextSearchKeys", "indexFields", "partitionKeys"}
	if !reflect.DeepEqual(changed, wantChanged) {
		t.Fatalf("changed = %v, want %v", changed, wantChanged)
	}
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"partition_keys":{"add":[{"field":"pod","types":{"hash":8}},{"field":"app","types":"prefix"}],` +
		`"remove":[{"field":"gone","types":"prefix"},{"field":"pod","types":{"hash":16}}]},` +
		`"full_text_search_keys":{"add":["body"],"remove":["log"]},` +
		`"index_fields":{"add":[],"remove":["level"]},` +
		`"bloom_filter_fields":{"add":[],"remove":[]},` +
		`"defined_schema_fields":{"add":[],"remove":[]},` +
		`"distinct_value_fields":{"add":[],"remove":[]},` +
		`"max_query_range":24,"store_original_data":false}`
	if string(body) != want {
		t.Fatalf("body\n got %s\nwant %s", body, want)
	}
	bloomInIndex := &StreamSettings{IndexFields: []string{"level", "trace_id"}, BloomFilterFields: []string{"trace_id"}}
	update, changed = StreamSettingsDelta(&o2operator.OpenObserveStreamSpec{IndexFields: &[]string{}}, bloomInIndex)
	if !reflect.DeepEqual(update.IndexFields.Remove, []string{"level"}) || len(changed) != 1 {
		t.Fatalf("a bloom filter field the server keeps in index_fields must not be removed, got %+v", update.IndexFields)
	}
	if _, changed := StreamSettingsDelta(&o2operator.OpenObserveStreamSpec{IndexFields: &[]string{}}, &StreamSettings{
		IndexFields: []string{"trace_id"}, BloomFilterFields: []string{"trace_id"}}); len(changed) != 0 {
		t.Fatalf("index_fields holding only bloom filter fields matches an empty spec, got %v", changed)
	}
	if _, changed := StreamSettingsDelta(&o2operator.OpenObserveStreamSpec{}, current); len(changed) != 0 {
		t.Fatalf("a spec that sets nothing must change nothing, got %v", changed)
	}
}

func TestCreateEmptyStreamThenUpdateSettingsSendTerraformShapes(t *testing.T) {
	c, calls := streamServer(t, map[string]http.HandlerFunc{
		"POST /api/default/streams/app":         reply(200, `{"code":200,"message":"stream created"}`),
		"PUT /api/default/streams/app/settings": reply(200, `{"code":200}`),
	})
	if err := c.CreateEmptyStream(context.Background(), "default", "traces", "app"); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateStreamSettings(context.Background(), "default", "traces", "app", StreamSettingsUpdate{DataRetention: streamTestPtr(int64(7))}); err != nil {
		t.Fatal(err)
	}
	want := []streamCall{
		{"POST", "/api/default/streams/app", "type=traces", `{"fields":[],"settings":{}}`},
		{"PUT", "/api/default/streams/app/settings", "type=traces", `{"partition_keys":{"add":[],"remove":[]},` +
			`"full_text_search_keys":{"add":[],"remove":[]},"index_fields":{"add":[],"remove":[]},` +
			`"bloom_filter_fields":{"add":[],"remove":[]},"defined_schema_fields":{"add":[],"remove":[]},` +
			`"distinct_value_fields":{"add":[],"remove":[]},"data_retention":7}`},
	}
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("calls\n got %+v\nwant %+v", *calls, want)
	}
}

func TestIsStreamExistsError(t *testing.T) {
	c, _ := streamServer(t, map[string]http.HandlerFunc{
		"POST /api/default/streams/app": reply(400, `{"code":400,"message":"stream already exists"}`),
	})
	err := c.CreateEmptyStream(context.Background(), "default", "logs", "app")
	if !IsStreamExistsError(err) {
		t.Fatalf("want a stream-exists error, got %v", err)
	}
}

func TestDeleteStreamAndDataDeletesTheStoredName(t *testing.T) {
	c, calls := streamServer(t, map[string]http.HandlerFunc{
		"GET /api/default/streams/App/schema": reply(200, `{"name":"app","stream_type":"logs","settings":{}}`),
		"DELETE /api/default/streams/app":     reply(400, `{"code":400,"message":"stream app is being deleted"}`),
	})
	if err := c.DeleteStreamAndData(context.Background(), "default", "logs", "App"); err != nil {
		t.Fatalf("a stream already being deleted counts as deleted, got %v", err)
	}
	if got := (*calls)[1]; got.Method != "DELETE" || got.Path != "/api/default/streams/app" || got.Query != "type=logs" {
		t.Fatalf("delete call = %+v", got)
	}
	c, calls = streamServer(t, nil)
	if err := c.DeleteStreamAndData(context.Background(), "default", "logs", "gone"); err != nil || len(*calls) != 1 {
		t.Fatalf("an absent stream is not deleted again: err %v, calls %+v", err, *calls)
	}
}
