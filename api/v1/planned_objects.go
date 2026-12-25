package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveAlert) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveAlert) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveAlertCalibrationConfig) ManagementPolicyOf() string {
	return in.Spec.ManagementPolicy
}

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveAlertCalibrationConfig) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveAlertTemplate) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveAlertTemplate) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveAnomalyAlert) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveAnomalyAlert) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveCompositeAlert) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveCompositeAlert) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveConfig) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveConfig) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveDashboard) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveDashboard) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveDestination) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveDestination) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveDowntime) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveDowntime) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFleet) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFleet) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFleetConfig) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFleetConfig) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFleetSettings) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFleetSettings) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFleetToken) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFleetToken) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFolder) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFolder) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveFunction) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveFunction) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveGroup) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveGroup) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveIncidentIntegration) ManagementPolicyOf() string {
	return in.Spec.ManagementPolicy
}

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveIncidentIntegration) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveIngestionToken) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveIngestionToken) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveOncallOwnershipRule) ManagementPolicyOf() string {
	return in.Spec.ManagementPolicy
}

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveOncallOwnershipRule) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveOncallRoutingConfig) ManagementPolicyOf() string {
	return in.Spec.ManagementPolicy
}

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveOncallRoutingConfig) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveOncallTeam) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveOncallTeam) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveOrgSettings) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveOrgSettings) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObservePipeline) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObservePipeline) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveRegexPattern) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveRegexPattern) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveRole) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveRole) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveSLO) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveSLO) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveSavedView) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveSavedView) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveServiceAccount) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveServiceAccount) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveStatusPage) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveStatusPage) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveStatusPageDomain) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveStatusPageDomain) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveStream) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveStream) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveStreamPatternAssociation) ManagementPolicyOf() string {
	return in.Spec.ManagementPolicy
}

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveStreamPatternAssociation) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *OpenObserveSynthetic) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *OpenObserveSynthetic) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}

// ManagementPolicyOf returns spec.managementPolicy.
func (in *PrometheusRuleBinding) ManagementPolicyOf() string { return in.Spec.ManagementPolicy }

// PlanStatus returns the conditions and the plannedChanges field of the status.
func (in *PrometheusRuleBinding) PlanStatus() (*[]metav1.Condition, **PlannedChanges) {
	return &in.Status.Conditions, &in.Status.PlannedChanges
}
