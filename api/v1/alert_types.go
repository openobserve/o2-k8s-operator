package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveAlertSpec defines the desired state of OpenObserveAlert
type OpenObserveAlertSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Name is the alert name (no spaces allowed)
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_-]+$"
	Name string `json:"name"`

	// Org is the organization name to create the alert in
	// If not specified, uses the organization from ConfigRef
	// +kubebuilder:validation:Optional
	Org string `json:"org,omitempty"`

	// StreamName is the stream to monitor
	// +kubebuilder:default=default
	StreamName string `json:"streamName" yaml:"streamName"`

	// StreamType is the type of stream (logs, metrics, traces)
	// +kubebuilder:validation:Enum=logs;metrics;traces
	// +kubebuilder:default=logs
	StreamType string `json:"streamType" yaml:"streamType"`

	// Enabled indicates if the alert is active
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// QueryCondition defines the query to execute
	// +kubebuilder:validation:Required
	QueryCondition QueryCondition `json:"queryCondition" yaml:"queryCondition"`

	// TriggerCondition defines when the alert should trigger
	// +kubebuilder:validation:Required
	TriggerCondition TriggerCondition `json:"triggerCondition" yaml:"triggerCondition"`

	// Destinations is the list of destination names for notifications
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=10
	Destinations []string `json:"destinations" yaml:"destinations"`

	// Description is a human-readable description
	// +optional
	Description string `json:"description,omitempty"`

	// IsRealTime indicates if this is a real-time alert
	// +kubebuilder:default=false
	// +optional
	IsRealTime bool `json:"isRealTime,omitempty"`

	// ContextAttributes are additional metadata as an array of attributes
	// +optional
	ContextAttributes []ContextAttribute `json:"contextAttributes,omitempty"`

	// RowTemplate is the template for alert rows
	// +optional
	RowTemplate string `json:"rowTemplate,omitempty"`

	// TzOffset is the timezone offset in minutes
	// +optional
	TzOffset *int32 `json:"tzOffset,omitempty"`

	// RowTemplateType specifies how to render the row template (String or Json)
	// +kubebuilder:validation:Enum=String;Json;json
	// +kubebuilder:default=String
	// +optional
	RowTemplateType string `json:"rowTemplateType,omitempty"`

	// FolderID is the folder ID for organizing alerts
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the folder name for organizing alerts (will auto-create if not exists)
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Deduplication is deprecated and ignored by OpenObserve; use the organization's alert deduplication instead
	// +optional
	Deduplication *Deduplication `json:"deduplication,omitempty"`
}

