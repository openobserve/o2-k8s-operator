package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveSLOSpec defines the desired state of an OpenObserve service level objective
type OpenObserveSLOSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the SLO in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the SLO's name, unique within its folder
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// FolderID is the alerts folder ID to keep the SLO in (SLOs live in alert folders)
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the alerts folder to keep the SLO in, created when missing; it wins over folderId
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Description says what the objective covers
	// +optional
	Description string `json:"description,omitempty"`

	// Target is the objective in percent, above 0 and below 100, with at most three decimals
	Target float64 `json:"target"`

	// WindowSecs is the rolling window: 604800 (7 days), 2592000 (30 days) or 7776000 (90 days)
	// +kubebuilder:validation:Enum=604800;2592000;7776000
	WindowSecs int64 `json:"windowSecs"`

	// SliceIntervalSecs is the width of one measurement slice: 60 or 300; grouped SLOs need 300
	// +kubebuilder:validation:Enum=60;300
	// +kubebuilder:default=300
	// +optional
	SliceIntervalSecs int64 `json:"sliceIntervalSecs,omitempty"`

	// GroupBy splits the objective into one measurement per value of these columns
	// +optional
	GroupBy []string `json:"groupBy,omitempty"`

	// Tags are selection tags such as prod or team:checkout
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Enabled measures the SLO; a paused SLO keeps its definition and stops measuring
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// SLI is the service level indicator; exactly one of count, timeSlice or alert
	SLI SLOIndicator `json:"sli"`

	// Adopt takes over an existing SLO with the same name in the folder instead of reporting SLOExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// SLOIndicator is what the objective measures; exactly one field is set
type SLOIndicator struct {
	// Count is good events over total events
	// +optional
	Count *SLOCountIndicator `json:"count,omitempty"`

	// TimeSlice marks each slice good or bad by comparing an aggregate with a threshold
	// +optional
	TimeSlice *SLOTimeSliceIndicator `json:"timeSlice,omitempty"`

	// Alert counts the slices where an alert was firing as bad
	// +optional
	Alert *SLOAlertIndicator `json:"alert,omitempty"`
}

// SLOCountIndicator counts good and total events; exactly one source is set
type SLOCountIndicator struct {
	// SingleQuery counts good and total rows in one scan of one stream
	// +optional
	SingleQuery *SLOSingleQuery `json:"singleQuery,omitempty"`

	// DualQuery counts good and total with two SQL queries
	// +optional
	DualQuery *SLODualQuery `json:"dualQuery,omitempty"`

	// PromQL counts good and total with two PromQL expressions
	// +optional
	PromQL *SLOPromQLQuery `json:"promql,omitempty"`
}

// SLOSingleQuery counts the rows of one stream that match goodExpr among those that match scope
type SLOSingleQuery struct {
	// Stream is the stream to count over
	// +kubebuilder:validation:MinLength=1
	Stream string `json:"stream"`

	// StreamType is logs, metrics or traces
	// +kubebuilder:validation:Enum=logs;metrics;traces
	StreamType string `json:"streamType"`

	// Scope filters the rows that count at all; unset counts every row
	// +optional
	Scope string `json:"scope,omitempty"`

	// GoodExpr selects the good rows, for example "status < 500"
	// +kubebuilder:validation:MinLength=1
	GoodExpr string `json:"goodExpr"`
}

// SLODualQuery counts good and total with separate SQL queries
type SLODualQuery struct {
	// Good produces the numerator
	Good SLOCountQuery `json:"good"`

	// Total produces the denominator
	Total SLOCountQuery `json:"total"`
}

// SLOCountQuery is one SQL query of a dual-query count
type SLOCountQuery struct {
	// Stream is the stream the query reads
	// +kubebuilder:validation:MinLength=1
	Stream string `json:"stream"`

	// StreamType is logs, metrics or traces
	// +kubebuilder:validation:Enum=logs;metrics;traces
	StreamType string `json:"streamType"`

	// SQL selects slice_start, every groupBy column and one numeric zo_slo_value column
	// +kubebuilder:validation:MinLength=1
	SQL string `json:"sql"`
}

// SLOPromQLQuery counts with two PromQL expressions evaluated per slice
type SLOPromQLQuery struct {
	// Good produces the numerator, for example sum(increase(http_requests_total{code!~"5.."}[5m]))
	// +kubebuilder:validation:MinLength=1
	Good string `json:"good"`

	// Total produces the denominator
	// +kubebuilder:validation:MinLength=1
	Total string `json:"total"`
}

