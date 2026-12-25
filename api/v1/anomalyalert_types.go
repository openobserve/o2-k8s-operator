package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveAnomalyAlertSpec defines the desired state of an OpenObserve anomaly alert
type OpenObserveAnomalyAlertSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the anomaly alert in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the anomaly alert's name
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// FolderID is the alerts folder ID to keep the anomaly alert in
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the alerts folder to keep the anomaly alert in, created when missing; it wins over folderId
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Description says what the anomaly alert watches
	// +optional
	Description string `json:"description,omitempty"`

	// StreamName is the stream the detector reads; it cannot change
	// +kubebuilder:validation:MinLength=1
	StreamName string `json:"streamName"`

	// StreamType is logs, metrics or traces; it cannot change
	// +kubebuilder:validation:Enum=logs;metrics;traces
	// +kubebuilder:default=logs
	// +optional
	StreamType string `json:"streamType,omitempty"`

	// Filters are row filters ANDed together; leave both filters and customSql out to read every row
	// +optional
	Filters []AnomalyFilter `json:"filters,omitempty"`

	// CustomSQL produces the series instead of filters, bucketing with histogram(_timestamp, '<histogramInterval>')
	// +optional
	CustomSQL string `json:"customSql,omitempty"`

	// DetectionFunction is the aggregate computed per bucket
	// +kubebuilder:validation:Enum=count;avg;sum;min;max;p50;p95;p99
	DetectionFunction string `json:"detectionFunction"`

	// DetectionFunctionField is the field the aggregate reads; required for every function but count
	// +optional
	DetectionFunctionField string `json:"detectionFunctionField,omitempty"`

	// HistogramInterval is the bucket width, such as 5m or 1h
	// +kubebuilder:validation:Pattern=`^[0-9]+[smhd]$`
	HistogramInterval string `json:"histogramInterval"`

	// ScheduleInterval is how often detection runs, a whole multiple of histogramInterval
	// +kubebuilder:validation:Pattern=`^[0-9]+[smhd]$`
	ScheduleInterval string `json:"scheduleInterval"`

	// DetectionWindowSeconds is the look-back of each run, at least scheduleInterval plus histogramInterval
	// +kubebuilder:validation:Minimum=1
	DetectionWindowSeconds int64 `json:"detectionWindowSeconds"`

	// TrainingWindowDays is the days of history training reads
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=28
	// +optional
	TrainingWindowDays int64 `json:"trainingWindowDays,omitempty"`

	// RetrainIntervalDays is the days between automatic retrains; 0 never retrains
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=36500
	// +kubebuilder:default=7
	// +optional
	RetrainIntervalDays *int64 `json:"retrainIntervalDays,omitempty"`

	// AlertBudgetPerDay is the target number of delivered alerts a day; conflicts with bandWidth
	// +optional
	AlertBudgetPerDay *float64 `json:"alertBudgetPerDay,omitempty"`

	// BandWidth is the band half-width in standard deviations, 1 to 10; conflicts with alertBudgetPerDay
	// +optional
	BandWidth *float64 `json:"bandWidth,omitempty"`

	// AlertDirection says which excursions are delivered: both, above or below
	// +kubebuilder:validation:Enum=both;above;below
	// +kubebuilder:default=both
	// +optional
	AlertDirection string `json:"alertDirection,omitempty"`

	// AlertWindowBuckets is the length of the alert window in buckets
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	// +optional
	AlertWindowBuckets int64 `json:"alertWindowBuckets,omitempty"`

	// AlertWindowFirePct is the percent of the window out of band that fires, above 0 and at most 100
	// +optional
	AlertWindowFirePct *float64 `json:"alertWindowFirePct,omitempty"`

	// AlertWindowRecoverPct is the out-of-band percent below which a fired alert recovers; at most alertWindowFirePct
	// +optional
	AlertWindowRecoverPct *float64 `json:"alertWindowRecoverPct,omitempty"`

	// AlertEnabled delivers detected anomalies to destinations; detection runs either way
	// +kubebuilder:default=true
	// +optional
	AlertEnabled *bool `json:"alertEnabled,omitempty"`

	// Destinations are the alert destinations notified when the alert fires
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// Enabled trains and runs the detector; a disabled one is neither trained nor evaluated
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// Owner is the email of the alert's owner; defaults to the Config's account
	// +optional
	Owner string `json:"owner,omitempty"`

	// Priority is the triage priority, 1 (most urgent) to 5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=5
	// +optional
	Priority *int64 `json:"priority,omitempty"`

	// Tags are lowercase selection tags such as prod or team:checkout
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Adopt takes over an existing anomaly alert with the same name instead of reporting AnomalyAlertExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// AnomalyFilter is one row filter of the filters query mode
type AnomalyFilter struct {
	// Field is the field to filter on
	// +kubebuilder:validation:MinLength=1
	Field string `json:"field"`

	// Operator compares the field with the value, for example =, !=, >, <, contains or in
	// +kubebuilder:validation:MinLength=1
	Operator string `json:"operator"`

	// Value is compared with the field; in and not_in take a comma-separated list
	Value string `json:"value"`
}

