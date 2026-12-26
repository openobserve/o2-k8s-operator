package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveStreamSpec defines the desired settings of an OpenObserve stream; an unset field keeps the server's value
type OpenObserveStreamSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization the stream lives in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the stream's name; only letters, digits, _ and : so OpenObserve stores it unchanged
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// StreamType is logs, metrics, traces or metadata
	// +kubebuilder:validation:Enum=logs;metrics;traces;metadata
	StreamType string `json:"streamType"`

	// DataRetentionDays is how many days data is kept; 0 uses the organization's or the server's default
	// +optional
	DataRetentionDays *int64 `json:"dataRetentionDays,omitempty"`

	// MaxQueryRange is the longest time range a query may cover, in hours; 0 is unlimited
	// +optional
	MaxQueryRange *int64 `json:"maxQueryRange,omitempty"`

	// FlattenLevel is how many levels of nested JSON are flattened on ingestion
	// +optional
	FlattenLevel *int64 `json:"flattenLevel,omitempty"`

	// PartitionKeys are the fields data is partitioned by
	// +optional
	PartitionKeys *[]StreamPartitionKey `json:"partitionKeys,omitempty"`

	// FullTextSearchKeys are the fields included in full-text search
	// +optional
	FullTextSearchKeys *[]string `json:"fullTextSearchKeys,omitempty"`

	// IndexFields are the fields with a secondary index
	// +optional
	IndexFields *[]string `json:"indexFields,omitempty"`

	// BloomFilterFields are the fields with a bloom filter
	// +optional
	BloomFilterFields *[]string `json:"bloomFilterFields,omitempty"`

	// DistinctValueFields are the fields whose distinct values are tracked
	// +optional
	DistinctValueFields *[]string `json:"distinctValueFields,omitempty"`

	// DefinedSchemaFields are the fields of the user-defined schema
	// +optional
	DefinedSchemaFields *[]string `json:"definedSchemaFields,omitempty"`

	// StoreOriginalData keeps the original document next to the parsed one
	// +optional
	StoreOriginalData *bool `json:"storeOriginalData,omitempty"`

	// IndexOriginalData includes the original document in the full-text index
	// +optional
	IndexOriginalData *bool `json:"indexOriginalData,omitempty"`

	// IndexAllValues indexes every field value
	// +optional
	IndexAllValues *bool `json:"indexAllValues,omitempty"`

	// ApproxPartition uses approximate partitioning
	// +optional
	ApproxPartition *bool `json:"approxPartition,omitempty"`

	// EnableDistinctFields tracks distinct values of distinctValueFields
	// +optional
	EnableDistinctFields *bool `json:"enableDistinctFields,omitempty"`

	// EnableLogPatternsExtraction extracts log patterns from ingested records
	// +optional
	EnableLogPatternsExtraction *bool `json:"enableLogPatternsExtraction,omitempty"`

	// DeletionPolicy is Retain (keep the stream and its data when the resource is deleted) or Delete
	// +kubebuilder:validation:Enum=Retain;Delete
	// +kubebuilder:default=Retain
	// +optional
	DeletionPolicy string `json:"deletionPolicy,omitempty"`

	// Adopt manages a stream that already exists instead of reporting StreamExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// StreamPartitionKey is one partition key of a stream
type StreamPartitionKey struct {
	// Field is the field the data is partitioned by
	// +kubebuilder:validation:MinLength=1
	Field string `json:"field"`

	// Type is value (default), prefix or hash
	// +kubebuilder:validation:Enum=value;prefix;hash
	// +optional
	Type string `json:"type,omitempty"`

	// HashBuckets is the number of buckets of a hash partition key
	// +optional
	HashBuckets *int64 `json:"hashBuckets,omitempty"`
}

