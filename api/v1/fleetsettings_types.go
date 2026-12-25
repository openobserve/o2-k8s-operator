package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFleetSettingsSpec defines an organization's fleet management settings; every field is written
type OpenObserveFleetSettingsSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization whose settings are managed; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// ManagementPolicy is Enforce, which writes the settings, or Observe, which only reads them and reports drift
	// +kubebuilder:validation:Enum=Enforce;Observe;DryRun
	// +kubebuilder:default=Enforce
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`

	// TargetCollectorVersion is the collector version fleets should run, as MAJOR.MINOR.PATCH; unset is the server's built-in target
	// +kubebuilder:validation:Pattern=`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`
	// +optional
	TargetCollectorVersion *string `json:"targetCollectorVersion,omitempty"`

	// RestrictedComponents are component types configurations may not use; the server ignores case and underscores
	// +optional
	RestrictedComponents []string `json:"restrictedComponents,omitempty"`

	// FleetDefaults are the settings every fleet inherits; a field left out is the server's built-in default
	// +optional
	FleetDefaults *FleetSettingsValues `json:"fleetDefaults,omitempty"`

	// ResetOnDelete writes the server defaults when the resource is deleted; false leaves the settings as they are
	// +kubebuilder:default=false
	// +optional
	ResetOnDelete bool `json:"resetOnDelete,omitempty"`
}

// FleetSettingsValues are fleet settings: an organization's defaults or one fleet's overrides
type FleetSettingsValues struct {
	// HeartbeatIntervalSecs is how often collectors send a heartbeat, 5 to 3600 seconds
	// +kubebuilder:validation:Minimum=5
	// +kubebuilder:validation:Maximum=3600
	// +optional
	HeartbeatIntervalSecs *int64 `json:"heartbeatIntervalSecs,omitempty"`

	// OfflineHeartbeats is how many missed heartbeats make a collector offline, 1 to 100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	OfflineHeartbeats *int64 `json:"offlineHeartbeats,omitempty"`

	// RetentionDays is when offline collectors are removed, 0 to 3650 days; 0 keeps them
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=3650
	// +optional
	RetentionDays *int64 `json:"retentionDays,omitempty"`

	// OfflineRatioPercent is the share of a rollout phase's collectors that may be offline before it halts, 1 to 100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	OfflineRatioPercent *int64 `json:"offlineRatioPercent,omitempty"`

	// PhaseTimeoutSecs is how long a rollout phase may take to converge, 60 to 86400 seconds
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=86400
	// +optional
	PhaseTimeoutSecs *int64 `json:"phaseTimeoutSecs,omitempty"`

	// Gate is the health gate a verified rollout runs after each phase
	// +optional
	Gate *FleetGate `json:"gate,omitempty"`
}

// FleetGate is the health gate run after each rollout phase
type FleetGate struct {
	// ObserveSecs is how long to wait after a phase before measuring, 0 to 86400 seconds
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	ObserveSecs int64 `json:"observeSecs"`

	// WindowSecs is how long to measure for, 30 to 86400 seconds
	// +kubebuilder:validation:Minimum=30
	// +kubebuilder:validation:Maximum=86400
	WindowSecs int64 `json:"windowSecs"`

	// PassPercent is the share of expected heartbeats the phase must send to pass, 1 to 100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	PassPercent int64 `json:"passPercent"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2fleetsettings

// OpenObserveFleetSettings is an organization's OpenObserve Enterprise fleet management settings, an org-wide kind
type OpenObserveFleetSettings struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFleetSettingsSpec `json:"spec,omitempty"`
	Status OrgSingletonStatus           `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFleetSettingsList contains a list of OpenObserveFleetSettings
type OpenObserveFleetSettingsList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFleetSettings `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveFleetSettings) OrgConditions() *[]metav1.Condition { return &in.Status.Conditions }

// SingletonRef returns the Config reference, the organization and the management policy.
func (in *OpenObserveFleetSettings) SingletonRef() (ConfigReference, string, string) {
	return in.Spec.ConfigRef, in.Spec.Org, in.Spec.ManagementPolicy
}

// SingletonStatus returns the status shared by organization singletons.
func (in *OpenObserveFleetSettings) SingletonStatus() *OrgSingletonStatus { return &in.Status }

func (in *FleetSettingsValues) DeepCopyInto(out *FleetSettingsValues) {
	*out = *in
	out.HeartbeatIntervalSecs = copyPtr(in.HeartbeatIntervalSecs)
	out.OfflineHeartbeats = copyPtr(in.OfflineHeartbeats)
	out.RetentionDays = copyPtr(in.RetentionDays)
	out.OfflineRatioPercent = copyPtr(in.OfflineRatioPercent)
	out.PhaseTimeoutSecs = copyPtr(in.PhaseTimeoutSecs)
	out.Gate = copyPtr(in.Gate)
}

func (in *FleetSettingsValues) DeepCopy() *FleetSettingsValues {
	if in == nil {
		return nil
	}
	out := new(FleetSettingsValues)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetSettingsSpec) DeepCopyInto(out *OpenObserveFleetSettingsSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.TargetCollectorVersion = copyPtr(in.TargetCollectorVersion)
	out.RestrictedComponents = copySlice(in.RestrictedComponents)
	out.FleetDefaults = in.FleetDefaults.DeepCopy()
}

func (in *OpenObserveFleetSettings) DeepCopyInto(out *OpenObserveFleetSettings) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveFleetSettings) DeepCopy() *OpenObserveFleetSettings {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetSettings)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetSettings) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveFleetSettingsList) DeepCopyInto(out *OpenObserveFleetSettingsList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveFleetSettings, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveFleetSettingsList) DeepCopy() *OpenObserveFleetSettingsList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetSettingsList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetSettingsList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
