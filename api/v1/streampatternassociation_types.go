package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveStreamPatternAssociationSpec applies a regex pattern to one field of a stream
type OpenObserveStreamPatternAssociationSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization of the stream; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// StreamName is the stream whose field the pattern applies to; the stream must exist
	// +kubebuilder:validation:MinLength=1
	StreamName string `json:"streamName"`

	// StreamType is logs, metrics or traces
	// +kubebuilder:validation:Enum=logs;metrics;traces
	// +kubebuilder:default=logs
	// +optional
	StreamType string `json:"streamType,omitempty"`

	// Field is the stream field the pattern scans
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Field string `json:"field"`

	// PatternRef is the name of a RegexPattern resource in the same namespace
	// +optional
	PatternRef string `json:"patternRef,omitempty"`

	// PatternID is the OpenObserve ID of a pattern the operator does not manage
	// +optional
	PatternID string `json:"patternId,omitempty"`

	// Policy is what happens to matching text: Redact, Hash, DropField or Detect
	// +kubebuilder:validation:Enum=Redact;Hash;DropField;Detect
	Policy string `json:"policy"`

	// ApplyAt is when the policy applies: AtIngestion, AtSearch or Both
	// +kubebuilder:validation:Enum=AtIngestion;AtSearch;Both
	// +kubebuilder:default=AtIngestion
	// +optional
	ApplyAt string `json:"applyAt,omitempty"`

	// Adopt takes over the same association made outside Kubernetes instead of reporting AssociationExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveStreamPatternAssociationStatus defines the observed state of a stream pattern association
type OpenObserveStreamPatternAssociationStatus struct {
	// Conditions represent the latest available observations of the association's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Organization is the organization identifier the stream lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// StreamName is the stream the association was last written to
	// +optional
	StreamName string `json:"streamName,omitempty"`

	// StreamType is the type of that stream
	// +optional
	StreamType string `json:"streamType,omitempty"`

	// Field is the field the association was last written for
	// +optional
	Field string `json:"field,omitempty"`

	// PatternID is the pattern the association last applied
	// +optional
	PatternID string `json:"patternId,omitempty"`

	// PatternName is the applied pattern's name, as the server reports it
	// +optional
	PatternName string `json:"patternName,omitempty"`

	// LastSyncTime is when the association was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2patternassoc

// OpenObserveStreamPatternAssociation applies an OpenObserve Enterprise regex pattern to one stream field
type OpenObserveStreamPatternAssociation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveStreamPatternAssociationSpec   `json:"spec,omitempty"`
	Status OpenObserveStreamPatternAssociationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveStreamPatternAssociationList contains a list of OpenObserveStreamPatternAssociation
type OpenObserveStreamPatternAssociationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveStreamPatternAssociation `json:"items"`
}

func (in *OpenObserveStreamPatternAssociationSpec) DeepCopyInto(out *OpenObserveStreamPatternAssociationSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
}

func (in *OpenObserveStreamPatternAssociationSpec) DeepCopy() *OpenObserveStreamPatternAssociationSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamPatternAssociationSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamPatternAssociationStatus) DeepCopyInto(out *OpenObserveStreamPatternAssociationStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveStreamPatternAssociationStatus) DeepCopy() *OpenObserveStreamPatternAssociationStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamPatternAssociationStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamPatternAssociation) DeepCopyInto(out *OpenObserveStreamPatternAssociation) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveStreamPatternAssociation) DeepCopy() *OpenObserveStreamPatternAssociation {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamPatternAssociation)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamPatternAssociation) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveStreamPatternAssociationList) DeepCopyInto(out *OpenObserveStreamPatternAssociationList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveStreamPatternAssociation, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveStreamPatternAssociationList) DeepCopy() *OpenObserveStreamPatternAssociationList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStreamPatternAssociationList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStreamPatternAssociationList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
