package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveDowntimeSpec defines the desired state of an OpenObserve downtime (maintenance window)
type OpenObserveDowntimeSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the downtime in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is shown in the downtime list and on the banner
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// FolderID is the downtimes folder ID to keep the downtime in
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the downtimes folder to keep the downtime in, created when missing; it wins over folderId
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Reason says why the downtime exists
	// +kubebuilder:validation:MaxLength=1000
	// +optional
	Reason string `json:"reason,omitempty"`

	// Condition narrows every target but synthetics by dimension: a pair or a group of pairs
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Condition *runtime.RawExtension `json:"condition,omitempty"`

	// Targets are the modules the downtime covers, one per module
	// +kubebuilder:validation:MinItems=1
	Targets []DowntimeTarget `json:"targets"`

	// Schedule is when the downtime applies
	Schedule DowntimeSchedule `json:"schedule"`

	// ShowBanner shows a banner to everyone in the organization while a window is active
	// +kubebuilder:default=true
	// +optional
	ShowBanner *bool `json:"showBanner,omitempty"`

	// Notifications announces the downtime's events to alert destinations
	// +optional
	Notifications *DowntimeNotifications `json:"notifications,omitempty"`

	// Adopt takes over an existing downtime with the same name in the folder instead of reporting DowntimeExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// DowntimeTarget is one module a downtime covers; each field set narrows it
type DowntimeTarget struct {
	// Module is alerts, anomaly_detections, synthetics or slos
	// +kubebuilder:validation:Enum=alerts;anomaly_detections;synthetics;slos
	Module string `json:"module"`

	// FolderIDs are the module's folders to cover; with folderNames unset and this empty every folder is covered
	// +kubebuilder:validation:MaxItems=50
	// +optional
	FolderIDs []string `json:"folderIds,omitempty"`

	// FolderNames are folders of the module looked up by name; each must exist
	// +kubebuilder:validation:MaxItems=50
	// +optional
	FolderNames []string `json:"folderNames,omitempty"`

	// IDs are the items to cover: alert, anomaly detection, synthetic check or SLO IDs
	// +kubebuilder:validation:MaxItems=200
	// +optional
	IDs []string `json:"ids,omitempty"`

	// AlertRefs are Alert resources in the same namespace to cover; alerts module only
	// +kubebuilder:validation:MaxItems=200
	// +optional
	AlertRefs []string `json:"alertRefs,omitempty"`

	// Tags narrow alerts and synthetic checks to those carrying every tag, in lowercase
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Tags []string `json:"tags,omitempty"`

	// SloMode says how the window counts toward an SLO: exclude or count_as_good; slos module only
	// +kubebuilder:validation:Enum=exclude;count_as_good
	// +optional
	SloMode string `json:"sloMode,omitempty"`

	// IncidentMode says what a muted firing does to incidents: muted or none; alerts module only
	// +kubebuilder:validation:Enum=muted;none
	// +optional
	IncidentMode string `json:"incidentMode,omitempty"`
}

// DowntimeSchedule is when a downtime applies
type DowntimeSchedule struct {
	// Repeat is none (one-time), daily or weekly
	// +kubebuilder:validation:Enum=none;daily;weekly
	// +kubebuilder:default=none
	// +optional
	Repeat string `json:"repeat,omitempty"`

	// StartsAt is the start as an RFC 3339 time; for a recurring downtime the first day it applies from
	// +kubebuilder:validation:Format=date-time
	StartsAt string `json:"startsAt"`

	// EndsAt is the end of a one-time window, or the last day a recurring downtime applies
	// +kubebuilder:validation:Format=date-time
	// +optional
	EndsAt string `json:"endsAt,omitempty"`

	// Timezone is the IANA timezone of startTimeLocal and of a recurring downtime's days
	// +kubebuilder:default=UTC
	// +optional
	Timezone string `json:"timezone,omitempty"`

	// StartTimeLocal is when each recurring window starts, as HH:MM in timezone
	// +kubebuilder:validation:Pattern=`^([01][0-9]|2[0-3]):[0-5][0-9]$`
	// +optional
	StartTimeLocal string `json:"startTimeLocal,omitempty"`

	// DurationSecs is how long each recurring window lasts, 60 seconds to 7 days
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=604800
	// +optional
	DurationSecs int64 `json:"durationSecs,omitempty"`

	// Weekdays are the days a weekly window starts, 1 (Monday) to 7 (Sunday)
	// +optional
	Weekdays []int64 `json:"weekdays,omitempty"`
}

