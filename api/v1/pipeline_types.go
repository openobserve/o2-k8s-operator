package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObservePipelineSpec defines the desired state of OpenObservePipeline
type OpenObservePipelineSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Name is the pipeline name
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Description is a human-readable description
	// +optional
	Description string `json:"description,omitempty"`

	// Enabled indicates if the pipeline is active
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// Org is the organization name
	// +optional
	Org string `json:"org,omitempty"`

	// PipelineID is the unique identifier for the pipeline in OpenObserve
	// +optional
	PipelineID string `json:"pipeline_id,omitempty"`

	// Version is the pipeline version
	// +optional
	Version *int64 `json:"version,omitempty"`

	// Source defines the input stream for the pipeline
	// +kubebuilder:validation:Required
	Source PipelineSource `json:"source"`

	// Nodes define the processing steps in the pipeline
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Nodes []PipelineNode `json:"nodes"`

	// Edges define the connections between nodes
	// +optional
	Edges []PipelineEdge `json:"edges,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// PipelineSource defines the input stream for the pipeline
type PipelineSource struct {
	// StreamName is the name of the source stream
	// For scheduled pipelines with queries, this can be omitted
	// +optional
	StreamName string `json:"streamName,omitempty"`

	// StreamType is the type of stream (logs, metrics, traces)
	// +kubebuilder:validation:Enum=logs;metrics;traces
	// +kubebuilder:default=logs
	StreamType string `json:"streamType"`

	// SourceType defines if the source is realtime or scheduled
	// +kubebuilder:validation:Enum=realtime;scheduled
	// +kubebuilder:default=realtime
	// +optional
	SourceType string `json:"sourceType,omitempty"`

	// QueryCondition for scheduled pipelines with query sources
	// +optional
	QueryCondition *QueryCondition `json:"queryCondition,omitempty"`

	// TriggerCondition for scheduled pipelines
	// +optional
	TriggerCondition *TriggerCondition `json:"triggerCondition,omitempty"`

	// OrgID for the source (optional, uses pipeline org if not specified)
	// +optional
	OrgID string `json:"orgId,omitempty"`

	// TzOffset timezone offset in minutes
	// +optional
	TzOffset int `json:"tzOffset,omitempty"`

	// Delay in seconds before processing
	// +optional
	Delay int `json:"delay,omitempty"`
}

// PipelineNode defines a processing step in the pipeline
type PipelineNode struct {
	// ID is the unique identifier for this node
	// +kubebuilder:validation:Required
	ID string `json:"id"`

	// Type is the node type (filter, function, enrich, etc.) - for user convenience
	// +kubebuilder:validation:Required
	Type string `json:"type"`

	// Name is a descriptive name for the node - for user convenience
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Config contains node-specific configuration - for user convenience
	// +optional
	Config *runtime.RawExtension `json:"config,omitempty"`

	// Data contains node-specific configuration data (API field)
	// +optional
	Data *runtime.RawExtension `json:"data,omitempty"`

	// IOType is the node input/output type (API field)
	// +optional
	IOType string `json:"ioType,omitempty"`

	// Meta contains additional metadata (API field)
	// +optional
	Meta map[string]string `json:"meta,omitempty"`

	// Position defines the UI position of the node (API field)
	// +optional
	Position *NodePosition `json:"position,omitempty"`

	// Style defines the UI styling of the node (API field)
	// +optional
	Style *runtime.RawExtension `json:"style,omitempty"`
}

// NodePosition defines the UI position of a pipeline node
type NodePosition struct {
	// X coordinate
	// +optional
	X float64 `json:"x,omitempty"`

	// Y coordinate
	// +optional
	Y float64 `json:"y,omitempty"`
}

// PipelineEdge defines a connection between two nodes
type PipelineEdge struct {
	// ID is the unique identifier for this edge
	// +optional
	ID string `json:"id,omitempty"`

	// Source is the ID of the source node
	// +kubebuilder:validation:Required
	Source string `json:"source"`

	// Target is the ID of the target node
	// +kubebuilder:validation:Required
	Target string `json:"target"`
}

// OpenObservePipelineStatus defines the observed state of OpenObservePipeline
type OpenObservePipelineStatus struct {
	// Conditions represent the latest available observations of the pipeline's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// OpenObservePipelineID is the ID assigned by OpenObserve
	// +optional
	OpenObservePipelineID string `json:"openobservePipelineId,omitempty"`

	// Organization is the organization where the pipeline was created
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the pipeline was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// LastSyncTime is when the pipeline was last synced
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// Version is the version number of the pipeline in OpenObserve
	// +optional
	Version *int32 `json:"version,omitempty"`

	// PausedAt indicates when the pipeline was paused (Unix timestamp)
	// +optional
	PausedAt *int64 `json:"pausedAt,omitempty"`

	// LastError contains the last error message if any
	// +optional
	LastError string `json:"lastError,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed pipeline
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
// +kubebuilder:resource:shortName=o2pipeline;openobservepipelines
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.spec.source.streamName`
// +kubebuilder:printcolumn:name="Enabled",type=boolean,JSONPath=`.spec.enabled`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-openobservepipeline,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=pipelines,verbs=create;update,versions=v1alpha1,name=vpipeline.kb.io,admissionReviewVersions=v1

// OpenObservePipeline is the Schema for the openobservepipelines API
type OpenObservePipeline struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObservePipelineSpec   `json:"spec,omitempty"`
	Status OpenObservePipelineStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObservePipelineList contains a list of OpenObservePipeline
type OpenObservePipelineList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObservePipeline `json:"items"`
}

// DeepCopy methods
func (in *PipelineSource) DeepCopyInto(out *PipelineSource) {
	*out = *in
	out.QueryCondition = in.QueryCondition.DeepCopy()
	out.TriggerCondition = in.TriggerCondition.DeepCopy()
}

func (in *PipelineSource) DeepCopy() *PipelineSource {
	if in == nil {
		return nil
	}
	out := new(PipelineSource)
	in.DeepCopyInto(out)
	return out
}

func (in *NodePosition) DeepCopyInto(out *NodePosition) {
	*out = *in
}

func (in *NodePosition) DeepCopy() *NodePosition {
	if in == nil {
		return nil
	}
	out := new(NodePosition)
	in.DeepCopyInto(out)
	return out
}

func (in *PipelineNode) DeepCopyInto(out *PipelineNode) {
	*out = *in
	if in.Config != nil {
		in, out := &in.Config, &out.Config
		*out = new(runtime.RawExtension)
		(*in).DeepCopyInto(*out)
	}
	if in.Data != nil {
		in, out := &in.Data, &out.Data
		*out = new(runtime.RawExtension)
		(*in).DeepCopyInto(*out)
	}
	if in.Meta != nil {
		in, out := &in.Meta, &out.Meta
		*out = make(map[string]string, len(*in))
		for key, val := range *in {
			(*out)[key] = val
		}
	}
	if in.Position != nil {
		in, out := &in.Position, &out.Position
		*out = new(NodePosition)
		**out = **in
	}
	if in.Style != nil {
		in, out := &in.Style, &out.Style
		*out = new(runtime.RawExtension)
		(*in).DeepCopyInto(*out)
	}
}

func (in *PipelineNode) DeepCopy() *PipelineNode {
	if in == nil {
		return nil
	}
	out := new(PipelineNode)
	in.DeepCopyInto(out)
	return out
}

func (in *PipelineEdge) DeepCopyInto(out *PipelineEdge) {
	*out = *in
}

func (in *PipelineEdge) DeepCopy() *PipelineEdge {
	if in == nil {
		return nil
	}
	out := new(PipelineEdge)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObservePipelineSpec) DeepCopyInto(out *OpenObservePipelineSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	if in.Version != nil {
		in, out := &in.Version, &out.Version
		*out = new(int64)
		**out = **in
	}
	in.Source.DeepCopyInto(&out.Source)
	if in.Nodes != nil {
		in, out := &in.Nodes, &out.Nodes
		*out = make([]PipelineNode, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if in.Edges != nil {
		in, out := &in.Edges, &out.Edges
		*out = make([]PipelineEdge, len(*in))
		copy(*out, *in)
	}
}

func (in *OpenObservePipelineSpec) DeepCopy() *OpenObservePipelineSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObservePipelineSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObservePipelineStatus) DeepCopyInto(out *OpenObservePipelineStatus) {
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
	if in.Version != nil {
		in, out := &in.Version, &out.Version
		*out = new(int32)
		**out = **in
	}
	if in.PausedAt != nil {
		in, out := &in.PausedAt, &out.PausedAt
		*out = new(int64)
		**out = **in
	}
}

func (in *OpenObservePipelineStatus) DeepCopy() *OpenObservePipelineStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObservePipelineStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObservePipeline) DeepCopyInto(out *OpenObservePipeline) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObservePipeline) DeepCopy() *OpenObservePipeline {
	if in == nil {
		return nil
	}
	out := new(OpenObservePipeline)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObservePipeline) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObservePipelineList) DeepCopyInto(out *OpenObservePipelineList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObservePipeline, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObservePipelineList) DeepCopy() *OpenObservePipelineList {
	if in == nil {
		return nil
	}
	out := new(OpenObservePipelineList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObservePipelineList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