// SLOTimeSliceIndicator compares one aggregate per slice with a threshold
type SLOTimeSliceIndicator struct {
	// Stream is the stream the query reads
	// +kubebuilder:validation:MinLength=1
	Stream string `json:"stream"`

	// StreamType is logs, metrics or traces; prom_ql needs metrics
	// +kubebuilder:validation:Enum=logs;metrics;traces
	StreamType string `json:"streamType"`

	// QueryLanguage is sql or prom_ql
	// +kubebuilder:validation:Enum=sql;prom_ql
	QueryLanguage string `json:"queryLanguage"`

	// Query is the aggregate evaluated once per slice, for example avg(duration_ms)
	// +kubebuilder:validation:MinLength=1
	Query string `json:"query"`

	// Scope filters the rows the SQL aggregate reads; not for prom_ql
	// +optional
	Scope string `json:"scope,omitempty"`

	// Comparator compares the aggregate with the threshold: >, >=, < or <=
	// +kubebuilder:validation:Enum=>;>=;<;<=
	Comparator string `json:"comparator"`

	// Threshold is the value the aggregate is compared with
	Threshold float64 `json:"threshold"`

	// AbsentIsBad counts a slice the query proved empty as bad instead of a gap; ungrouped SLOs only
	// +optional
	AbsentIsBad bool `json:"absentIsBad,omitempty"`
}

// SLOAlertIndicator derives the indicator from an alert's firing state; exactly one field is set
type SLOAlertIndicator struct {
	// AlertRef is the name of an Alert resource in the same namespace
	// +optional
	AlertRef string `json:"alertRef,omitempty"`

	// AlertID is the OpenObserve ID of an alert the operator does not manage
	// +optional
	AlertID string `json:"alertId,omitempty"`
}

// OpenObserveSLOStatus defines the observed state of an OpenObserve SLO
type OpenObserveSLOStatus struct {
	// Conditions represent the latest available observations of the SLO's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// SloID is the ID OpenObserve assigned to the SLO
	// +optional
	SloID string `json:"sloId,omitempty"`

	// Organization is the organization identifier the SLO lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// FolderID is the alerts folder the SLO was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// SliType is the indicator the server stored: count, time_slice or alert
	// +optional
	SliType string `json:"sliType,omitempty"`

	// SourceAlertID is the alert an alert indicator resolved to at the last sync
	// +optional
	SourceAlertID string `json:"sourceAlertId,omitempty"`

	// DefinitionGeneration is bumped by the server on every edit that restarts measurement
	// +optional
	DefinitionGeneration int64 `json:"definitionGeneration,omitempty"`

	// LastSyncTime is when the SLO was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`

	// Attainment is the measured SLI over the window in percent, 0 to 100, rounded to three decimals; set by status read-back
	// +optional
	Attainment string `json:"attainment,omitempty"`

	// ErrorBudgetRemaining is the unspent error budget in percent, negative once overspent, rounded to three decimals
	// +optional
	ErrorBudgetRemaining string `json:"errorBudgetRemaining,omitempty"`

	// BurnRate is the current burn rate in multiples of the budget-neutral rate, rounded to three decimals
	// +optional
	BurnRate string `json:"burnRate,omitempty"`

	// MeasuredAt is when the server last measured the SLO
	// +optional
	MeasuredAt *metav1.Time `json:"measuredAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2slo

// OpenObserveSLO is a service level objective measured by OpenObserve
type OpenObserveSLO struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveSLOSpec   `json:"spec,omitempty"`
	Status OpenObserveSLOStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveSLOList contains a list of OpenObserveSLO
type OpenObserveSLOList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveSLO `json:"items"`
}

func (in *OpenObserveSLOSpec) DeepCopyInto(out *OpenObserveSLOSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.GroupBy = copySlice(in.GroupBy)
	out.Tags = copySlice(in.Tags)
	in.SLI.DeepCopyInto(&out.SLI)
}

func (in *OpenObserveSLOSpec) DeepCopy() *OpenObserveSLOSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSLOSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *SLOIndicator) DeepCopyInto(out *SLOIndicator) {
	*out = *in
	if in.Count != nil {
		out.Count = new(SLOCountIndicator)
		out.Count.SingleQuery = copyPtr(in.Count.SingleQuery)
		out.Count.DualQuery = copyPtr(in.Count.DualQuery)
		out.Count.PromQL = copyPtr(in.Count.PromQL)
	}
	out.TimeSlice = copyPtr(in.TimeSlice)
	out.Alert = copyPtr(in.Alert)
}

func (in *SLOIndicator) DeepCopy() *SLOIndicator {
	if in == nil {
		return nil
	}
	out := new(SLOIndicator)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSLOStatus) DeepCopyInto(out *OpenObserveSLOStatus) {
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
	out.MeasuredAt = in.MeasuredAt.DeepCopy()
}

func (in *OpenObserveSLOStatus) DeepCopy() *OpenObserveSLOStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSLOStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSLO) DeepCopyInto(out *OpenObserveSLO) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveSLO) DeepCopy() *OpenObserveSLO {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSLO)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSLO) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveSLOList) DeepCopyInto(out *OpenObserveSLOList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveSLO, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveSLOList) DeepCopy() *OpenObserveSLOList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSLOList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSLOList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
