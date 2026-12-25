package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFleetSpec defines a fleet of OpenTelemetry collectors
type OpenObserveFleetSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization the fleet lives in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the fleet's name, unique in the organization; default is the built-in fleet's
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// Settings override the organization's fleet defaults; a field left out inherits the default
	// +optional
	Settings *FleetSettingsValues `json:"settings,omitempty"`

	// FleetConfigRef is the name of a FleetConfig in the same namespace whose version the fleet runs
	// +optional
	FleetConfigRef string `json:"fleetConfigRef,omitempty"`

	// ConfigID is the ID of a collector configuration the fleet runs, instead of fleetConfigRef
	// +optional
	ConfigID string `json:"configId,omitempty"`

	// ConfigVersion is the configuration version the fleet runs; unset is the latest version the operator knows
	// +kubebuilder:validation:Minimum=1
	// +optional
	ConfigVersion *int64 `json:"configVersion,omitempty"`

	// Adopt takes over an existing fleet with the same name instead of reporting FleetExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveFleetStatus defines the observed state of a fleet
type OpenObserveFleetStatus struct {
	// Conditions represent the latest available observations of the fleet's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// FleetID is the ID OpenObserve assigned to the fleet
	// +optional
	FleetID string `json:"fleetId,omitempty"`

	// Organization is the organization identifier the fleet lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// DesiredConfig is the configuration the fleet was last set to run
	// +optional
	DesiredConfig string `json:"desiredConfig,omitempty"`

	// DesiredVersion is the configuration version the fleet was last set to run
	// +optional
	DesiredVersion int64 `json:"desiredVersion,omitempty"`

	// LastSyncTime is when the fleet was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2fleet

// OpenObserveFleet is an OpenObserve Enterprise fleet of OpenTelemetry collectors, behind O2_ENABLE_ORG_KINDS
type OpenObserveFleet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFleetSpec   `json:"spec,omitempty"`
	Status OpenObserveFleetStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFleetList contains a list of OpenObserveFleet
type OpenObserveFleetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFleet `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveFleet) OrgConditions() *[]metav1.Condition { return &in.Status.Conditions }

func (in *OpenObserveFleetSpec) DeepCopyInto(out *OpenObserveFleetSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Settings = in.Settings.DeepCopy()
	out.ConfigVersion = copyPtr(in.ConfigVersion)
}

func (in *OpenObserveFleetStatus) DeepCopyInto(out *OpenObserveFleetStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveFleet) DeepCopyInto(out *OpenObserveFleet) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveFleet) DeepCopy() *OpenObserveFleet {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleet)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleet) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveFleetList) DeepCopyInto(out *OpenObserveFleetList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveFleet, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveFleetList) DeepCopy() *OpenObserveFleetList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFleetList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveFleetList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
