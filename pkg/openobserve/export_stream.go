package openobserve

import (
	"fmt"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// StreamSpecFromServer maps a stream's settings to a Stream spec. Zero numbers and empty lists are left out, so an
// apply keeps the server's value for them; every switch is set, since its default differs between server versions.
func StreamSpecFromServer(d StreamDetails) o2operator.OpenObserveStreamSpec {
	s := d.Settings
	spec := o2operator.OpenObserveStreamSpec{Name: d.Name, StreamType: d.StreamType}
	nonZero := func(v int64) *int64 {
		if v == 0 {
			return nil
		}
		return &v
	}
	list := func(v []string) *[]string {
		if len(v) == 0 {
			return nil
		}
		out := append([]string(nil), v...)
		return &out
	}
	flag := func(v bool) *bool { return &v }
	spec.DataRetentionDays = nonZero(s.DataRetention)
	spec.MaxQueryRange = nonZero(s.MaxQueryRange)
	if s.FlattenLevel != nil {
		spec.FlattenLevel = nonZero(*s.FlattenLevel)
	}
	if keys := StreamPartitionKeysFromServer(s.PartitionKeys); len(keys) > 0 {
		spec.PartitionKeys = &keys
	}
	spec.FullTextSearchKeys = list(s.FullTextSearchKeys)
	spec.IndexFields = list(s.IndexFields)
	spec.BloomFilterFields = list(s.BloomFilterFields)
	spec.DistinctValueFields = list(s.DistinctValueFields)
	spec.DefinedSchemaFields = list(s.DefinedSchemaFields)
	spec.StoreOriginalData = flag(s.StoreOriginalData)
	spec.IndexOriginalData = flag(s.IndexOriginalData)
	spec.IndexAllValues = flag(s.IndexAllValues)
	spec.ApproxPartition = flag(s.ApproxPartition)
	spec.EnableDistinctFields = flag(s.EnableDistinctFields)
	spec.EnableLogPatternsExtraction = flag(s.EnableLogPatternsExtraction)
	return spec
}

// StreamPartitionKeysFromServer maps the partition keys in use to the spec's form; retired (disabled) keys are left out.
func StreamPartitionKeysFromServer(keys []StreamPartition) []o2operator.StreamPartitionKey {
	var out []o2operator.StreamPartitionKey
	for _, k := range keys {
		if k.Disabled {
			continue
		}
		kind, buckets := partitionTypeFromAPI(k.Types)
		key := o2operator.StreamPartitionKey{Field: k.Field, Type: kind}
		if kind == "hash" && buckets > 0 {
			key.HashBuckets = &buckets
		}
		out = append(out, key)
	}
	return out
}

// SavedViewSpecFromServer maps a stored view, read with its data (GetSavedView), to a SavedView spec.
func SavedViewSpecFromServer(v SavedView) (o2operator.OpenObserveSavedViewSpec, error) {
	if len(v.Data) == 0 || string(v.Data) == "null" {
		return o2operator.OpenObserveSavedViewSpec{}, fmt.Errorf("saved view %s was read without its data", v.ViewID)
	}
	return o2operator.OpenObserveSavedViewSpec{
		Name:     v.ViewName,
		ViewType: v.Type(),
		Data:     runtime.RawExtension{Raw: append([]byte(nil), v.Data...)},
	}, nil
}