// OpenObserveStreamStatus defines the observed state of an OpenObserve stream
type OpenObserveStreamStatus struct {
	// Conditions represent the latest available observations of the stream's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// EffectiveName is the name OpenObserve stored the stream under; set once the operator manages it
	// +optional
	EffectiveName string `json:"effectiveName,omitempty"`

	// Organization is the organization identifier the stream lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the stream was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// Adopted is true when the stream existed before the resource and was taken over with spec.adopt
	// +optional
	Adopted bool `json:"adopted,omitempty"`

	// LastSyncTime is when the stream's settings were last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`

	// DocCount is how many records the stream's persisted files hold; set by status read-back
	// +optional
	DocCount *int64 `json:"docCount,omitempty"`

	// StorageSizeBytes is the stream's uncompressed size in bytes, converted from the MiB the server reports and rounded to a byte
	// +optional
	StorageSizeBytes *int64 `json:"storageSizeBytes,omitempty"`

	// CompressedSizeBytes is the stream's stored size in bytes, converted from the MiB the server reports and rounded to a byte
	// +optional
	CompressedSizeBytes *int64 `json:"compressedSizeBytes,omitempty"`

	// LastIngestedTime is the newest record time in the persisted files, so it lags ingestion until the server writes them
	// +optional
	LastIngestedTime *metav1.Time `json:"lastIngestedTime,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2stream

// OpenObserveStream manages the settings of an OpenObserve stream
type OpenObserveStream struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveStreamSpec   `json:"spec,omitempty"`
	Status OpenObserveStreamStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveStreamList contains a list of OpenObserveStream
type OpenObserveStreamList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveStream `json:"items"`
}

func (in *OpenObserveStreamSpec) DeepCopyInto(out *OpenObserveStreamSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.DataRetentionDays = copyPtr(in.DataRetentionDays)
	out.MaxQueryRange = copyPtr(in.MaxQueryRange)
	out.FlattenLevel = copyPtr(in.FlattenLevel)
	if in.PartitionKeys != nil {
		keys := make([]StreamPartitionKey, len(*in.PartitionKeys))
		for i := range *in.PartitionKeys {
			(*in.PartitionKeys)[i].DeepCopyInto(&keys[i])
		}
		out.PartitionKeys = &keys
	}
	out.FullTextSearchKeys = copySlicePtr(in.FullTextSearchKeys)
	out.IndexFields = copySlicePtr(in.IndexFields)
	out.BloomFilterFields = copySlicePtr(in.BloomFilterFields)
	out.DistinctValueFields = copySlicePtr(in.DistinctValueFields)
	out.DefinedSchemaFields = copySlicePtr(in.DefinedSchemaFields)
	out.StoreOriginalData = copyPtr(in.StoreOriginalData)
	out.IndexOriginalData = copyPtr(in.IndexOriginalData)
	out.IndexAllValues = copyPtr(in.IndexAllValues)
	out.ApproxPartition = copyPtr(in.ApproxPartition)
	out.EnableDistinctFields = copyPtr(in.EnableDistinctFields)
	out.EnableLogPatternsExtraction = copyPtr(in.EnableLogPatternsExtraction)
}

func (in *OpenObserveStreamSpec) DeepCopy() *OpenObserveStreamSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *StreamPartitionKey) DeepCopyInto(out *StreamPartitionKey) {
	*out = *in
	out.HashBuckets = copyPtr(in.HashBuckets)
}

func (in *StreamPartitionKey) DeepCopy() *StreamPartitionKey {
	if in == nil {
		return nil
	}
	out := new(StreamPartitionKey)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamStatus) DeepCopyInto(out *OpenObserveStreamStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	if in.Conditions != nil {
		out.Conditions = make([]metav1.Condition, len(in.Conditions))
		for i := range in.Conditions {
			in.Conditions[i].DeepCopyInto(&out.Conditions[i])
		}
	}
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
	out.DocCount = copyPtr(in.DocCount)
	out.StorageSizeBytes = copyPtr(in.StorageSizeBytes)
	out.CompressedSizeBytes = copyPtr(in.CompressedSizeBytes)
	out.LastIngestedTime = in.LastIngestedTime.DeepCopy()
}

func (in *OpenObserveStreamStatus) DeepCopy() *OpenObserveStreamStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStream) DeepCopyInto(out *OpenObserveStream) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveStream) DeepCopy() *OpenObserveStream {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStream)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStream) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveStreamList) DeepCopyInto(out *OpenObserveStreamList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveStream, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveStreamList) DeepCopy() *OpenObserveStreamList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
