package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strconv"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// defaultHashBuckets is the bucket count of a hash partition key that does not set one, as in the Terraform provider.
const defaultHashBuckets = 16

// StreamPartition is a partition key as the stream settings API reads and writes it.
type StreamPartition struct {
	Field    string `json:"field"`
	Types    any    `json:"types,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// StreamPartitionList decodes partition keys from an array or, on older servers, a map keyed by level (L0, L1, ...).
type StreamPartitionList []StreamPartition

// UnmarshalJSON accepts both the array and the level-keyed map form.
func (p *StreamPartitionList) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*p = nil
		return nil
	}
	if data[0] == '[' {
		var list []StreamPartition
		if err := json.Unmarshal(data, &list); err != nil {
			return err
		}
		*p = list
		return nil
	}
	var byLevel map[string]StreamPartition
	if err := json.Unmarshal(data, &byLevel); err != nil {
		return err
	}
	levels := make([]string, 0, len(byLevel))
	for level := range byLevel {
		levels = append(levels, level)
	}
	sort.Slice(levels, func(i, j int) bool { return partitionLevelLess(levels[i], levels[j]) })
	list := make([]StreamPartition, 0, len(levels))
	for _, level := range levels {
		list = append(list, byLevel[level])
	}
	*p = list
	return nil
}

// StreamDistinctFields decodes distinct value fields from objects ({"name": ...}) or, on older servers, bare names.
type StreamDistinctFields []string

// UnmarshalJSON accepts both element forms.
func (d *StreamDistinctFields) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*d = nil
		return nil
	}
	var objects []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &objects); err == nil {
		names := make([]string, 0, len(objects))
		for _, o := range objects {
			names = append(names, o.Name)
		}
		*d = names
		return nil
	}
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return err
	}
	*d = names
	return nil
}

// StreamSettings are a stream's settings as GET /api/{org}/streams/{name}/schema returns them.
type StreamSettings struct {
	PartitionKeys               StreamPartitionList  `json:"partition_keys"`
	FullTextSearchKeys          []string             `json:"full_text_search_keys"`
	IndexFields                 []string             `json:"index_fields"`
	BloomFilterFields           []string             `json:"bloom_filter_fields"`
	DefinedSchemaFields         []string             `json:"defined_schema_fields"`
	DistinctValueFields         StreamDistinctFields `json:"distinct_value_fields"`
	DataRetention               int64                `json:"data_retention"`
	MaxQueryRange               int64                `json:"max_query_range"`
	FlattenLevel                *int64               `json:"flatten_level"`
	StoreOriginalData           bool                 `json:"store_original_data"`
	IndexOriginalData           bool                 `json:"index_original_data"`
	IndexAllValues              bool                 `json:"index_all_values"`
	ApproxPartition             bool                 `json:"approx_partition"`
	EnableDistinctFields        bool                 `json:"enable_distinct_fields"`
	EnableLogPatternsExtraction bool                 `json:"enable_log_patterns_extraction"`
}

// StreamDetails is a stream as its schema endpoint describes it.
type StreamDetails struct {
	Name        string         `json:"name"`
	StreamType  string         `json:"stream_type"`
	StorageType string         `json:"storage_type"`
	Settings    StreamSettings `json:"settings"`
}

// streamListDelta is the {add, remove} envelope the settings endpoint takes for every list setting.
type streamListDelta[T any] struct {
	Add    []T `json:"add"`
	Remove []T `json:"remove"`
}

// StreamSettingsUpdate is the body of PUT /api/{org}/streams/{name}/settings; lists are deltas, nil scalars are kept.
type StreamSettingsUpdate struct {
	PartitionKeys               streamListDelta[StreamPartition] `json:"partition_keys"`
	FullTextSearchKeys          streamListDelta[string]          `json:"full_text_search_keys"`
	IndexFields                 streamListDelta[string]          `json:"index_fields"`
	BloomFilterFields           streamListDelta[string]          `json:"bloom_filter_fields"`
	DefinedSchemaFields         streamListDelta[string]          `json:"defined_schema_fields"`
	DistinctValueFields         streamListDelta[string]          `json:"distinct_value_fields"`
	DataRetention               *int64                           `json:"data_retention,omitempty"`
	MaxQueryRange               *int64                           `json:"max_query_range,omitempty"`
	FlattenLevel                *int64                           `json:"flatten_level,omitempty"`
	StoreOriginalData           *bool                            `json:"store_original_data,omitempty"`
	IndexOriginalData           *bool                            `json:"index_original_data,omitempty"`
	IndexAllValues              *bool                            `json:"index_all_values,omitempty"`
	ApproxPartition             *bool                            `json:"approx_partition,omitempty"`
	EnableDistinctFields        *bool                            `json:"enable_distinct_fields,omitempty"`
	EnableLogPatternsExtraction *bool                            `json:"enable_log_patterns_extraction,omitempty"`
}

// MarshalJSON sends every list envelope with empty arrays rather than null, which the server refuses.
func (u StreamSettingsUpdate) MarshalJSON() ([]byte, error) {
	type plain StreamSettingsUpdate
	p := plain(u)
	for _, d := range []*streamListDelta[string]{&p.FullTextSearchKeys, &p.IndexFields, &p.BloomFilterFields,
		&p.DefinedSchemaFields, &p.DistinctValueFields} {
		d.Add, d.Remove = nonNil(d.Add), nonNil(d.Remove)
	}
	p.PartitionKeys.Add, p.PartitionKeys.Remove = nonNil(p.PartitionKeys.Add), nonNil(p.PartitionKeys.Remove)
	return json.Marshal(p)
}

// GetStreamDetails reads a stream's settings; it returns nil when the stream does not exist.
func (c *Client) GetStreamDetails(ctx context.Context, org, streamType, name string) (*StreamDetails, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL(c.BaseURL, org, name, "/schema", streamType), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read stream %s: %w", name, err)
	}
	var out StreamDetails
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode stream %s: %w", name, err)
	}
	if out.Name == "" {
		return nil, nil
	}
	return &out, nil
}

// CreateEmptyStream creates a stream with no fields or settings, which the settings endpoint then configures.
func (c *Client) CreateEmptyStream(ctx context.Context, org, streamType, name string) error {
	// The create endpoint checks every settings key it receives, so settings go through the settings endpoint.
	body := []byte(`{"fields":[],"settings":{}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, streamURL(c.BaseURL, org, name, "", streamType), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if _, err := c.send(ctx, req); err != nil {
		return fmt.Errorf("failed to create stream %s: %w", name, err)
	}
	return nil
}

// UpdateStreamSettings applies a settings delta to an existing stream.
func (c *Client) UpdateStreamSettings(ctx context.Context, org, streamType, name string, update StreamSettingsUpdate) error {
	body, err := json.Marshal(update)
	if err != nil {
		return fmt.Errorf("failed to marshal stream settings: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, streamURL(c.BaseURL, org, name, "/settings", streamType), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if _, err := c.send(ctx, req); err != nil {
		return fmt.Errorf("failed to update the settings of stream %s: %w", name, err)
	}
	return nil
}

// DeleteStreamAndData deletes a stream and its data; a stream already absent or being deleted counts as deleted.
func (c *Client) DeleteStreamAndData(ctx context.Context, org, streamType, name string) error {
	current, err := c.GetStreamDetails(ctx, org, streamType, name)
	if err != nil {
		return err
	}
	if current == nil {
		return nil
	}
	// The delete handler does not normalize the name the way the read path does, so delete the stored name.
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, streamURL(c.BaseURL, org, current.Name, "", streamType), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	_, err = c.send(ctx, req)
	if err == nil || IsNotFoundError(err) || strings.Contains(err.Error(), "is being deleted") {
		return nil
	}
	return fmt.Errorf("failed to delete stream %s: %w", current.Name, err)
}

// IsStreamExistsError reports the create endpoint's answer for a stream that already holds a schema.
func IsStreamExistsError(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "(status 409)") ||
		strings.Contains(strings.ToLower(err.Error()), "already exists"))
}

