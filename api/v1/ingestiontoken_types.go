package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveIngestionTokenSpec defines the desired state of an OpenObserve org-level ingestion token
type OpenObserveIngestionTokenSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the token in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is unique in the organization and can never be reused, because OpenObserve cannot delete a token
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9_-]+$`
	Name string `json:"name"`

	// Description is set when the token is created; OpenObserve cannot change it afterwards
	// +optional
	Description string `json:"description,omitempty"`

	// Enabled lets the token authenticate ingestion
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// TokenSecretRef is the Secret the token is written to
	// +optional
	TokenSecretRef *IngestionTokenSecretRef `json:"tokenSecretRef,omitempty"`

	// Adopt takes over an existing token with the same name instead of reporting IngestionTokenExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// IngestionTokenSecretRef names the Secret an ingestion token is written to
type IngestionTokenSecretRef struct {
	// Name is a Secret in the same namespace that the operator creates and owns
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// TokenKey is the key that holds the token
	// +kubebuilder:default=token
	// +optional
	TokenKey string `json:"tokenKey,omitempty"`
}

// OpenObserveIngestionTokenStatus defines the observed state of an OpenObserve ingestion token
type OpenObserveIngestionTokenStatus struct {
	// Conditions represent the latest available observations of the token's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Organization is the organization identifier the token lives in; set once the token is created or adopted
	// +optional
	Organization string `json:"organization,omitempty"`

	// TokenSecret is the Secret the token was written to
	// +optional
	TokenSecret string `json:"tokenSecret,omitempty"`

	// IsDefault is true for the organization's built-in default token
	// +optional
	IsDefault bool `json:"isDefault,omitempty"`

	// LastSyncTime is when the token was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2ingesttoken

// OpenObserveIngestionToken is an org-level OpenObserve ingestion token whose value the operator writes to a Secret
type OpenObserveIngestionToken struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveIngestionTokenSpec   `json:"spec,omitempty"`
	Status OpenObserveIngestionTokenStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveIngestionTokenList contains a list of OpenObserveIngestionToken
type OpenObserveIngestionTokenList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveIngestionToken `json:"items"`
}

func (in *OpenObserveIngestionTokenSpec) DeepCopyInto(out *OpenObserveIngestionTokenSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Enabled = copyPtr(in.Enabled)
	out.TokenSecretRef = copyPtr(in.TokenSecretRef)
}

func (in *OpenObserveIngestionTokenSpec) DeepCopy() *OpenObserveIngestionTokenSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIngestionTokenSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIngestionTokenStatus) DeepCopyInto(out *OpenObserveIngestionTokenStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveIngestionTokenStatus) DeepCopy() *OpenObserveIngestionTokenStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIngestionTokenStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIngestionToken) DeepCopyInto(out *OpenObserveIngestionToken) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveIngestionToken) DeepCopy() *OpenObserveIngestionToken {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIngestionToken)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIngestionToken) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveIngestionTokenList) DeepCopyInto(out *OpenObserveIngestionTokenList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveIngestionToken, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveIngestionTokenList) DeepCopy() *OpenObserveIngestionTokenList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIngestionTokenList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIngestionTokenList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
