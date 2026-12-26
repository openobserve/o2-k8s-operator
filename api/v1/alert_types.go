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

	// The fields below are sent only when set; left unset, an update keeps the server's value, so settings made in
	// the UI survive. List fields are pointers so that an explicit empty list (clear) differs from unset (keep).

	// Template overrides every destination's own template for this alert
	// +optional
	Template *string `json:"template,omitempty"`

	// PendingPeriodSec is how long, in seconds, the condition must hold before the alert fires; not for real-time alerts
	// +kubebuilder:validation:Minimum=0
	// +optional
	PendingPeriodSec *int64 `json:"pendingPeriodSec,omitempty"`

	// NotifyOnRecovery sends a notification when a firing alert recovers; not for real-time alerts
	// +optional
	NotifyOnRecovery *bool `json:"notifyOnRecovery,omitempty"`

	// RecoveryDestinations receive the recovery notification instead of destinations; needs notifyOnRecovery
	// +optional
	RecoveryDestinations *[]string `json:"recoveryDestinations,omitempty"`

	// KeepFiringFor is how many seconds the condition must stay clear before the alert recovers (0 to 86400)
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	// +optional
	KeepFiringFor *int64 `json:"keepFiringFor,omitempty"`

	// SuppressRepeats notifies once per state change instead of on every firing evaluation (honoured by Enterprise)
	// +optional
	SuppressRepeats *bool `json:"suppressRepeats,omitempty"`

	// WarningDestinations receive warning-level notifications instead of destinations (OpenObserve v1.3.0-rc1+)
	// +optional
	WarningDestinations *[]string `json:"warningDestinations,omitempty"`

	// RunbookURL is an http(s) link to the runbook; "" removes it
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	RunbookURL *string `json:"runbookUrl,omitempty"`

	// Priority is the triage priority from 1 (most urgent) to 5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=5
	// +optional
	Priority *int64 `json:"priority,omitempty"`

	// Tags are selection tags such as prod or service:checkout
	// +optional
	Tags *[]string `json:"tags,omitempty"`

	// CreatesIncident routes firings through the incident system (Enterprise)
	// +optional
	CreatesIncident *bool `json:"createsIncident,omitempty"`

	// Workflows are workflow IDs triggered when the alert fires (Enterprise)
	// +optional
	Workflows *[]string `json:"workflows,omitempty"`

	// OncallTeam is the on-call team ID this alert pages; "" returns to ownership discovery (Enterprise)
	// +optional
	OncallTeam *string `json:"oncallTeam,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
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
	// Type is the query type (custom, sql, promql, slo)
	// +kubebuilder:validation:Enum=custom;sql;promql;slo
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

	// PromQLWarningValue is the warning-level value for the PromQL comparison, sharing its operator
	// +optional
	PromQLWarningValue *float64 `json:"promqlWarningValue,omitempty"`

	// PromQLRuleMode evaluates promql like a Prometheus alerting rule: every returned series fires
	// +optional
	PromQLRuleMode *bool `json:"promqlRuleMode,omitempty"`

	// PromQLMultiAlert evaluates and notifies per returned series
	// +optional
	PromQLMultiAlert *bool `json:"promqlMultiAlert,omitempty"`

	// SloCondition is what to watch on an SLO; required when type is slo
	// +optional
	SloCondition *SloCondition `json:"sloCondition,omitempty"`
}

// SloCondition fires on an SLO's error budget or burn rate instead of a query result
type SloCondition struct {
	// SloID is the OpenObserve ID of the objective to watch; set it or sloRef
	// +optional
	SloID string `json:"sloId,omitempty"`

	// SloRef is the name of an SLO resource in the same namespace whose objective to watch; set it or sloId
	// +optional
	SloRef string `json:"sloRef,omitempty"`

	// Kind is what the threshold applies to: error_budget or burn_rate
	// +kubebuilder:validation:Enum=error_budget;burn_rate
	Kind string `json:"kind"`

	// Operator compares against the thresholds: > or >=
	// +kubebuilder:validation:Enum=>;>=
	Operator string `json:"operator"`

	// Critical is the critical threshold; must be greater than zero
	Critical float64 `json:"critical"`

	// Warning is the warning threshold, sharing operator with critical
	// +optional
	Warning *float64 `json:"warning,omitempty"`

	// LongWindowSecs is the long evaluation window of a burn_rate alert
	// +optional
	LongWindowSecs *int64 `json:"longWindowSecs,omitempty"`

	// ShortWindowSecs is the short evaluation window of a burn_rate alert, required with longWindowSecs
	// +optional
	ShortWindowSecs *int64 `json:"shortWindowSecs,omitempty"`

	// MultiAlert evaluates and notifies per SLO group
	// +optional
	MultiAlert *bool `json:"multiAlert,omitempty"`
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

	// WarningValue is the warning-level threshold for the aggregate, sharing the operator and column of having
	// +optional
	WarningValue *float64 `json:"warningValue,omitempty"`

	// MultiAlert evaluates and notifies per group instead of collapsing to one result
	// +optional
	MultiAlert *bool `json:"multiAlert,omitempty"`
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

	// WarningThreshold is the warning threshold sharing operator with threshold; not on aggregation alerts
	// +optional
	WarningThreshold *int64 `json:"warningThreshold,omitempty"`

	// NotifyOnWarning controls whether a warning-level match sends a notification (server default true)
	// +optional
	NotifyOnWarning *bool `json:"notifyOnWarning,omitempty"`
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

	// Endpoint is the normalized Config endpoint of the server the alert was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// AppliedOrg is the unresolved org (spec.org or the config's) the alert was last synced for
	// +optional
	AppliedOrg string `json:"appliedOrg,omitempty"`

	// FolderID is the folder ID the alert was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// SloID is the objective queryCondition.sloCondition.sloRef resolved to at the last sync
	// +optional
	SloID string `json:"sloId,omitempty"`

	// LastSyncTime is when the alert was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// LastTriggeredAt is when the alert last fired, in Unix microseconds as the server reports it; set by status read-back
	// +optional
	LastTriggeredAt *int64 `json:"lastTriggeredAt,omitempty"`

	// LastSatisfiedAt is when the alert's condition was last met, in Unix microseconds as the server reports it; set by status read-back
	// +optional
	LastSatisfiedAt *int64 `json:"lastSatisfiedAt,omitempty"`

	// LastTriggeredTime is lastTriggeredAt as a time
	// +optional
	LastTriggeredTime *metav1.Time `json:"lastTriggeredTime,omitempty"`

	// LastSatisfiedTime is lastSatisfiedAt as a time
	// +optional
	LastSatisfiedTime *metav1.Time `json:"lastSatisfiedTime,omitempty"`

	// State is the alert's live state from its last evaluation: firing, ok, error, disabled or silenced; set by status read-back
	// +kubebuilder:validation:Enum=firing;ok;error;disabled;silenced
	// +optional
	State string `json:"state,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed alert
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// DeletionRetryCount counts the delete failures recorded on Ready, in-use refusals aside; the same failure again is not counted
	// +optional
	DeletionRetryCount int `json:"deletionRetryCount,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2alert;openobservealerts
// +kubebuilder:printcolumn:name="Stream",type=string,JSONPath=`.spec.streamName`
// +kubebuilder:printcolumn:name="Enabled",type=boolean,JSONPath=`.spec.enabled`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Last Triggered",type=date,JSONPath=`.status.lastTriggeredTime`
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
	out.PromQLWarningValue = copyPtr(in.PromQLWarningValue)
	out.PromQLRuleMode = copyPtr(in.PromQLRuleMode)
	out.PromQLMultiAlert = copyPtr(in.PromQLMultiAlert)
	out.SloCondition = in.SloCondition.DeepCopy()
}

func (in *SloCondition) DeepCopyInto(out *SloCondition) {
	*out = *in
	out.Warning = copyPtr(in.Warning)
	out.LongWindowSecs = copyPtr(in.LongWindowSecs)
	out.ShortWindowSecs = copyPtr(in.ShortWindowSecs)
	out.MultiAlert = copyPtr(in.MultiAlert)
}

func (in *SloCondition) DeepCopy() *SloCondition {
	if in == nil {
		return nil
	}
	out := new(SloCondition)
	in.DeepCopyInto(out)
	return out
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
	out.WarningValue = copyPtr(in.WarningValue)
	out.MultiAlert = copyPtr(in.MultiAlert)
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
	out.WarningThreshold = copyPtr(in.WarningThreshold)
	out.NotifyOnWarning = copyPtr(in.NotifyOnWarning)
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
	out.Template = copyPtr(in.Template)
	out.PendingPeriodSec = copyPtr(in.PendingPeriodSec)
	out.NotifyOnRecovery = copyPtr(in.NotifyOnRecovery)
	out.RecoveryDestinations = copySlicePtr(in.RecoveryDestinations)
	out.KeepFiringFor = copyPtr(in.KeepFiringFor)
	out.SuppressRepeats = copyPtr(in.SuppressRepeats)
	out.WarningDestinations = copySlicePtr(in.WarningDestinations)
	out.RunbookURL = copyPtr(in.RunbookURL)
	out.Priority = copyPtr(in.Priority)
	out.Tags = copySlicePtr(in.Tags)
	out.CreatesIncident = copyPtr(in.CreatesIncident)
	out.Workflows = copySlicePtr(in.Workflows)
	out.OncallTeam = copyPtr(in.OncallTeam)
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
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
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
	out.LastTriggeredTime = in.LastTriggeredTime.DeepCopy()
	out.LastSatisfiedTime = in.LastSatisfiedTime.DeepCopy()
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
