package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveRegexPatternSpec defines the desired state of an OpenObserve regex pattern (sensitive data redaction)
type OpenObserveRegexPatternSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the pattern in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the pattern's name, unique in the organization, without ':'; the server cannot rename a pattern
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^[^:]+$`
	Name string `json:"name"`

	// Description is free-form text; the server cannot change it after the create
	// +optional
	Description string `json:"description,omitempty"`

	// Pattern is the regular expression in the Hyperscan (Vectorscan) dialect: no backreferences or lookaround
	// +kubebuilder:validation:MinLength=1
	Pattern string `json:"pattern"`

	// Adopt takes over an existing pattern with the same name instead of reporting RegexPatternExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveRegexPatternStatus defines the observed state of an OpenObserve regex pattern
type OpenObserveRegexPatternStatus struct {
	// Conditions represent the latest available observations of the pattern's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// PatternID is the ID OpenObserve assigned to the pattern
	// +optional
	PatternID string `json:"patternId,omitempty"`

	// Organization is the organization identifier the pattern lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// LastSyncTime is when the pattern was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2regex

// OpenObserveRegexPattern is an OpenObserve Enterprise regex pattern that StreamPatternAssociations apply to stream fields
type OpenObserveRegexPattern struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveRegexPatternSpec   `json:"spec,omitempty"`
	Status OpenObserveRegexPatternStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveRegexPatternList contains a list of OpenObserveRegexPattern
type OpenObserveRegexPatternList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveRegexPattern `json:"items"`
}

func (in *OpenObserveRegexPatternSpec) DeepCopyInto(out *OpenObserveRegexPatternSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
}

func (in *OpenObserveRegexPatternSpec) DeepCopy() *OpenObserveRegexPatternSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRegexPatternSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRegexPatternStatus) DeepCopyInto(out *OpenObserveRegexPatternStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveRegexPatternStatus) DeepCopy() *OpenObserveRegexPatternStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRegexPatternStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRegexPattern) DeepCopyInto(out *OpenObserveRegexPattern) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveRegexPattern) DeepCopy() *OpenObserveRegexPattern {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRegexPattern)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRegexPattern) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveRegexPatternList) DeepCopyInto(out *OpenObserveRegexPatternList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveRegexPattern, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveRegexPatternList) DeepCopy() *OpenObserveRegexPatternList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveRegexPatternList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveRegexPatternList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
