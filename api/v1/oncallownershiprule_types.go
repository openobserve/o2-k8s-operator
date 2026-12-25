package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveOncallOwnershipRuleSpec is an on-call team's claim on a path of identity dimensions
type OpenObserveOncallOwnershipRuleSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization of the team; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// TeamRef is the name of an OncallTeam resource in the same namespace
	// +optional
	TeamRef string `json:"teamRef,omitempty"`

	// TeamID is the OpenObserve ID of a team the operator does not manage
	// +optional
	TeamID string `json:"teamId,omitempty"`

	// Dimensions must all match, keyed by dimension name such as service; a value may end in * to claim a prefix
	// +kubebuilder:validation:MinProperties=1
	Dimensions map[string]string `json:"dimensions"`

	// Adopt takes over an existing rule with the same dimensions instead of reporting OwnershipRuleExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveOncallOwnershipRuleStatus defines the observed state of an on-call ownership rule
type OpenObserveOncallOwnershipRuleStatus struct {
	// Conditions represent the latest available observations of the rule's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// RuleID is the ID OpenObserve assigned to the rule
	// +optional
	RuleID string `json:"ruleId,omitempty"`

	// TeamID is the team the rule was last synced for
	// +optional
	TeamID string `json:"teamId,omitempty"`

	// Organization is the organization identifier the rule lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// LastSyncTime is when the rule was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2ownership

// OpenObserveOncallOwnershipRule routes the pages of alerts that match its dimensions to an OpenObserve Enterprise on-call team
type OpenObserveOncallOwnershipRule struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveOncallOwnershipRuleSpec   `json:"spec,omitempty"`
	Status OpenObserveOncallOwnershipRuleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveOncallOwnershipRuleList contains a list of OpenObserveOncallOwnershipRule
type OpenObserveOncallOwnershipRuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveOncallOwnershipRule `json:"items"`
}

func (in *OpenObserveOncallOwnershipRuleSpec) DeepCopyInto(out *OpenObserveOncallOwnershipRuleSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Dimensions = copyStringMap(in.Dimensions)
}

func (in *OpenObserveOncallOwnershipRuleSpec) DeepCopy() *OpenObserveOncallOwnershipRuleSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallOwnershipRuleSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallOwnershipRuleStatus) DeepCopyInto(out *OpenObserveOncallOwnershipRuleStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveOncallOwnershipRuleStatus) DeepCopy() *OpenObserveOncallOwnershipRuleStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallOwnershipRuleStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallOwnershipRule) DeepCopyInto(out *OpenObserveOncallOwnershipRule) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveOncallOwnershipRule) DeepCopy() *OpenObserveOncallOwnershipRule {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallOwnershipRule)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallOwnershipRule) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveOncallOwnershipRuleList) DeepCopyInto(out *OpenObserveOncallOwnershipRuleList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveOncallOwnershipRule, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveOncallOwnershipRuleList) DeepCopy() *OpenObserveOncallOwnershipRuleList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallOwnershipRuleList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallOwnershipRuleList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
