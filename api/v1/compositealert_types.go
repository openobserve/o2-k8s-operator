package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveCompositeAlertSpec defines the desired state of an OpenObserve composite alert
type OpenObserveCompositeAlertSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the composite in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the composite's name, unique within its folder
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_-]+$"
	Name string `json:"name"`

	// FolderID is the alerts folder ID to keep the composite in
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the alerts folder to keep the composite in, created when missing; it wins over folderId
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Expression combines the children by key, for example "{errors} && ({latency} || {saturation})"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	Expression string `json:"expression"`

	// Children are the alerts the expression refers to, between 2 and 10
	// +kubebuilder:validation:MinItems=2
	// +kubebuilder:validation:MaxItems=10
	Children []CompositeAlertChild `json:"children"`

	// WarningCountsAsFiring makes a child at warning severity count as true (default true)
	// +optional
	WarningCountsAsFiring *bool `json:"warningCountsAsFiring,omitempty"`

	// StaleChildPolicy is what a child whose state went stale contributes
	// +kubebuilder:validation:Enum=use_last_state;treat_as_false;treat_as_true
	// +kubebuilder:default=use_last_state
	// +optional
	StaleChildPolicy string `json:"staleChildPolicy,omitempty"`

	// Enabled evaluates the composite; a disabled composite never fires
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// Description says what the composite watches for
	// +optional
	Description string `json:"description,omitempty"`

	// Destinations are the alert destinations notified when the composite fires
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// Template overrides every destination's own template
	// +optional
	Template string `json:"template,omitempty"`

	// ContextAttributes are extra key/value pairs for the notification template
	// +optional
	ContextAttributes map[string]string `json:"contextAttributes,omitempty"`

	// Silence is how many minutes the composite stays quiet after firing
	// +kubebuilder:validation:Minimum=0
	// +optional
	Silence int64 `json:"silence,omitempty"`

	// PendingPeriodSec is how long, in seconds, the expression must stay true before the composite fires
	// +kubebuilder:validation:Minimum=0
	// +optional
	PendingPeriodSec int64 `json:"pendingPeriodSec,omitempty"`

	// Priority is the triage priority from 1 (most urgent) to 5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=5
	// +optional
	Priority *int64 `json:"priority,omitempty"`

	// Tags are selection tags such as prod or service:checkout
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Adopt takes over an existing composite with the same name in the folder instead of reporting CompositeAlertExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// CompositeAlertChild is one alert a composite expression refers to
type CompositeAlertChild struct {
	// Name is the key the expression uses for this child; defaults to alertRef, then alertId
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_.-]+$"
	// +optional
	Name string `json:"name,omitempty"`

	// AlertRef is the name of an Alert resource in the same namespace; its OpenObserve ID is used
	// +optional
	AlertRef string `json:"alertRef,omitempty"`

	// AlertID is the OpenObserve ID of an alert the operator does not manage
	// +optional
	AlertID string `json:"alertId,omitempty"`
}

// Key is the name the expression uses for the child.
func (c CompositeAlertChild) Key() string {
	switch {
	case c.Name != "":
		return c.Name
	case c.AlertRef != "":
		return c.AlertRef
	default:
		return c.AlertID
	}
}

// OpenObserveCompositeAlertStatus defines the observed state of an OpenObserve composite alert
type OpenObserveCompositeAlertStatus struct {
	// Conditions represent the latest available observations of the composite's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// AlertID is the ID OpenObserve assigned to the composite
	// +optional
	AlertID string `json:"alertId,omitempty"`

	// Organization is the organization identifier the composite lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// FolderID is the folder the composite was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// Expression is the expression as the server stored it, with alert IDs in place of the keys
	// +optional
	Expression string `json:"expression,omitempty"`

	// Children are the alert IDs the keys resolved to at the last sync
	// +optional
	Children []CompositeAlertChildStatus `json:"children,omitempty"`

	// LastSyncTime is when the composite was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// CompositeAlertChildStatus is what one child key resolved to
type CompositeAlertChildStatus struct {
	// Name is the child's key in the expression
	Name string `json:"name"`

	// AlertRef is the Alert resource the key named, if any
	// +optional
	AlertRef string `json:"alertRef,omitempty"`

	// AlertID is the OpenObserve alert ID the key resolved to
	AlertID string `json:"alertId"`

	// AlertName is the child's name on the server, when the server reported it
	// +optional
	AlertName string `json:"alertName,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2composite

// OpenObserveCompositeAlert is an alert that fires on a boolean expression over the states of other alerts
type OpenObserveCompositeAlert struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveCompositeAlertSpec   `json:"spec,omitempty"`
	Status OpenObserveCompositeAlertStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveCompositeAlertList contains a list of OpenObserveCompositeAlert
type OpenObserveCompositeAlertList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveCompositeAlert `json:"items"`
}

func (in *OpenObserveCompositeAlertSpec) DeepCopyInto(out *OpenObserveCompositeAlertSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Children = copySlice(in.Children)
	out.WarningCountsAsFiring = copyPtr(in.WarningCountsAsFiring)
	out.Destinations = copySlice(in.Destinations)
	if in.ContextAttributes != nil {
		out.ContextAttributes = make(map[string]string, len(in.ContextAttributes))
		for k, v := range in.ContextAttributes {
			out.ContextAttributes[k] = v
		}
	}
	out.Priority = copyPtr(in.Priority)
	out.Tags = copySlice(in.Tags)
}

func (in *OpenObserveCompositeAlertSpec) DeepCopy() *OpenObserveCompositeAlertSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveCompositeAlertSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveCompositeAlertStatus) DeepCopyInto(out *OpenObserveCompositeAlertStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	if in.Conditions != nil {
		out.Conditions = make([]metav1.Condition, len(in.Conditions))
		for i := range in.Conditions {
			in.Conditions[i].DeepCopyInto(&out.Conditions[i])
		}
	}
	out.Children = copySlice(in.Children)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveCompositeAlertStatus) DeepCopy() *OpenObserveCompositeAlertStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveCompositeAlertStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveCompositeAlert) DeepCopyInto(out *OpenObserveCompositeAlert) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveCompositeAlert) DeepCopy() *OpenObserveCompositeAlert {
	if in == nil {
		return nil
	}
	out := new(OpenObserveCompositeAlert)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveCompositeAlert) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveCompositeAlertList) DeepCopyInto(out *OpenObserveCompositeAlertList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveCompositeAlert, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveCompositeAlertList) DeepCopy() *OpenObserveCompositeAlertList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveCompositeAlertList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveCompositeAlertList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