// DowntimeNotifications announces a downtime's events to alert destinations
type DowntimeNotifications struct {
	// Destinations are the alert destinations to notify
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=10
	Destinations []string `json:"destinations"`

	// Events are the events to announce: started, ending_soon, ended, cancelled and extended
	// +kubebuilder:validation:MinItems=1
	Events []string `json:"events"`

	// EndingSoonLeadSecs is how long before the end ending_soon is sent
	// +kubebuilder:default=600
	// +optional
	EndingSoonLeadSecs int64 `json:"endingSoonLeadSecs,omitempty"`
}

// OpenObserveDowntimeStatus defines the observed state of an OpenObserve downtime
type OpenObserveDowntimeStatus struct {
	// Conditions represent the latest available observations of the downtime's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// DowntimeID is the ID OpenObserve assigned to the downtime
	// +optional
	DowntimeID string `json:"downtimeId,omitempty"`

	// Organization is the organization identifier the downtime lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// FolderID is the downtimes folder the downtime was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// State is the server's state of the downtime: scheduled, active, ended, cancelled or ended_early
	// +optional
	State string `json:"state,omitempty"`

	// LastSyncTime is when the downtime was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2downtime

// OpenObserveDowntime is an OpenObserve Enterprise maintenance window that mutes alerts, anomaly detections and synthetics
type OpenObserveDowntime struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveDowntimeSpec   `json:"spec,omitempty"`
	Status OpenObserveDowntimeStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveDowntimeList contains a list of OpenObserveDowntime
type OpenObserveDowntimeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveDowntime `json:"items"`
}

func (in *OpenObserveDowntimeSpec) DeepCopyInto(out *OpenObserveDowntimeSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	if in.Condition != nil {
		out.Condition = in.Condition.DeepCopy()
	}
	if in.Targets != nil {
		out.Targets = make([]DowntimeTarget, len(in.Targets))
		for i := range in.Targets {
			in.Targets[i].DeepCopyInto(&out.Targets[i])
		}
	}
	out.Schedule.Weekdays = copySlice(in.Schedule.Weekdays)
	out.ShowBanner = copyPtr(in.ShowBanner)
	if in.Notifications != nil {
		n := *in.Notifications
		n.Destinations = copySlice(in.Notifications.Destinations)
		n.Events = copySlice(in.Notifications.Events)
		out.Notifications = &n
	}
}

func (in *OpenObserveDowntimeSpec) DeepCopy() *OpenObserveDowntimeSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDowntimeSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *DowntimeTarget) DeepCopyInto(out *DowntimeTarget) {
	*out = *in
	out.FolderIDs = copySlice(in.FolderIDs)
	out.FolderNames = copySlice(in.FolderNames)
	out.IDs = copySlice(in.IDs)
	out.AlertRefs = copySlice(in.AlertRefs)
	out.Tags = copySlice(in.Tags)
}

func (in *OpenObserveDowntimeStatus) DeepCopyInto(out *OpenObserveDowntimeStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveDowntimeStatus) DeepCopy() *OpenObserveDowntimeStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDowntimeStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDowntime) DeepCopyInto(out *OpenObserveDowntime) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveDowntime) DeepCopy() *OpenObserveDowntime {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDowntime)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDowntime) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveDowntimeList) DeepCopyInto(out *OpenObserveDowntimeList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveDowntime, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveDowntimeList) DeepCopy() *OpenObserveDowntimeList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDowntimeList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDowntimeList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
