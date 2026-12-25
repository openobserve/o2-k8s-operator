package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Management policies of spec.managementPolicy; an empty policy is Enforce.
const (
	ManagementPolicyEnforce = "Enforce"
	ManagementPolicyObserve = "Observe"
	ManagementPolicyDryRun  = "DryRun"
)

// Actions of status.plannedChanges.
const (
	PlanActionCreate   = "Create"
	PlanActionUpdate   = "Update"
	PlanActionNoChange = "NoChange"
	PlanActionUnknown  = "Unknown"
)

// PlannedChangesLimit is how many changes status.plannedChanges lists before it is truncated.
const PlannedChangesLimit = 100

// PlannedValueLimit is how many characters of a value status.plannedChanges shows.
const PlannedValueLimit = 256

// PlannedChanges is what a DryRun reconcile would write to OpenObserve, computed without writing anything
type PlannedChanges struct {
	// Action is Create, Update, NoChange, or Unknown when the plan could not be computed in full
	// +kubebuilder:validation:Enum=Create;Update;NoChange;Unknown
	Action string `json:"action"`

	// Changes are the fields that would change, at most 100
	// +optional
	Changes []PlannedChange `json:"changes,omitempty"`

	// ObservedGeneration is the generation the plan was computed for
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// ComputedAt is when the plan was computed; a recheck that finds the same plan keeps this time
	// +optional
	ComputedAt *metav1.Time `json:"computedAt,omitempty"`

	// Truncated is true when changes or values were cut to fit
	// +optional
	Truncated bool `json:"truncated,omitempty"`

	// Message says why the plan is incomplete, when it is
	// +optional
	Message string `json:"message,omitempty"`
}

// PlannedChange is one field a DryRun reconcile would change
type PlannedChange struct {
	// Path is the dotted field path
	Path string `json:"path"`

	// Server is the value OpenObserve holds, as compact JSON; empty for a secret
	// +optional
	Server string `json:"server,omitempty"`

	// Desired is the value the spec sets, as compact JSON; empty for a secret
	// +optional
	Desired string `json:"desired,omitempty"`

	// Secret is true when the values are credentials and are not shown
	// +optional
	Secret bool `json:"secret,omitempty"`
}

// PlannedObject is implemented by every kind: its management policy and the status fields a DryRun reconcile writes.
type PlannedObject interface {
	ManagementPolicyOf() string
	PlanStatus() (*[]metav1.Condition, **PlannedChanges)
}

// IsDryRun reports whether policy is DryRun.
func IsDryRun(policy string) bool {
	return policy == ManagementPolicyDryRun
}

func (in *PlannedChanges) DeepCopyInto(out *PlannedChanges) {
	*out = *in
	if in.Changes != nil {
		out.Changes = make([]PlannedChange, len(in.Changes))
		copy(out.Changes, in.Changes)
	}
	if in.ComputedAt != nil {
		out.ComputedAt = in.ComputedAt.DeepCopy()
	}
}

func (in *PlannedChanges) DeepCopy() *PlannedChanges {
	if in == nil {
		return nil
	}
	out := new(PlannedChanges)
	in.DeepCopyInto(out)
	return out
}
