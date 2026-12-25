package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// DestinationHeadersLabel must be "true" on a Secret before the operator sends one of its keys as a destination header.
const DestinationHeadersLabel = "openobserve.ai/destination-headers"

// OpenObserveDestinationSpec defines the desired state of OpenObserveDestination
type OpenObserveDestinationSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Name is the destination name (unique identifier)
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_-]+$"
	Name string `json:"name"`

	// Org is the organization name to create the destination in
	// If not specified, uses the organization from ConfigRef
	// +kubebuilder:validation:Optional
	Org string `json:"org,omitempty"`

	// Type is the destination type (http, email, or sns)
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=http;email;sns
	Type string `json:"type"`

	// DestinationTypeName is for pipeline destinations (only for http type)
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum="";custom;openobserve;splunk;newrelic;elasticsearch;dynatrace;datadog
	DestinationTypeName string `json:"destinationTypeName,omitempty"`

	// URL endpoint for HTTP destinations
	// +kubebuilder:validation:Optional
	URL string `json:"url,omitempty"`

	// Method is the HTTP method for HTTP destinations
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=post;put;get
	// +kubebuilder:default="post"
	Method string `json:"method,omitempty"`

	// Headers are HTTP headers to include in the request
	// +kubebuilder:validation:Optional
	Headers map[string]string `json:"headers,omitempty"`

	// HeadersFrom are HTTP headers whose values come from Secrets labelled DestinationHeadersLabel in the destination's namespace
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	HeadersFrom []HeaderFromSecret `json:"headersFrom,omitempty"`

	// Metadata contains additional metadata for the destination
	// +kubebuilder:validation:Optional
	Metadata map[string]string `json:"metadata,omitempty"`

	// SkipTLSVerify indicates whether to skip TLS certificate verification
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=false
	SkipTLSVerify bool `json:"skipTlsVerify,omitempty"`

	// OutputFormat for the destination
	// +kubebuilder:validation:Optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	OutputFormat interface{} `json:"outputFormat,omitempty"`

	// Emails for email destinations
	// +kubebuilder:validation:Optional
	Emails []string `json:"emails,omitempty"`

	// Template is the name of the alert template to use (for alert destinations)
	// +kubebuilder:validation:Optional
	Template string `json:"template,omitempty"`

	// ActionID for SNS destinations
	// +kubebuilder:validation:Optional
	ActionID string `json:"actionId,omitempty"`

	// AWSRegion for SNS destinations
	// +kubebuilder:validation:Optional
	AWSRegion string `json:"awsRegion,omitempty"`

	// SNSTopicArn for SNS destinations
	// +kubebuilder:validation:Optional
	SNSTopicArn string `json:"snsTopicArn,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// HeaderFromSecret is one HTTP header whose value is a key of a Secret
type HeaderFromSecret struct {
	// Name is the header name, an HTTP token
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^[-!#$%&'*+.^_\x60|~0-9A-Za-z]+$`
	Name string `json:"name"`

	// ValueFrom is the Secret key holding the header's value
	ValueFrom SecretKeyRef `json:"valueFrom"`
}

// SecretKeyRef selects one key of a Secret in the referring resource's namespace
type SecretKeyRef struct {
	// Name is the Secret's name
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Key is the key in the Secret
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// OpenObserveDestinationStatus defines the observed state of OpenObserveDestination
type OpenObserveDestinationStatus struct {
	// Conditions represent the latest available observations of the destination's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Organization is the organization the destination was last written to successfully
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the destination was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// LastSyncTime is when the destination was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed destination
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// DestinationCategory indicates whether this is an alert or pipeline destination
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=alert;pipeline
	DestinationCategory string `json:"destinationCategory,omitempty"`

	// DeletionRetryCount counts the delete failures recorded on Ready, in-use refusals aside; the same failure again is not counted
	// +optional
	DeletionRetryCount int `json:"deletionRetryCount,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2dest;o2destination;openobservedestinations
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Category",type=string,JSONPath=`.status.destinationCategory`
// +kubebuilder:printcolumn:name="Destination-Type",type=string,JSONPath=`.spec.destinationTypeName`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-openobservedestination,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=destinations,verbs=create;update,versions=v1alpha1,name=vdestination.kb.io,admissionReviewVersions=v1

// OpenObserveDestination is the Schema for the openobservedestinations API
type OpenObserveDestination struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveDestinationSpec   `json:"spec,omitempty"`
	Status OpenObserveDestinationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveDestinationList contains a list of OpenObserveDestination
type OpenObserveDestinationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveDestination `json:"items"`
}

// DeepCopy methods
func (in *OpenObserveDestinationSpec) DeepCopyInto(out *OpenObserveDestinationSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)

	if in.Headers != nil {
		in, out := &in.Headers, &out.Headers
		*out = make(map[string]string, len(*in))
		for key, val := range *in {
			(*out)[key] = val
		}
	}

	out.HeadersFrom = copySlice(in.HeadersFrom)

	if in.Metadata != nil {
		in, out := &in.Metadata, &out.Metadata
		*out = make(map[string]string, len(*in))
		for key, val := range *in {
			(*out)[key] = val
		}
	}

	if in.Emails != nil {
		in, out := &in.Emails, &out.Emails
		*out = make([]string, len(*in))
		copy(*out, *in)
	}

	// Handle OutputFormat deep copy (since it's an interface{})
	if in.OutputFormat != nil {
		out.OutputFormat = runtime.DeepCopyJSONValue(in.OutputFormat)
	}
}

func (in *OpenObserveDestinationSpec) DeepCopy() *OpenObserveDestinationSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDestinationSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDestinationStatus) DeepCopyInto(out *OpenObserveDestinationStatus) {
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

func (in *OpenObserveDestinationStatus) DeepCopy() *OpenObserveDestinationStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDestinationStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDestination) DeepCopyInto(out *OpenObserveDestination) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveDestination) DeepCopy() *OpenObserveDestination {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDestination)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDestination) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveDestinationList) DeepCopyInto(out *OpenObserveDestinationList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveDestination, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObserveDestinationList) DeepCopy() *OpenObserveDestinationList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveDestinationList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveDestinationList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// Helper methods to determine destination category
func (d *OpenObserveDestination) IsAlertDestination() bool {
	if d.Spec.Type == "email" || d.Spec.Type == "sns" {
		return true
	}
	// HTTP type with empty destinationTypeName is an alert destination
	if d.Spec.Type == "http" && d.Spec.DestinationTypeName == "" {
		return true
	}
	return false
}

func (d *OpenObserveDestination) IsPipelineDestination() bool {
	// HTTP type with non-empty destinationTypeName is a pipeline destination
	return d.Spec.Type == "http" && d.Spec.DestinationTypeName != ""
}

func (d *OpenObserveDestination) GetCategory() string {
	if d.IsAlertDestination() {
		return "alert"
	}
	if d.IsPipelineDestination() {
		return "pipeline"
	}
	return ""
}
