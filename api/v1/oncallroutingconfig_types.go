package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveOncallRoutingConfigSpec defines an organization's default on-call team; set exactly one of the team fields
type OpenObserveOncallRoutingConfigSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization whose routing is managed; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// ManagementPolicy is Enforce, which sets the default team, or Observe, which only reads it and reports drift
	// +kubebuilder:validation:Enum=Enforce;Observe;DryRun
	// +kubebuilder:default=Enforce
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`

	// DefaultTeamRef is the name of an OncallTeam in the same namespace, resolved to its team ID
	// +optional
	DefaultTeamRef string `json:"defaultTeamRef,omitempty"`

	// DefaultTeamID is the ID of a team of the organization
	// +optional
	DefaultTeamID string `json:"defaultTeamId,omitempty"`

	// DefaultTeamName is the name of a team of the organization, resolved through the team list
	// +optional
	DefaultTeamName string `json:"defaultTeamName,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2oncallrouting

// OpenObserveOncallRoutingConfig is an organization's OpenObserve Enterprise on-call routing config, an org-wide kind
type OpenObserveOncallRoutingConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveOncallRoutingConfigSpec `json:"spec,omitempty"`
	Status OrgSingletonStatus                 `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveOncallRoutingConfigList contains a list of OpenObserveOncallRoutingConfig
type OpenObserveOncallRoutingConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveOncallRoutingConfig `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveOncallRoutingConfig) OrgConditions() *[]metav1.Condition {
	return &in.Status.Conditions
}

// SingletonRef returns the Config reference, the organization and the management policy.
func (in *OpenObserveOncallRoutingConfig) SingletonRef() (ConfigReference, string, string) {
	return in.Spec.ConfigRef, in.Spec.Org, in.Spec.ManagementPolicy
}

// SingletonStatus returns the status shared by organization singletons.
func (in *OpenObserveOncallRoutingConfig) SingletonStatus() *OrgSingletonStatus { return &in.Status }

func (in *OpenObserveOncallRoutingConfigSpec) DeepCopyInto(out *OpenObserveOncallRoutingConfigSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
}

func (in *OpenObserveOncallRoutingConfig) DeepCopyInto(out *OpenObserveOncallRoutingConfig) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveOncallRoutingConfig) DeepCopy() *OpenObserveOncallRoutingConfig {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallRoutingConfig)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallRoutingConfig) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveOncallRoutingConfigList) DeepCopyInto(out *OpenObserveOncallRoutingConfigList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveOncallRoutingConfig, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveOncallRoutingConfigList) DeepCopy() *OpenObserveOncallRoutingConfigList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallRoutingConfigList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallRoutingConfigList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