// OpenObserveAnomalyAlertStatus defines the observed state of an OpenObserve anomaly alert
type OpenObserveAnomalyAlertStatus struct {
	// Conditions represent the latest available observations of the anomaly alert's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// AnomalyID is the ID OpenObserve assigned to the anomaly alert
	// +optional
	AnomalyID string `json:"anomalyId,omitempty"`

	// Organization is the organization identifier the anomaly alert lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// FolderID is the alerts folder the anomaly alert was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// ScheduleInterval is the schedule last sent; the server restarts detection whenever it is sent
	// +optional
	ScheduleInterval string `json:"scheduleInterval,omitempty"`

	// IsTrained reports whether the detector has a trained model
	// +optional
	IsTrained bool `json:"isTrained,omitempty"`

	// TrainingStatus is the server's status of the detector, such as waiting, training or ready
	// +optional
	TrainingStatus string `json:"trainingStatus,omitempty"`

	// LastError is the server's last training or detection error
	// +optional
	LastError string `json:"lastError,omitempty"`

	// LastSyncTime is when the anomaly alert was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2anomaly

// OpenObserveAnomalyAlert is an OpenObserve Enterprise anomaly detection alert
type OpenObserveAnomalyAlert struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveAnomalyAlertSpec   `json:"spec,omitempty"`
	Status OpenObserveAnomalyAlertStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveAnomalyAlertList contains a list of OpenObserveAnomalyAlert
type OpenObserveAnomalyAlertList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveAnomalyAlert `json:"items"`
}

func (in *OpenObserveAnomalyAlertSpec) DeepCopyInto(out *OpenObserveAnomalyAlertSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Filters = copySlice(in.Filters)
	out.RetrainIntervalDays = copyPtr(in.RetrainIntervalDays)
	out.AlertBudgetPerDay = copyPtr(in.AlertBudgetPerDay)
	out.BandWidth = copyPtr(in.BandWidth)
	out.AlertWindowFirePct = copyPtr(in.AlertWindowFirePct)
	out.AlertWindowRecoverPct = copyPtr(in.AlertWindowRecoverPct)
	out.AlertEnabled = copyPtr(in.AlertEnabled)
	out.Destinations = copySlice(in.Destinations)
	out.Priority = copyPtr(in.Priority)
	out.Tags = copySlice(in.Tags)
}

func (in *OpenObserveAnomalyAlertSpec) DeepCopy() *OpenObserveAnomalyAlertSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAnomalyAlertSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAnomalyAlertStatus) DeepCopyInto(out *OpenObserveAnomalyAlertStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveAnomalyAlertStatus) DeepCopy() *OpenObserveAnomalyAlertStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAnomalyAlertStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAnomalyAlert) DeepCopyInto(out *OpenObserveAnomalyAlert) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveAnomalyAlert) DeepCopy() *OpenObserveAnomalyAlert {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAnomalyAlert)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAnomalyAlert) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveAnomalyAlertList) DeepCopyInto(out *OpenObserveAnomalyAlertList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveAnomalyAlert, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveAnomalyAlertList) DeepCopy() *OpenObserveAnomalyAlertList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAnomalyAlertList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAnomalyAlertList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
