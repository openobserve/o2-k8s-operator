package openobserve

import (
	"encoding/json"
	"reflect"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestStreamSpecFromServerKeepsSetValuesAndEverySwitch(t *testing.T) {
	var d StreamDetails
	raw := `{"name":"app","stream_type":"logs","settings":{
		"partition_keys":{"L0":{"field":"level","types":"value"},"L1":{"field":"old","disabled":true},"L2":{"field":"host","types":{"hash":8}}},
		"full_text_search_keys":["message"],"index_fields":[],"bloom_filter_fields":["trace_id"],
		"data_retention":7,"max_query_range":0,"enable_distinct_fields":true}}`
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatal(err)
	}
	spec := StreamSpecFromServer(d)
	if spec.Name != "app" || spec.StreamType != "logs" || spec.DataRetentionDays == nil || *spec.DataRetentionDays != 7 {
		t.Fatalf("identity or retention lost: %+v", spec)
	}
	if spec.MaxQueryRange != nil || spec.IndexFields != nil || spec.FlattenLevel != nil {
		t.Fatalf("zero numbers and empty lists must be left out: %+v", spec)
	}
	eight := int64(8)
	wantKeys := []o2operator.StreamPartitionKey{{Field: "level", Type: "value"}, {Field: "host", Type: "hash", HashBuckets: &eight}}
	if spec.PartitionKeys == nil || !reflect.DeepEqual(*spec.PartitionKeys, wantKeys) {
		t.Fatalf("partition keys: got %+v", spec.PartitionKeys)
	}
	if spec.EnableDistinctFields == nil || !*spec.EnableDistinctFields || spec.StoreOriginalData == nil || *spec.StoreOriginalData {
		t.Fatalf("every switch must be set to the server's value: %+v", spec)
	}
	if _, changed := StreamSettingsDelta(&spec, &d.Settings); len(changed) != 0 {
		t.Fatalf("the exported spec must match the stream it came from, delta names %v", changed)
	}
}

func TestSavedViewSpecFromServerNeedsTheData(t *testing.T) {
	spec, err := SavedViewSpecFromServer(SavedView{ViewID: "V", ViewName: "Errors", Data: json.RawMessage(`{"query":"x"}`)})
	if err != nil || spec.Name != "Errors" || spec.ViewType != "logs" || string(spec.Data.Raw) != `{"query":"x"}` {
		t.Fatalf("got %+v, %v", spec, err)
	}
	if _, err := SavedViewSpecFromServer(SavedView{ViewID: "V", ViewName: "Errors"}); err == nil {
		t.Fatal("a view read from the list has no data and must be refused")
	}
}