// ConfigReference references an OpenObserveConfig
type ConfigReference struct {
	// Name is the name of the OpenObserveConfig
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Namespace is the namespace of the OpenObserveConfig (defaults to same namespace)
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// ContextAttribute defines a context attribute for alerts
type ContextAttribute struct {
	// Name is the attribute name
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Value is the attribute value
	// +kubebuilder:validation:Required
	Value string `json:"value"`

	// Key is the attribute key
	// +kubebuilder:validation:Required
	Key string `json:"key"`
}

// Deduplication defines deduplication settings for alerts
type Deduplication struct {
	// Enabled enables deduplication
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`

	// FingerprintFields are the fields used for fingerprinting
	// +optional
	FingerprintFields []string `json:"fingerprintFields,omitempty"`

	// TimeWindowMinutes is the time window for deduplication
	// If not provided, will use the alert period
	// +optional
	TimeWindowMinutes *int64 `json:"timeWindowMinutes,omitempty"`
}

// QueryCondition defines the query for the alert
type QueryCondition struct {
	// Type is the query type (custom, sql, promql)
	// +kubebuilder:validation:Enum=custom;sql;promql
	// +kubebuilder:default=custom
	Type string `json:"type" yaml:"type"`

	// SQL is the SQL query (used when type is sql)
	// +optional
	SQL string `json:"sql,omitempty" yaml:"sql,omitempty"`

	// PromQL is the PromQL query (used when type is promql)
	// +optional
	PromQL string `json:"promql,omitempty" yaml:"promql,omitempty"`

	// Conditions are the filter conditions (used when type is custom)
	// +optional
	Conditions *runtime.RawExtension `json:"conditions,omitempty" yaml:"conditions,omitempty"`

	// Aggregation defines aggregation settings
	// +optional
	Aggregation *Aggregation `json:"aggregation,omitempty" yaml:"aggregation,omitempty"`

	// VRLFunction is a VRL function to apply
	// +optional
	VRLFunction string `json:"vrlFunction,omitempty"`

	// SearchEventType specifies the type of search event
	// +optional
	SearchEventType string `json:"searchEventType,omitempty"`

	// PromQLCondition is additional condition for PromQL queries
	// +optional
	PromQLCondition *runtime.RawExtension `json:"promqlCondition,omitempty"`

	// MultiTimeRange allows querying multiple time ranges
	// +optional
	MultiTimeRange []TimeRangeOffset `json:"multiTimeRange,omitempty"`
}

// TimeRangeOffset defines a time range offset for multi-time-range queries
type TimeRangeOffset struct {
	// Offset is the time offset (e.g., "1h", "1d", "3h")
	// +kubebuilder:validation:Pattern="^[0-9]+(h|d|m)$"
	Offset string `json:"offset"`
}

// Aggregation defines aggregation settings for queries
type Aggregation struct {
	// GroupBy is the list of fields to group by
	// +optional
	GroupBy []string `json:"groupBy,omitempty"`

	// Function is the aggregation function (count, sum, avg, min, max)
	// +optional
	Function string `json:"function,omitempty"`

	// Having defines conditions on aggregated results
	// +optional
	Having *HavingCondition `json:"having,omitempty"`
}

// HavingCondition defines conditions on aggregated results
type HavingCondition struct {
	// Column is the column to evaluate
	Column string `json:"column"`

	// Operator is the comparison operator
	// +kubebuilder:validation:Enum=EqualTo;NotEqualTo;GreaterThan;GreaterThanEquals;LessThan;LessThanEquals
	Operator string `json:"operator"`

	// Value is the threshold value
	Value float64 `json:"value"`

	// IgnoreCase for case-insensitive comparison
	// +kubebuilder:default=false
	// +optional
	IgnoreCase bool `json:"ignoreCase,omitempty"`
}

// TriggerCondition defines when the alert should trigger
type TriggerCondition struct {
	// Frequency is how often to evaluate (value interpreted based on FrequencyType)
	// For real-time alerts, this field is ignored
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	// +optional
	Frequency int64 `json:"frequency,omitempty"`

	// FrequencyType is how the schedule is given: minutes (frequency) or cron (cron)
	// +kubebuilder:validation:Enum=minutes;cron;hours;days
	// +kubebuilder:default=minutes
	// +optional
	FrequencyType string `json:"frequencyType,omitempty"`

	// Cron is a cron expression for scheduling, used when frequencyType is cron
	// +optional
	Cron string `json:"cron,omitempty"`

	// Period is the time window to look back in minutes
	// For example, period: 5 means "check the last 5 minutes of data"
	// +optional
	Period int64 `json:"period,omitempty"`

	// Silence is the silence period in minutes after triggering
	// Prevents alert from triggering again for this many minutes
	// +optional
	Silence int64 `json:"silence,omitempty"`

	// Threshold is the number of occurrences before triggering
	// +optional
	Threshold int64 `json:"threshold,omitempty"`

	// Operator for threshold comparison (=, !=, >=, <=, >, <)
	// +kubebuilder:validation:Enum==;!=;>=;<=;>;<
	// +optional
	Operator string `json:"operator,omitempty"`

	// Timezone for scheduling (e.g., "UTC", "America/New_York")
	// +optional
	Timezone string `json:"timezone,omitempty"`

	// ToleranceInSecs is the tolerance window in seconds
	// +optional
	ToleranceInSecs *int64 `json:"toleranceInSecs,omitempty"`

	// AlignTime aligns evaluation to time boundaries
	// +kubebuilder:default=false
	// +optional
	AlignTime bool `json:"alignTime,omitempty"`
}

// OpenObserveAlertStatus defines the observed state of OpenObserveAlert
type OpenObserveAlertStatus struct {
	// Conditions represent the latest available observations of the alert's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// OpenObserveID is the ID assigned by OpenObserve
	// +optional
	OpenObserveID string `json:"openobserveId,omitempty"`

	// Organization is the organization where the alert was created
	// +optional
	Organization string `json:"organization,omitempty"`

	// AppliedOrg is the unresolved org (spec.org or the config's) the alert was last synced for
	// +optional
	AppliedOrg string `json:"appliedOrg,omitempty"`

	// FolderID is the folder ID the alert was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// LastSyncTime is when the alert was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// LastTriggeredAt is when the alert was last triggered (Unix timestamp)
	// +optional
	LastTriggeredAt *int64 `json:"lastTriggeredAt,omitempty"`

	// LastSatisfiedAt is when the condition was last satisfied (Unix timestamp)
	// +optional
	LastSatisfiedAt *int64 `json:"lastSatisfiedAt,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed alert
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// DeletionRetryCount tracks the number of deletion attempts
	// +optional
	DeletionRetryCount int `json:"deletionRetryCount,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2alert;openobservealerts
// +kubebuilder:printcolumn:name="Stream",type=string,JSONPath=`.spec.streamName`
// +kubebuilder:printcolumn:name="Enabled",type=boolean,JSONPath=`.spec.enabled`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-openobservealert,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=alerts,verbs=create;update,versions=v1alpha1,name=valert.kb.io,admissionReviewVersions=v1

// OpenObserveAlert is the Schema for the openobservealerts API
type OpenObserveAlert struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveAlertSpec   `json:"spec,omitempty"`
	Status OpenObserveAlertStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveAlertList contains a list of OpenObserveAlert
type OpenObserveAlertList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveAlert `json:"items"`
}

// DeepCopy methods
func (in *ConfigReference) DeepCopyInto(out *ConfigReference) {
	*out = *in
}

func (in *ConfigReference) DeepCopy() *ConfigReference {
	if in == nil {
		return nil
	}
	out := new(ConfigReference)
	in.DeepCopyInto(out)
	return out
}

func (in *ContextAttribute) DeepCopyInto(out *ContextAttribute) {
	*out = *in
}

func (in *ContextAttribute) DeepCopy() *ContextAttribute {
	if in == nil {
		return nil
	}
	out := new(ContextAttribute)
	in.DeepCopyInto(out)
	return out
}

func (in *Deduplication) DeepCopyInto(out *Deduplication) {
	*out = *in
	if in.FingerprintFields != nil {
		in, out := &in.FingerprintFields, &out.FingerprintFields
		*out = make([]string, len(*in))
		copy(*out, *in)
	}
	if in.TimeWindowMinutes != nil {
		in, out := &in.TimeWindowMinutes, &out.TimeWindowMinutes
		*out = new(int64)
		**out = **in
	}
}

func (in *Deduplication) DeepCopy() *Deduplication {
	if in == nil {
		return nil
	}
	out := new(Deduplication)
	in.DeepCopyInto(out)
	return out
}

func (in *QueryCondition) DeepCopyInto(out *QueryCondition) {
	*out = *in
	if in.Conditions != nil {
		in, out := &in.Conditions, &out.Conditions
		*out = new(runtime.RawExtension)
		(*in).DeepCopyInto(*out)
	}
	if in.Aggregation != nil {
		in, out := &in.Aggregation, &out.Aggregation
		*out = new(Aggregation)
		(*in).DeepCopyInto(*out)
	}
	if in.PromQLCondition != nil {
		in, out := &in.PromQLCondition, &out.PromQLCondition
		*out = new(runtime.RawExtension)
		(*in).DeepCopyInto(*out)
	}
	if in.MultiTimeRange != nil {
		in, out := &in.MultiTimeRange, &out.MultiTimeRange
		*out = make([]TimeRangeOffset, len(*in))
		copy(*out, *in)
	}
}

func (in *QueryCondition) DeepCopy() *QueryCondition {
	if in == nil {
		return nil
	}
	out := new(QueryCondition)
	in.DeepCopyInto(out)
	return out
}

func (in *Aggregation) DeepCopyInto(out *Aggregation) {
	*out = *in
	if in.GroupBy != nil {
		in, out := &in.GroupBy, &out.GroupBy
		*out = make([]string, len(*in))
		copy(*out, *in)
	}
	if in.Having != nil {
		in, out := &in.Having, &out.Having
		*out = new(HavingCondition)
		**out = **in
	}
}

func (in *Aggregation) DeepCopy() *Aggregation {
	if in == nil {
		return nil
	}
	out := new(Aggregation)
	in.DeepCopyInto(out)
	return out
}

func (in *HavingCondition) DeepCopyInto(out *HavingCondition) {
	*out = *in
}

func (in *HavingCondition) DeepCopy() *HavingCondition {
	if in == nil {
		return nil
	}
	out := new(HavingCondition)
	in.DeepCopyInto(out)
	return out
}

func (in *TimeRangeOffset) DeepCopyInto(out *TimeRangeOffset) {
	*out = *in
}

func (in *TimeRangeOffset) DeepCopy() *TimeRangeOffset {
	if in == nil {
		return nil
	}
	out := new(TimeRangeOffset)
	in.DeepCopyInto(out)
	return out
}

func (in *TriggerCondition) DeepCopyInto(out *TriggerCondition) {
	*out = *in
	if in.ToleranceInSecs != nil {
		in, out := &in.ToleranceInSecs, &out.ToleranceInSecs
		*out = new(int64)
		**out = **in
	}
}

func (in *TriggerCondition) DeepCopy() *TriggerCondition {
	if in == nil {
		return nil
	}
	out := new(TriggerCondition)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertSpec) DeepCopyInto(out *OpenObserveAlertSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	in.QueryCondition.DeepCopyInto(&out.QueryCondition)
	in.TriggerCondition.DeepCopyInto(&out.TriggerCondition)
	if in.Destinations != nil {
		in, out := &in.Destinations, &out.Destinations
		*out = make([]string, len(*in))
		copy(*out, *in)
	}
	if in.ContextAttributes != nil {
		in, out := &in.ContextAttributes, &out.ContextAttributes
		*out = make([]ContextAttribute, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if in.TzOffset != nil {
		in, out := &in.TzOffset, &out.TzOffset
		*out = new(int32)
		**out = **in
	}
	if in.Deduplication != nil {
		in, out := &in.Deduplication, &out.Deduplication
		*out = new(Deduplication)
		(*in).DeepCopyInto(*out)
	}
}

func (in *OpenObserveAlertSpec) DeepCopy() *OpenObserveAlertSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertStatus) DeepCopyInto(out *OpenObserveAlertStatus) {
	*out = *in
	if in.Conditions != nil {
		in, out := &in.Conditions, &out.Conditions
		*out = make([]metav1.Condition, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if in.LastSyncTime != nil {
		in, out := &in.LastSyncTime, &out.LastSyncTime
		*out = (*in).DeepCopy()
	}
	if in.LastTriggeredAt != nil {
		in, out := &in.LastTriggeredAt, &out.LastTriggeredAt
		*out = new(int64)
		**out = **in
	}
	if in.LastSatisfiedAt != nil {
		in, out := &in.LastSatisfiedAt, &out.LastSatisfiedAt
		*out = new(int64)
		**out = **in
	}
}

func (in *OpenObserveAlertStatus) DeepCopy() *OpenObserveAlertStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlert) DeepCopyInto(out *OpenObserveAlert) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveAlert) DeepCopy() *OpenObserveAlert {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlert)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlert) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveAlertList) DeepCopyInto(out *OpenObserveAlertList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveAlert, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObserveAlertList) DeepCopy() *OpenObserveAlertList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
