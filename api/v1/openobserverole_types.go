package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveRoleSpec defines the desired state of an OpenObserve Enterprise custom role
type OpenObserveRoleSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the role in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is unique in the organization; OpenObserve rewrites characters outside letters, digits and underscores
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9_]+$`
	Name string `json:"name"`

	// Permissions are the grants the role holds; the operator adds the missing ones and removes the rest
	// +optional
	Permissions []RolePermission `json:"permissions,omitempty"`

	// Users are the emails assigned the role directly; when set the operator owns the list, when unset it never touches it
	// +optional
	Users *[]string `json:"users,omitempty"`

	// Adopt takes over an existing role with the same name instead of reporting RoleExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// RolePermission grants a permission on a resource type (stream) or one of its objects (stream:app_logs)
type RolePermission struct {
	// Object is a resource type, written as type or type:_all_<org>, or one object as type:name
	// +kubebuilder:validation:MinLength=1
	Object string `json:"object"`

	// Permission is AllowAll, AllowGet, AllowList, AllowPost, AllowPut or AllowDelete
	// +kubebuilder:validation:Enum=AllowAll;AllowGet;AllowList;AllowPost;AllowPut;AllowDelete
	Permission string `json:"permission"`
}

// OpenObserveRoleStatus defines the observed state of an OpenObserve custom role
type OpenObserveRoleStatus struct {
	// Conditions represent the latest available observations of the role's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Organization is the organization identifier the role lives in; set once the role is created or adopted
	// +optional
	Organization string `json:"organization,omitempty"`

	// Permissions is the number of permissions the role holds on the server
	// +optional
	Permissions int `json:"permissions,omitempty"`

	// LastSyncTime is when the role was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2role

// OpenObserveRole is an OpenObserve Enterprise custom role (needs OpenFGA on the server)
type OpenObserveRole struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveRoleSpec   `json:"spec,omitempty"`
	Status OpenObserveRoleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveRoleList contains a list of OpenObserveRole
type OpenObserveRoleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveRole `json:"items"`
}

func (in *OpenObserveRoleSpec) DeepCopyInto(out *OpenObserveRoleSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Permissions = copySlice(in.Permissions)
	out.Users = copySlicePtr(in.Users)
}

func (in *OpenObserveRoleSpec) DeepCopy() *OpenObserveRoleSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRoleSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRoleStatus) DeepCopyInto(out *OpenObserveRoleStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveRoleStatus) DeepCopy() *OpenObserveRoleStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRoleStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRole) DeepCopyInto(out *OpenObserveRole) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveRole) DeepCopy() *OpenObserveRole {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRole)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRole) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveRoleList) DeepCopyInto(out *OpenObserveRoleList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveRole, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveRoleList) DeepCopy() *OpenObserveRoleList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRoleList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRoleList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
