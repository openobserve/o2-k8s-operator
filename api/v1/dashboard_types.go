package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveDashboardSpec defines the desired state of OpenObserveDashboard
type OpenObserveDashboardSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Title is the dashboard title (unique within org/folder)
	// +kubebuilder:validation:Required
	Title string `json:"title"`

	// Org is the organization name to create the dashboard in
	// If not specified, uses the organization from ConfigRef
	// +kubebuilder:validation:Optional
	Org string `json:"org,omitempty"`

	// FolderName is the folder name for organizing dashboards
	// If not specified, defaults to "default"
	// +kubebuilder:validation:Optional
	// +kubebuilder:default="default"
	FolderName string `json:"folderName,omitempty" yaml:"folderName,omitempty"`

	// Description is a human-readable description
	// +optional
	Description string `json:"description,omitempty"`

	// Dashboard contains the complete dashboard definition (tabs, panels, queries, etc.)
	// This is stored as raw JSON to support the complex dashboard structure
	// +kubebuilder:validation:Required
	// +kubebuilder:pruning:PreserveUnknownFields
	Dashboard runtime.RawExtension `json:"dashboard"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveDashboardStatus defines the observed state of OpenObserveDashboard
type OpenObserveDashboardStatus struct {
	// Conditions represent the latest available observations of the dashboard's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// DashboardID is the ID assigned by OpenObserve
	// +optional
	DashboardID string `json:"dashboardId,omitempty"`

	// FolderID is the folder ID where the dashboard is stored
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// Organization is the organization where the dashboard was created
	// +optional
	Organization string `json:"organization,omitempty"`

	// AppliedOrg is the unresolved org (spec.org or the config's) the dashboard was last synced for
	// +optional
	AppliedOrg string `json:"appliedOrg,omitempty"`

	// LastSyncTime is when the dashboard was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed dashboard
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// DeletionRetryCount counts the delete failures recorded on Ready, in-use refusals aside; the same failure again is not counted
	// +optional
	DeletionRetryCount int `json:"deletionRetryCount,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2dash;o2dashboard;openobservedashboards
// +kubebuilder:printcolumn:name="Title",type=string,JSONPath=`.spec.title`
// +kubebuilder:printcolumn:name="Org",type=string,JSONPath=`.spec.org`
// +kubebuilder:printcolumn:name="Folder",type=string,JSONPath=`.spec.folderName`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-openobservedashboard,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=dashboards,verbs=create;update,versions=v1alpha1,name=vdashboard.kb.io,admissionReviewVersions=v1

// OpenObserveDashboard is the Schema for the openobservedashboards API
type OpenObserveDashboard struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveDashboardSpec   `json:"spec,omitempty"`
	Status OpenObserveDashboardStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveDashboardList contains a list of OpenObserveDashboard
type OpenObserveDashboardList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveDashboard `json:"items"`
}

// DeepCopy methods
func (in *OpenObserveDashboardSpec) DeepCopyInto(out *OpenObserveDashboardSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	in.Dashboard.DeepCopyInto(&out.Dashboard)
}

func (in *OpenObserveDashboardSpec) DeepCopy() *OpenObserveDashboardSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDashboardSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDashboardStatus) DeepCopyInto(out *OpenObserveDashboardStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	if in.Conditions != nil {
		in, out := &in.Conditions, &out.Conditions
		*out = make([]metav1.Condition, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if in.LastSyncTime != nil {
		in, out := &in.LastSyncTime, &out.LastSyncTime
		*out = (*in).DeepCopy()
	}
}

func (in *OpenObserveDashboardStatus) DeepCopy() *OpenObserveDashboardStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDashboardStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDashboard) DeepCopyInto(out *OpenObserveDashboard) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveDashboard) DeepCopy() *OpenObserveDashboard {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDashboard)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDashboard) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveDashboardList) DeepCopyInto(out *OpenObserveDashboardList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveDashboard, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObserveDashboardList) DeepCopy() *OpenObserveDashboardList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDashboardList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDashboardList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
