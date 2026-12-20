package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	GroupVersion = schema.GroupVersion{Group: "openobserve.ai", Version: "v1alpha1"}
	AddToScheme  = addToScheme
)

func addToScheme(s *runtime.Scheme) error {
	s.AddKnownTypeWithName(GroupVersion.WithKind("Config"), &OpenObserveConfig{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("ConfigList"), &OpenObserveConfigList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Alert"), &OpenObserveAlert{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AlertList"), &OpenObserveAlertList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AlertTemplate"), &OpenObserveAlertTemplate{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AlertTemplateList"), &OpenObserveAlertTemplateList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Dashboard"), &OpenObserveDashboard{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("DashboardList"), &OpenObserveDashboardList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Destination"), &OpenObserveDestination{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("DestinationList"), &OpenObserveDestinationList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Function"), &OpenObserveFunction{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FunctionList"), &OpenObserveFunctionList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Pipeline"), &OpenObservePipeline{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("PipelineList"), &OpenObservePipelineList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Folder"), &OpenObserveFolder{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FolderList"), &OpenObserveFolderList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Stream"), &OpenObserveStream{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("StreamList"), &OpenObserveStreamList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("SavedView"), &OpenObserveSavedView{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("SavedViewList"), &OpenObserveSavedViewList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("CompositeAlert"), &OpenObserveCompositeAlert{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("CompositeAlertList"), &OpenObserveCompositeAlertList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("SLO"), &OpenObserveSLO{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("SLOList"), &OpenObserveSLOList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Synthetic"), &OpenObserveSynthetic{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("SyntheticList"), &OpenObserveSyntheticList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AnomalyAlert"), &OpenObserveAnomalyAlert{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AnomalyAlertList"), &OpenObserveAnomalyAlertList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Downtime"), &OpenObserveDowntime{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("DowntimeList"), &OpenObserveDowntimeList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("RegexPattern"), &OpenObserveRegexPattern{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("RegexPatternList"), &OpenObserveRegexPatternList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("StreamPatternAssociation"), &OpenObserveStreamPatternAssociation{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("StreamPatternAssociationList"), &OpenObserveStreamPatternAssociationList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallTeam"), &OpenObserveOncallTeam{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallTeamList"), &OpenObserveOncallTeamList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallOwnershipRule"), &OpenObserveOncallOwnershipRule{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallOwnershipRuleList"), &OpenObserveOncallOwnershipRuleList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("IncidentIntegration"), &OpenObserveIncidentIntegration{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("IncidentIntegrationList"), &OpenObserveIncidentIntegrationList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("PrometheusRuleBinding"), &PrometheusRuleBinding{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("PrometheusRuleBindingList"), &PrometheusRuleBindingList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OrgSettings"), &OpenObserveOrgSettings{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OrgSettingsList"), &OpenObserveOrgSettingsList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AlertCalibrationConfig"), &OpenObserveAlertCalibrationConfig{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("AlertCalibrationConfigList"), &OpenObserveAlertCalibrationConfigList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetSettings"), &OpenObserveFleetSettings{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetSettingsList"), &OpenObserveFleetSettingsList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallRoutingConfig"), &OpenObserveOncallRoutingConfig{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("OncallRoutingConfigList"), &OpenObserveOncallRoutingConfigList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetConfig"), &OpenObserveFleetConfig{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetConfigList"), &OpenObserveFleetConfigList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("Fleet"), &OpenObserveFleet{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetList"), &OpenObserveFleetList{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetToken"), &OpenObserveFleetToken{})
	s.AddKnownTypeWithName(GroupVersion.WithKind("FleetTokenList"), &OpenObserveFleetTokenList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
