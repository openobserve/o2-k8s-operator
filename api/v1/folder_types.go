package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFolderSpec defines the desired state of an OpenObserve folder
type OpenObserveFolderSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the folder in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Type is what the folder holds: dashboards, alerts, reports, synthetics or downtimes
	// +kubebuilder:validation:Enum=dashboards;alerts;reports;synthetics;downtimes
	Type string `json:"type"`

	// Name is the folder's name in OpenObserve; changing it renames the folder
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Description of the folder
	// +optional
	Description string `json:"description,omitempty"`

	// Icon is a Unicode emoji or an OpenObserve icon reference such as o2:redis; "" removes it, unset keeps the server's
	// +optional
	Icon *string `json:"icon,omitempty"`

	// Adopt takes over an existing folder with the same name and type instead of reporting a conflict
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveFolderStatus defines the observed state of an OpenObserve folder
type OpenObserveFolderStatus struct {
	// Conditions represent the latest available observations of the folder's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// FolderID is the ID OpenObserve assigned to the folder
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// Organization is the organization identifier the folder lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// LastSyncTime is when the folder was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2folder

// OpenObserveFolder is a folder of dashboards, alerts, reports, synthetics or downtimes
type OpenObserveFolder struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFolderSpec   `json:"spec,omitempty"`
	Status OpenObserveFolderStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFolderList contains a list of OpenObserveFolder
type OpenObserveFolderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFolder `json:"items"`
}

func (in *OpenObserveFolderSpec) DeepCopyInto(out *OpenObserveFolderSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Icon = copyPtr(in.Icon)
}

func (in *OpenObserveFolderSpec) DeepCopy() *OpenObserveFolderSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFolderSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFolderStatus) DeepCopyInto(out *OpenObserveFolderStatus) {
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

func (in *OpenObserveFolderStatus) DeepCopy() *OpenObserveFolderStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFolderStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFolder) DeepCopyInto(out *OpenObserveFolder) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveFolder) DeepCopy() *OpenObserveFolder {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFolder)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFolder) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveFolderList) DeepCopyInto(out *OpenObserveFolderList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveFolder, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveFolderList) DeepCopy() *OpenObserveFolderList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFolderList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFolderList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