// StreamSettingsDelta is the update that makes current match every setting spec sets; changed names those settings.
func StreamSettingsDelta(spec *o2operator.OpenObserveStreamSpec, current *StreamSettings) (update StreamSettingsUpdate, changed []string) {
	scalarInt := func(name string, want *int64, have *int64, dst **int64) {
		if want != nil && (have == nil || *have != *want) {
			v := *want
			*dst = &v
			changed = append(changed, name)
		}
	}
	scalarBool := func(name string, want *bool, have bool, dst **bool) {
		if want != nil && *want != have {
			v := *want
			*dst = &v
			changed = append(changed, name)
		}
	}
	list := func(name string, want *[]string, have []string, dst *streamListDelta[string]) {
		if want == nil {
			return
		}
		dst.Add, dst.Remove = diffStringSets(have, *want)
		if len(dst.Add)+len(dst.Remove) > 0 {
			changed = append(changed, name)
		}
	}
	scalarInt("dataRetentionDays", spec.DataRetentionDays, &current.DataRetention, &update.DataRetention)
	scalarInt("maxQueryRange", spec.MaxQueryRange, &current.MaxQueryRange, &update.MaxQueryRange)
	scalarInt("flattenLevel", spec.FlattenLevel, current.FlattenLevel, &update.FlattenLevel)
	scalarBool("storeOriginalData", spec.StoreOriginalData, current.StoreOriginalData, &update.StoreOriginalData)
	scalarBool("indexOriginalData", spec.IndexOriginalData, current.IndexOriginalData, &update.IndexOriginalData)
	scalarBool("indexAllValues", spec.IndexAllValues, current.IndexAllValues, &update.IndexAllValues)
	scalarBool("approxPartition", spec.ApproxPartition, current.ApproxPartition, &update.ApproxPartition)
	scalarBool("enableDistinctFields", spec.EnableDistinctFields, current.EnableDistinctFields, &update.EnableDistinctFields)
	scalarBool("enableLogPatternsExtraction", spec.EnableLogPatternsExtraction, current.EnableLogPatternsExtraction,
		&update.EnableLogPatternsExtraction)
	list("fullTextSearchKeys", spec.FullTextSearchKeys, current.FullTextSearchKeys, &update.FullTextSearchKeys)
	bloom := current.BloomFilterFields
	if spec.BloomFilterFields != nil {
		bloom = *spec.BloomFilterFields
	}
	if spec.IndexFields != nil {
		// Newer servers keep every bloom filter field in index_fields too, so those are never removed from it.
		want := append(append([]string{}, *spec.IndexFields...), intersect(bloom, current.IndexFields)...)
		list("indexFields", &want, current.IndexFields, &update.IndexFields)
	}
	list("bloomFilterFields", spec.BloomFilterFields, current.BloomFilterFields, &update.BloomFilterFields)
	list("definedSchemaFields", spec.DefinedSchemaFields, current.DefinedSchemaFields, &update.DefinedSchemaFields)
	list("distinctValueFields", spec.DistinctValueFields, current.DistinctValueFields, &update.DistinctValueFields)
	if spec.PartitionKeys != nil {
		update.PartitionKeys = diffPartitionKeys(*spec.PartitionKeys, current.PartitionKeys)
		if len(update.PartitionKeys.Add)+len(update.PartitionKeys.Remove) > 0 {
			changed = append(changed, "partitionKeys")
		}
	}
	return update, changed
}

