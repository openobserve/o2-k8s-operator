package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveSavedViewSpec defines the desired state of an OpenObserve saved view
type OpenObserveSavedViewSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the view in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the view's name, unique among the organization's views of the same type ignoring case
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// ViewType is the explorer page the view belongs to: logs, traces or metrics_explorer
	// +kubebuilder:validation:Enum=logs;traces;metrics_explorer
	// +kubebuilder:default=logs
	// +optional
	ViewType string `json:"viewType,omitempty"`

	// Data is the view's content as the UI saves it (query, time range, fields and layout)
	// +kubebuilder:validation:Required
	// +kubebuilder:pruning:PreserveUnknownFields
	Data runtime.RawExtension `json:"data"`

	// Adopt takes over an existing view with the same name and type instead of reporting SavedViewExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveSavedViewStatus defines the observed state of an OpenObserve saved view
type OpenObserveSavedViewStatus struct {
	// Conditions represent the latest available observations of the view's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ViewID is the ID OpenObserve assigned to the view
	// +optional
	ViewID string `json:"viewId,omitempty"`

	// Organization is the organization identifier the view lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// LastSyncTime is when the view was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2savedview

// OpenObserveSavedView is a saved view of the logs, traces or metrics explorer
type OpenObserveSavedView struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveSavedViewSpec   `json:"spec,omitempty"`
	Status OpenObserveSavedViewStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveSavedViewList contains a list of OpenObserveSavedView
type OpenObserveSavedViewList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveSavedView `json:"items"`
}

func (in *OpenObserveSavedViewSpec) DeepCopyInto(out *OpenObserveSavedViewSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	in.Data.DeepCopyInto(&out.Data)
}

func (in *OpenObserveSavedViewSpec) DeepCopy() *OpenObserveSavedViewSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSavedViewSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSavedViewStatus) DeepCopyInto(out *OpenObserveSavedViewStatus) {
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
}

func (in *OpenObserveSavedViewStatus) DeepCopy() *OpenObserveSavedViewStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSavedViewStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSavedView) DeepCopyInto(out *OpenObserveSavedView) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveSavedView) DeepCopy() *OpenObserveSavedView {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSavedView)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSavedView) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveSavedViewList) DeepCopyInto(out *OpenObserveSavedViewList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveSavedView, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveSavedViewList) DeepCopy() *OpenObserveSavedViewList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSavedViewList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSavedViewList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
