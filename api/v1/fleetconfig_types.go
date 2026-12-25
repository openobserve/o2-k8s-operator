package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFleetConfigSpec defines a collector configuration whose versions the operator publishes
type OpenObserveFleetConfigSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization the configuration lives in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// ConfigID is the configuration's ID and name; defaults to the resource name and cannot change
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9-]{0,62}$`
	// +optional
	ConfigID string `json:"configId,omitempty"`

	// Description is fixed when the configuration is created and cannot change
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Description string `json:"description,omitempty"`

	// YAML is the OpenTelemetry collector configuration; a change is validated and then published as the next version
	// +kubebuilder:validation:MinLength=1
	YAML string `json:"yaml"`

	// Message is recorded on the version the next change to yaml publishes
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Message string `json:"message,omitempty"`

	// Adopt takes over an existing configuration with the same ID instead of reporting FleetConfigExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveFleetConfigStatus defines the observed state of a collector configuration
type OpenObserveFleetConfigStatus struct {
	// Conditions represent the latest available observations of the configuration's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ConfigID is the configuration's ID on the server
	// +optional
	ConfigID string `json:"configId,omitempty"`

	// Organization is the organization identifier the configuration lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// Version is the latest version the operator published
	// +optional
	Version int64 `json:"version,omitempty"`

	// YAMLHash is the sha256 of the yaml published as version
	// +optional
	YAMLHash string `json:"yamlHash,omitempty"`

	// LastSyncTime is when the configuration was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2fleetconfig

// OpenObserveFleetConfig is an OpenObserve Enterprise fleet collector configuration, behind O2_ENABLE_ORG_KINDS
type OpenObserveFleetConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFleetConfigSpec   `json:"spec,omitempty"`
	Status OpenObserveFleetConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFleetConfigList contains a list of OpenObserveFleetConfig
type OpenObserveFleetConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFleetConfig `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveFleetConfig) OrgConditions() *[]metav1.Condition { return &in.Status.Conditions }

// EffectiveConfigID is spec.configId, or the resource name when it is unset.
func (in *OpenObserveFleetConfig) EffectiveConfigID() string {
	if in.Spec.ConfigID != "" {
		return in.Spec.ConfigID
	}
	return in.Name
}

func (in *OpenObserveFleetConfigSpec) DeepCopyInto(out *OpenObserveFleetConfigSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
}

func (in *OpenObserveFleetConfigStatus) DeepCopyInto(out *OpenObserveFleetConfigStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveFleetConfig) DeepCopyInto(out *OpenObserveFleetConfig) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveFleetConfig) DeepCopy() *OpenObserveFleetConfig {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetConfig)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetConfig) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveFleetConfigList) DeepCopyInto(out *OpenObserveFleetConfigList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveFleetConfig, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveFleetConfigList) DeepCopy() *OpenObserveFleetConfigList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetConfigList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetConfigList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
