package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFleetTokenSpec defines an enrollment token collectors join a fleet with
type OpenObserveFleetTokenSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization the token lives in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the token's name; a rotated token gets the suffix -r<rotateToken>, since a revoked token keeps its name
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=240
	Name string `json:"name"`

	// FleetRef is the name of a Fleet in the same namespace the token enrolls into
	// +optional
	FleetRef string `json:"fleetRef,omitempty"`

	// FleetID is the ID of the fleet the token enrolls into; with neither fleetRef nor fleetId it is the default fleet
	// +optional
	FleetID string `json:"fleetId,omitempty"`

	// ExpiresInDays is how many days after its creation the token stops enrolling collectors; unset never expires
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3650
	// +optional
	ExpiresInDays *int64 `json:"expiresInDays,omitempty"`

	// MaxUses is how many collectors may enroll with the token; unset is no limit
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxUses *int64 `json:"maxUses,omitempty"`

	// TokenSecretRef is the Secret the token is written to, the only place it is ever kept
	// +kubebuilder:validation:Required
	TokenSecretRef FleetTokenSecretRef `json:"tokenSecretRef"`

	// RotateToken revokes the token and issues a new one whenever it is raised
	// +kubebuilder:validation:Minimum=0
	// +optional
	RotateToken int64 `json:"rotateToken,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// FleetTokenSecretRef names the Secret an enrollment token is written to
type FleetTokenSecretRef struct {
	// Name is a Secret in the same namespace that the operator creates and owns
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// TokenKey is the key that holds the token
	// +kubebuilder:default=token
	// +optional
	TokenKey string `json:"tokenKey,omitempty"`
}

// OpenObserveFleetTokenStatus defines the observed state of an enrollment token
type OpenObserveFleetTokenStatus struct {
	// Conditions represent the latest available observations of the token's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// TokenID is the ID OpenObserve assigned to the current token
	// +optional
	TokenID string `json:"tokenId,omitempty"`

	// TokenName is the current token's name on the server
	// +optional
	TokenName string `json:"tokenName,omitempty"`

	// Prefix is the token's first characters, shown while the secret stays masked
	// +optional
	Prefix string `json:"prefix,omitempty"`

	// FleetID is the fleet the token enrolls into
	// +optional
	FleetID string `json:"fleetId,omitempty"`

	// Organization is the organization identifier the token lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// ExpiresAt is when the token expires, RFC 3339; empty never expires
	// +optional
	ExpiresAt string `json:"expiresAt,omitempty"`

	// TokenRotation is the rotateToken value last applied
	// +optional
	TokenRotation int64 `json:"tokenRotation,omitempty"`

	// TokenSecret is the Secret the current token was written to
	// +optional
	TokenSecret string `json:"tokenSecret,omitempty"`

	// LastSyncTime is when the token was last checked against OpenObserve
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
// +kubebuilder:resource:shortName=o2fleettoken

// OpenObserveFleetToken is an OpenObserve Enterprise fleet enrollment token, behind O2_ENABLE_ORG_KINDS
type OpenObserveFleetToken struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFleetTokenSpec   `json:"spec,omitempty"`
	Status OpenObserveFleetTokenStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFleetTokenList contains a list of OpenObserveFleetToken
type OpenObserveFleetTokenList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFleetToken `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveFleetToken) OrgConditions() *[]metav1.Condition { return &in.Status.Conditions }

func (in *OpenObserveFleetTokenSpec) DeepCopyInto(out *OpenObserveFleetTokenSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.ExpiresInDays = copyPtr(in.ExpiresInDays)
	out.MaxUses = copyPtr(in.MaxUses)
}

func (in *OpenObserveFleetTokenStatus) DeepCopyInto(out *OpenObserveFleetTokenStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveFleetToken) DeepCopyInto(out *OpenObserveFleetToken) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveFleetToken) DeepCopy() *OpenObserveFleetToken {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetToken)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetToken) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveFleetTokenList) DeepCopyInto(out *OpenObserveFleetTokenList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveFleetToken, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveFleetTokenList) DeepCopy() *OpenObserveFleetTokenList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetTokenList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetTokenList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
