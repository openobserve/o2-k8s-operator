package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveIncidentIntegrationSpec defines the desired state of an OpenObserve incident integration
type OpenObserveIncidentIntegrationSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the integration in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is unique in the organization and cannot be default, the built-in integration's name
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	Name string `json:"name"`

	// SourceType is what sends to the integration: auto, grafana, alertmanager or generic
	// +kubebuilder:validation:Enum=auto;grafana;alertmanager;generic
	// +kubebuilder:default=auto
	// +optional
	SourceType string `json:"sourceType,omitempty"`

	// Config is free-form settings of the integration as a JSON object
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Config *runtime.RawExtension `json:"config,omitempty"`

	// Destinations are alert destinations notified when this source's alerts open or join an incident
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// Enabled accepts alerts
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// RotateToken issues a new token whenever it is raised; the old token stops working at once
	// +kubebuilder:validation:Minimum=0
	// +optional
	RotateToken int64 `json:"rotateToken,omitempty"`

	// TokenSecretRef is the Secret the token and the URL senders post to are written to
	// +optional
	TokenSecretRef *IncidentTokenSecretRef `json:"tokenSecretRef,omitempty"`

	// Adopt takes over an existing integration with the same name instead of reporting IncidentIntegrationExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// IncidentTokenSecretRef names the Secret an integration's token is written to
type IncidentTokenSecretRef struct {
	// Name is a Secret in the same namespace that the operator creates and owns
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// TokenKey is the key that holds the token
	// +kubebuilder:default=token
	// +optional
	TokenKey string `json:"tokenKey,omitempty"`

	// URLKey is the key that holds the path senders post to, relative to the OpenObserve endpoint
	// +kubebuilder:default=url
	// +optional
	URLKey string `json:"urlKey,omitempty"`
}

// OpenObserveIncidentIntegrationStatus defines the observed state of an OpenObserve incident integration
type OpenObserveIncidentIntegrationStatus struct {
	// Conditions represent the latest available observations of the integration's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// IntegrationID is the ID OpenObserve assigned to the integration
	// +optional
	IntegrationID string `json:"integrationId,omitempty"`

	// Organization is the organization identifier the integration lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// TokenRotation is the rotateToken value last applied
	// +optional
	TokenRotation int64 `json:"tokenRotation,omitempty"`

	// TokenSecret is the Secret the current token was written to
	// +optional
	TokenSecret string `json:"tokenSecret,omitempty"`

	// LastSyncTime is when the integration was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2incidentint

// OpenObserveIncidentIntegration is an OpenObserve Enterprise inbound alert source that opens or joins incidents
type OpenObserveIncidentIntegration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveIncidentIntegrationSpec   `json:"spec,omitempty"`
	Status OpenObserveIncidentIntegrationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveIncidentIntegrationList contains a list of OpenObserveIncidentIntegration
type OpenObserveIncidentIntegrationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveIncidentIntegration `json:"items"`
}

func (in *OpenObserveIncidentIntegrationSpec) DeepCopyInto(out *OpenObserveIncidentIntegrationSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	if in.Config != nil {
		out.Config = in.Config.DeepCopy()
	}
	out.Destinations = copySlice(in.Destinations)
	out.Enabled = copyPtr(in.Enabled)
	out.TokenSecretRef = copyPtr(in.TokenSecretRef)
}

func (in *OpenObserveIncidentIntegrationSpec) DeepCopy() *OpenObserveIncidentIntegrationSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIncidentIntegrationSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIncidentIntegrationStatus) DeepCopyInto(out *OpenObserveIncidentIntegrationStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveIncidentIntegrationStatus) DeepCopy() *OpenObserveIncidentIntegrationStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIncidentIntegrationStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIncidentIntegration) DeepCopyInto(out *OpenObserveIncidentIntegration) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveIncidentIntegration) DeepCopy() *OpenObserveIncidentIntegration {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIncidentIntegration)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIncidentIntegration) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveIncidentIntegrationList) DeepCopyInto(out *OpenObserveIncidentIntegrationList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveIncidentIntegration, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveIncidentIntegrationList) DeepCopy() *OpenObserveIncidentIntegrationList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveIncidentIntegrationList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveIncidentIntegrationList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
