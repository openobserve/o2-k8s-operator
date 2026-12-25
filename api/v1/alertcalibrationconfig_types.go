package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveAlertCalibrationConfigSpec defines an organization's alert calibration config; every field is written
type OpenObserveAlertCalibrationConfigSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization whose config is managed; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// ManagementPolicy is Enforce, which writes the config, or Observe, which only reads it and reports drift
	// +kubebuilder:validation:Enum=Enforce;Observe;DryRun
	// +kubebuilder:default=Enforce
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`

	// Enabled runs alert calibration for the organization
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// FrequencyMinutes is how often a run starts, from 60 to 43200 minutes
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=43200
	// +kubebuilder:default=1440
	// +optional
	FrequencyMinutes *int64 `json:"frequencyMinutes,omitempty"`

	// WindowMinutes is how much alert history a run reads, from 1 to 129600 minutes
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=129600
	// +kubebuilder:default=43200
	// +optional
	WindowMinutes *int64 `json:"windowMinutes,omitempty"`

	// ResetOnDelete writes the server defaults when the resource is deleted; false leaves the config as it is
	// +kubebuilder:default=false
	// +optional
	ResetOnDelete bool `json:"resetOnDelete,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2alertcalibration

// OpenObserveAlertCalibrationConfig is an organization's OpenObserve Enterprise alert calibration config, an org-wide kind
type OpenObserveAlertCalibrationConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveAlertCalibrationConfigSpec `json:"spec,omitempty"`
	Status OrgSingletonStatus                    `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveAlertCalibrationConfigList contains a list of OpenObserveAlertCalibrationConfig
type OpenObserveAlertCalibrationConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveAlertCalibrationConfig `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveAlertCalibrationConfig) OrgConditions() *[]metav1.Condition {
	return &in.Status.Conditions
}

// SingletonRef returns the Config reference, the organization and the management policy.
func (in *OpenObserveAlertCalibrationConfig) SingletonRef() (ConfigReference, string, string) {
	return in.Spec.ConfigRef, in.Spec.Org, in.Spec.ManagementPolicy
}

// SingletonStatus returns the status shared by organization singletons.
func (in *OpenObserveAlertCalibrationConfig) SingletonStatus() *OrgSingletonStatus { return &in.Status }

func (in *OpenObserveAlertCalibrationConfigSpec) DeepCopyInto(out *OpenObserveAlertCalibrationConfigSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Enabled = copyPtr(in.Enabled)
	out.FrequencyMinutes = copyPtr(in.FrequencyMinutes)
	out.WindowMinutes = copyPtr(in.WindowMinutes)
}

func (in *OpenObserveAlertCalibrationConfig) DeepCopyInto(out *OpenObserveAlertCalibrationConfig) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveAlertCalibrationConfig) DeepCopy() *OpenObserveAlertCalibrationConfig {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertCalibrationConfig)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertCalibrationConfig) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveAlertCalibrationConfigList) DeepCopyInto(out *OpenObserveAlertCalibrationConfigList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveAlertCalibrationConfig, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveAlertCalibrationConfigList) DeepCopy() *OpenObserveAlertCalibrationConfigList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertCalibrationConfigList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertCalibrationConfigList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
