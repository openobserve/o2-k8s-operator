package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveOrgSettingsSpec defines the organization settings the operator manages; only the fields set are managed
type OpenObserveOrgSettingsSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details; it must consent to org-wide kinds
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization whose settings are managed; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// ManagementPolicy is Enforce, which writes the set fields, or Observe, which only reads them and reports drift
	// +kubebuilder:validation:Enum=Enforce;Observe;DryRun
	// +kubebuilder:default=Enforce
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`

	// ScrapeInterval is the Prometheus scrape interval in seconds that metrics queries align to
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4294967295
	// +optional
	ScrapeInterval *int64 `json:"scrapeInterval,omitempty"`

	// TraceIDFieldName is the log field holding the trace ID
	// +kubebuilder:validation:MinLength=1
	// +optional
	TraceIDFieldName *string `json:"traceIdFieldName,omitempty"`

	// SpanIDFieldName is the log field holding the span ID
	// +kubebuilder:validation:MinLength=1
	// +optional
	SpanIDFieldName *string `json:"spanIdFieldName,omitempty"`

	// ToggleIngestionLogs shows the ingestion logs toggle in the UI
	// +optional
	ToggleIngestionLogs *bool `json:"toggleIngestionLogs,omitempty"`

	// EnableStreamingSearch streams search results to the UI as they arrive
	// +optional
	EnableStreamingSearch *bool `json:"enableStreamingSearch,omitempty"`

	// LightModeThemeColor is the accent color of the light theme; it cannot be unset once set
	// +optional
	LightModeThemeColor *string `json:"lightModeThemeColor,omitempty"`

	// DarkModeThemeColor is the accent color of the dark theme; it cannot be unset once set
	// +optional
	DarkModeThemeColor *string `json:"darkModeThemeColor,omitempty"`

	// MaxSeriesPerQuery is the most series a metrics query may return; it cannot be unset once set
	// +kubebuilder:validation:Minimum=1000
	// +kubebuilder:validation:Maximum=1000000
	// +optional
	MaxSeriesPerQuery *int64 `json:"maxSeriesPerQuery,omitempty"`

	// UsageStreamEnabled writes the organization's usage data to its usage stream
	// +optional
	UsageStreamEnabled *bool `json:"usageStreamEnabled,omitempty"`

	// RedInsightsEnabled shows rate, errors and duration insights for services
	// +optional
	RedInsightsEnabled *bool `json:"redInsightsEnabled,omitempty"`

	// AIRCAThreadToolOutput shows raw tool input and output in incident investigation threads
	// +optional
	AIRCAThreadToolOutput *bool `json:"aiRcaThreadToolOutput,omitempty"`

	// ClaimParserFunction is the VRL function mapping SSO claims to roles; Enterprise only
	// +optional
	ClaimParserFunction *string `json:"claimParserFunction,omitempty"`

	// CrossLinks are the links shown next to log records, in order; an empty list removes every link
	// +optional
	CrossLinks *[]OrgCrossLink `json:"crossLinks,omitempty"`
}

// OrgCrossLink is a link shown next to log records that opens another tool with values from the record
type OrgCrossLink struct {
	// Name is shown for the link
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// URL is a template with {field_name} placeholders filled from the record
	// +kubebuilder:validation:MinLength=1
	URL string `json:"url"`

	// Fields are the record fields of which one must be present for the link to show; empty always shows it
	// +optional
	Fields []string `json:"fields,omitempty"`
}

// OrgSingletonStatus is the observed state of an organization singleton
type OrgSingletonStatus struct {
	// Conditions represent the latest available observations: Ready, Synced and Drifted
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Organization is the organization identifier the settings belong to
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the Config's endpoint, normalized, which with the organization keys the one-per-organization rule
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// Observed holds the managed fields as the server last returned them
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Observed *runtime.RawExtension `json:"observed,omitempty"`

	// AppliedGeneration is the generation last written in Enforce mode; 0 means the operator never wrote, so delete changes nothing
	// +optional
	AppliedGeneration int64 `json:"appliedGeneration,omitempty"`

	// LastSyncTime is when the settings were last read or written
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
// +kubebuilder:resource:shortName=o2orgsettings

// OpenObserveOrgSettings is the settings of one OpenObserve organization, an org-wide kind behind O2_ENABLE_ORG_KINDS
type OpenObserveOrgSettings struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveOrgSettingsSpec `json:"spec,omitempty"`
	Status OrgSingletonStatus         `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveOrgSettingsList contains a list of OpenObserveOrgSettings
type OpenObserveOrgSettingsList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveOrgSettings `json:"items"`
}

// OrgConditions returns the conditions the opt-in gate reports on.
func (in *OpenObserveOrgSettings) OrgConditions() *[]metav1.Condition { return &in.Status.Conditions }

// SingletonRef returns the Config reference, the organization and the management policy.
func (in *OpenObserveOrgSettings) SingletonRef() (ConfigReference, string, string) {
	return in.Spec.ConfigRef, in.Spec.Org, in.Spec.ManagementPolicy
}

// SingletonStatus returns the status shared by organization singletons.
func (in *OpenObserveOrgSettings) SingletonStatus() *OrgSingletonStatus { return &in.Status }

func (in *OrgCrossLink) DeepCopyInto(out *OrgCrossLink) {
	*out = *in
	out.Fields = copySlice(in.Fields)
}

func (in *OpenObserveOrgSettingsSpec) DeepCopyInto(out *OpenObserveOrgSettingsSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.ScrapeInterval = copyPtr(in.ScrapeInterval)
	out.TraceIDFieldName = copyPtr(in.TraceIDFieldName)
	out.SpanIDFieldName = copyPtr(in.SpanIDFieldName)
	out.ToggleIngestionLogs = copyPtr(in.ToggleIngestionLogs)
	out.EnableStreamingSearch = copyPtr(in.EnableStreamingSearch)
	out.LightModeThemeColor = copyPtr(in.LightModeThemeColor)
	out.DarkModeThemeColor = copyPtr(in.DarkModeThemeColor)
	out.MaxSeriesPerQuery = copyPtr(in.MaxSeriesPerQuery)
	out.UsageStreamEnabled = copyPtr(in.UsageStreamEnabled)
	out.RedInsightsEnabled = copyPtr(in.RedInsightsEnabled)
	out.AIRCAThreadToolOutput = copyPtr(in.AIRCAThreadToolOutput)
	out.ClaimParserFunction = copyPtr(in.ClaimParserFunction)
	if in.CrossLinks != nil {
		links := make([]OrgCrossLink, len(*in.CrossLinks))
		for i := range *in.CrossLinks {
			(*in.CrossLinks)[i].DeepCopyInto(&links[i])
		}
		out.CrossLinks = &links
	}
}

func (in *OrgSingletonStatus) DeepCopyInto(out *OrgSingletonStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.Observed != nil {
		out.Observed = in.Observed.DeepCopy()
	}
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveOrgSettings) DeepCopyInto(out *OpenObserveOrgSettings) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveOrgSettings) DeepCopy() *OpenObserveOrgSettings {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOrgSettings)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOrgSettings) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveOrgSettingsList) DeepCopyInto(out *OpenObserveOrgSettingsList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveOrgSettings, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveOrgSettingsList) DeepCopy() *OpenObserveOrgSettingsList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOrgSettingsList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOrgSettingsList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
