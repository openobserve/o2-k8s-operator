package webhook

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestStreamSpecErrors(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	keys := func(k ...v1.StreamPartitionKey) *[]v1.StreamPartitionKey { return &k }
	list := func(s ...string) *[]string { return &s }
	cases := []struct {
		name string
		spec v1.OpenObserveStreamSpec
		want string
	}{
		{"valid", v1.OpenObserveStreamSpec{Name: "app_logs:v2", StreamType: "logs", DataRetentionDays: i64(0),
			PartitionKeys: keys(v1.StreamPartitionKey{Field: "ns"}, v1.StreamPartitionKey{Field: "pod", Type: "hash", HashBuckets: i64(8)}),
			IndexFields:   list()}, ""},
		{"name the server would rewrite", v1.OpenObserveStreamSpec{Name: "app-logs", StreamType: "logs"}, `would be stored as "app_logs"`},
		{"negative retention", v1.OpenObserveStreamSpec{Name: "a", DataRetentionDays: i64(-1)}, "spec.dataRetentionDays"},
		{"repeated partition key", v1.OpenObserveStreamSpec{Name: "a",
			PartitionKeys: keys(v1.StreamPartitionKey{Field: "ns"}, v1.StreamPartitionKey{Field: "ns", Type: "prefix"})}, "listed twice"},
		{"buckets without hash", v1.OpenObserveStreamSpec{Name: "a",
			PartitionKeys: keys(v1.StreamPartitionKey{Field: "ns", HashBuckets: i64(4)})}, "only a hash partition key"},
		{"zero buckets", v1.OpenObserveStreamSpec{Name: "a",
			PartitionKeys: keys(v1.StreamPartitionKey{Field: "ns", Type: "hash", HashBuckets: i64(0)})}, "at least 1"},
		{"blank field", v1.OpenObserveStreamSpec{Name: "a", FullTextSearchKeys: list("message", " ")}, "spec.fullTextSearchKeys[1]"},
		{"repeated field", v1.OpenObserveStreamSpec{Name: "a", BloomFilterFields: list("x", "x")}, "listed twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := streamSpecErrors(&v1.OpenObserveStream{Spec: tc.spec})
			joined := strings.Join(errs, "\n")
			if (tc.want == "") != (len(errs) == 0) || (tc.want != "" && !strings.Contains(joined, tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, errs)
			}
		})
	}
}

func TestSavedViewSpecErrors(t *testing.T) {
	cases := []struct {
		name, viewName, data, want string
	}{
		{"valid", "Errors", `{"query":"x"}`, ""},
		{"blank name", " ", `{}`, "needs a name"},
		{"no data", "Errors", ``, "JSON document"},
		{"not an object", "Errors", `[1]`, "JSON object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := &v1.OpenObserveSavedView{Spec: v1.OpenObserveSavedViewSpec{Name: tc.viewName, Data: runtime.RawExtension{Raw: []byte(tc.data)}}}
			errs := savedViewSpecErrors(view)
			joined := strings.Join(errs, "\n")
			if (tc.want == "") != (len(errs) == 0) || (tc.want != "" && !strings.Contains(joined, tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, errs)
			}
		})
	}
}