// diffPartitionKeys adds missing keys and removes extra ones; a key whose type changed is removed and added again.
func diffPartitionKeys(want []o2operator.StreamPartitionKey, have []StreamPartition) streamListDelta[StreamPartition] {
	var d streamListDelta[StreamPartition]
	current := make(map[string]StreamPartition, len(have))
	for _, pk := range have {
		// A disabled key is retired and only kept for old data, so it counts as absent.
		if !pk.Disabled {
			current[pk.Field] = pk
		}
	}
	desired := make(map[string]bool, len(want))
	for _, w := range want {
		desired[w.Field] = true
		pk := StreamPartition{Field: w.Field, Types: partitionTypeToAPI(w)}
		got, ok := current[w.Field]
		switch {
		case !ok:
			d.Add = append(d.Add, pk)
		case !samePartitionType(got.Types, pk.Types):
			d.Remove = append(d.Remove, got)
			d.Add = append(d.Add, pk)
		}
	}
	for _, pk := range have {
		if !pk.Disabled && !desired[pk.Field] {
			d.Remove = append(d.Remove, pk)
		}
	}
	sort.Slice(d.Remove, func(i, j int) bool { return d.Remove[i].Field < d.Remove[j].Field })
	return d
}

// partitionTypeToAPI encodes a key's type the way the server does: "value", "prefix" or {"hash": buckets}.
func partitionTypeToAPI(k o2operator.StreamPartitionKey) any {
	switch k.Type {
	case "hash":
		n := int64(defaultHashBuckets)
		if k.HashBuckets != nil {
			n = *k.HashBuckets
		}
		return map[string]any{"hash": n}
	case "prefix":
		return "prefix"
	}
	return "value"
}

