package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveAlertTemplateSpec defines the desired state of OpenObserveAlertTemplate
type OpenObserveAlertTemplateSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Name is the alert template name (unique identifier)
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_-]+$"
	Name string `json:"name"`

	// Org is the organization name to create the alert template in
	// If not specified, uses the organization from ConfigRef
	// +kubebuilder:validation:Optional
	Org string `json:"org,omitempty"`

	// Title is the title of the alert template
	// +kubebuilder:validation:Required
	Title string `json:"title"`

	// Body is the template body content
	// +kubebuilder:validation:Required
	Body string `json:"body"`

	// Type is the channel the template renders for: http, email or sns
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=http;email;sns
	Type string `json:"type"`

	// Kind is how OpenObserve renders the template: custom sends body as written, content renders a content spec
	// per destination. Unset keeps the server's kind (custom on create).
	// +kubebuilder:validation:Enum=custom;content
	// +optional
	Kind *string `json:"kind,omitempty"`

	// IsDefault indicates if this is a default template
	// +kubebuilder:default=false
	IsDefault bool `json:"isDefault"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveAlertTemplateStatus defines the observed state of OpenObserveAlertTemplate
type OpenObserveAlertTemplateStatus struct {
	// Conditions represent the latest available observations of the alert template's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Organization is the organization the template was last written to successfully
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the template was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// LastSyncTime is when the alert template was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed alert template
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
// +kubebuilder:resource:shortName=o2alerttemplate;alerttemplate;openobservealerttemplates
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Default",type=boolean,JSONPath=`.spec.isDefault`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-openobservealerttemplate,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=alerttemplates,verbs=create;update,versions=v1alpha1,name=valerttemplate.kb.io,admissionReviewVersions=v1

// OpenObserveAlertTemplate is the Schema for the openobservealerttemplates API
type OpenObserveAlertTemplate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveAlertTemplateSpec   `json:"spec,omitempty"`
	Status OpenObserveAlertTemplateStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveAlertTemplateList contains a list of OpenObserveAlertTemplate
type OpenObserveAlertTemplateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveAlertTemplate `json:"items"`
}

// DeepCopy methods
func (in *OpenObserveAlertTemplateSpec) DeepCopyInto(out *OpenObserveAlertTemplateSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	if in.Kind != nil {
		in, out := &in.Kind, &out.Kind
		*out = new(string)
		**out = **in
	}
}

func (in *OpenObserveAlertTemplateSpec) DeepCopy() *OpenObserveAlertTemplateSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertTemplateSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertTemplateStatus) DeepCopyInto(out *OpenObserveAlertTemplateStatus) {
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

func (in *OpenObserveAlertTemplateStatus) DeepCopy() *OpenObserveAlertTemplateStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertTemplateStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertTemplate) DeepCopyInto(out *OpenObserveAlertTemplate) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveAlertTemplate) DeepCopy() *OpenObserveAlertTemplate {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertTemplate)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertTemplate) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveAlertTemplateList) DeepCopyInto(out *OpenObserveAlertTemplateList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveAlertTemplate, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObserveAlertTemplateList) DeepCopy() *OpenObserveAlertTemplateList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveAlertTemplateList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveAlertTemplateList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
