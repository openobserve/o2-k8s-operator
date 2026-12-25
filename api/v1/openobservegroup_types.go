package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveGroupSpec defines the desired state of an OpenObserve Enterprise user group
type OpenObserveGroupSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the group in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is unique in the organization; OpenObserve rewrites characters outside letters, digits and underscores
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9_]+$`
	Name string `json:"name"`

	// Users are the member emails; when set the operator owns the list, when unset it never touches it
	// +optional
	Users *[]string `json:"users,omitempty"`

	// Roles are custom role names granted to every member; with roleRefs they are the whole list the group holds
	// +optional
	Roles []string `json:"roles,omitempty"`

	// RoleRefs are names of OpenObserveRole resources in the same namespace whose roles the group holds
	// +optional
	RoleRefs []string `json:"roleRefs,omitempty"`

	// Adopt takes over an existing group with the same name instead of reporting GroupExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveGroupStatus defines the observed state of an OpenObserve user group
type OpenObserveGroupStatus struct {
	// Conditions represent the latest available observations of the group's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Organization is the organization identifier the group lives in; set once the group is created or adopted
	// +optional
	Organization string `json:"organization,omitempty"`

	// ResolvedRoles are the role names the group holds: roles plus the roles roleRefs resolved to
	// +optional
	ResolvedRoles []string `json:"resolvedRoles,omitempty"`

	// LastSyncTime is when the group was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2group

// OpenObserveGroup is an OpenObserve Enterprise user group (needs OpenFGA on the server)
type OpenObserveGroup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveGroupSpec   `json:"spec,omitempty"`
	Status OpenObserveGroupStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveGroupList contains a list of OpenObserveGroup
type OpenObserveGroupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveGroup `json:"items"`
}

func (in *OpenObserveGroupSpec) DeepCopyInto(out *OpenObserveGroupSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Users = copySlicePtr(in.Users)
	out.Roles = copySlice(in.Roles)
	out.RoleRefs = copySlice(in.RoleRefs)
}

func (in *OpenObserveGroupSpec) DeepCopy() *OpenObserveGroupSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveGroupSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveGroupStatus) DeepCopyInto(out *OpenObserveGroupStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	out.ResolvedRoles = copySlice(in.ResolvedRoles)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveGroupStatus) DeepCopy() *OpenObserveGroupStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveGroupStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveGroup) DeepCopyInto(out *OpenObserveGroup) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveGroup) DeepCopy() *OpenObserveGroup {
	if in == nil {
		return nil
	}
	out := new(OpenObserveGroup)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveGroup) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveGroupList) DeepCopyInto(out *OpenObserveGroupList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveGroup, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveGroupList) DeepCopy() *OpenObserveGroupList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveGroupList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveGroupList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