// partitionTypeFromAPI decodes a key's type and, for hash keys, its bucket count (0 when unknown).
func partitionTypeFromAPI(v any) (string, int64) {
	switch t := v.(type) {
	case string:
		return strings.ToLower(t), 0
	case map[string]any:
		if raw, ok := t["hash"]; ok {
			switch n := raw.(type) {
			case float64:
				return "hash", int64(n)
			case int64:
				return "hash", n
			}
			return "hash", 0
		}
	}
	return "value", 0
}

func samePartitionType(a, b any) bool {
	aKind, aBuckets := partitionTypeFromAPI(a)
	bKind, bBuckets := partitionTypeFromAPI(b)
	return aKind == bKind && (aKind != "hash" || aBuckets == 0 || bBuckets == 0 || aBuckets == bBuckets)
}

// intersect returns the values of a that are also in b.
func intersect(a, b []string) []string {
	in := make(map[string]bool, len(b))
	for _, v := range b {
		in[v] = true
	}
	var out []string
	for _, v := range a {
		if in[v] {
			out = append(out, v)
		}
	}
	return out
}

// diffStringSets returns the sorted values of want missing from have and of have missing from want.
func diffStringSets(have, want []string) (add, remove []string) {
	haveSet := make(map[string]bool, len(have))
	for _, s := range have {
		haveSet[s] = true
	}
	wantSet := make(map[string]bool, len(want))
	for _, s := range want {
		wantSet[s] = true
		if !haveSet[s] {
			add = append(add, s)
		}
	}
	for _, s := range have {
		if !wantSet[s] {
			remove = append(remove, s)
		}
	}
	sort.Strings(add)
	sort.Strings(remove)
	return dedupSorted(add), dedupSorted(remove)
}

func dedupSorted(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// partitionLevelLess orders L2 before L10, which a plain string sort gets wrong.
func partitionLevelLess(a, b string) bool {
	ai, aErr := strconv.Atoi(strings.TrimPrefix(a, "L"))
	bi, bErr := strconv.Atoi(strings.TrimPrefix(b, "L"))
	if aErr == nil && bErr == nil {
		return ai < bi
	}
	return a < b
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// streamURL is /api/{org}/streams/{name}{suffix}?type={streamType}.
func streamURL(base, org, name, suffix, streamType string) string {
	return fmt.Sprintf("%s/api/%s/streams/%s%s?type=%s", base, org, neturl.PathEscape(name), suffix, neturl.QueryEscape(streamType))
}
