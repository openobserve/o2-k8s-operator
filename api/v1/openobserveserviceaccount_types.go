package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveServiceAccountSpec defines the desired state of an OpenObserve service account
type OpenObserveServiceAccountSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the account in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Email identifies the account; OpenObserve stores it lowercased and it cannot be changed
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=254
	Email string `json:"email"`

	// FirstName is the account's display name
	// +optional
	FirstName string `json:"firstName,omitempty"`

	// LastName is the account's secondary display name
	// +optional
	LastName string `json:"lastName,omitempty"`

	// CustomRoles are OpenObserve Enterprise custom roles granted to the account; unset leaves its roles alone
	// +optional
	CustomRoles []string `json:"customRoles,omitempty"`

	// RotateToken issues a new token whenever it is raised; the old token stops working at once
	// +kubebuilder:validation:Minimum=0
	// +optional
	RotateToken int64 `json:"rotateToken,omitempty"`

	// TokenSecretRef is the Secret the account's email and token are written to; with the default keys it is a Config credentials Secret
	// +optional
	TokenSecretRef *ServiceAccountTokenSecretRef `json:"tokenSecretRef,omitempty"`

	// Adopt takes over an existing service account with the same email instead of reporting ServiceAccountExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// ServiceAccountTokenSecretRef names the Secret a service account's credentials are written to
type ServiceAccountTokenSecretRef struct {
	// Name is a Secret in the same namespace that the operator creates and owns
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// TokenKey is the key that holds the token; an OpenObserveConfig with key token reads "token"
	// +kubebuilder:default=token
	// +optional
	TokenKey string `json:"tokenKey,omitempty"`

	// UsernameKey is the key that holds the account's email; an OpenObserveConfig reads "username"
	// +kubebuilder:default=username
	// +optional
	UsernameKey string `json:"usernameKey,omitempty"`
}

// OpenObserveServiceAccountStatus defines the observed state of an OpenObserve service account
type OpenObserveServiceAccountStatus struct {
	// Conditions represent the latest available observations of the account's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Organization is the organization identifier the account lives in; set once the account is created or adopted
	// +optional
	Organization string `json:"organization,omitempty"`

	// TokenRotation is the rotateToken value last applied
	// +optional
	TokenRotation int64 `json:"tokenRotation,omitempty"`

	// TokenSecret is the Secret the current token was written to
	// +optional
	TokenSecret string `json:"tokenSecret,omitempty"`

	// LastSyncTime is when the account was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2sa

// OpenObserveServiceAccount is an OpenObserve service account whose token the operator writes to a Secret
type OpenObserveServiceAccount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveServiceAccountSpec   `json:"spec,omitempty"`
	Status OpenObserveServiceAccountStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveServiceAccountList contains a list of OpenObserveServiceAccount
type OpenObserveServiceAccountList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveServiceAccount `json:"items"`
}

func (in *OpenObserveServiceAccountSpec) DeepCopyInto(out *OpenObserveServiceAccountSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.CustomRoles = copySlice(in.CustomRoles)
	out.TokenSecretRef = copyPtr(in.TokenSecretRef)
}

func (in *OpenObserveServiceAccountSpec) DeepCopy() *OpenObserveServiceAccountSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveServiceAccountSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveServiceAccountStatus) DeepCopyInto(out *OpenObserveServiceAccountStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveServiceAccountStatus) DeepCopy() *OpenObserveServiceAccountStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveServiceAccountStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveServiceAccount) DeepCopyInto(out *OpenObserveServiceAccount) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveServiceAccount) DeepCopy() *OpenObserveServiceAccount {
	if in == nil {
		return nil
	}
	out := new(OpenObserveServiceAccount)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveServiceAccount) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveServiceAccountList) DeepCopyInto(out *OpenObserveServiceAccountList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveServiceAccount, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveServiceAccountList) DeepCopy() *OpenObserveServiceAccountList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveServiceAccountList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveServiceAccountList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
