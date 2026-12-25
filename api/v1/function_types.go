package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveFunctionSpec defines the desired state of OpenObserveFunction
type OpenObserveFunctionSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Name is the function name (must be unique within the organization)
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9_-]+$"
	Name string `json:"name"`

	// Org is the organization name to create the function in
	// If not specified, uses the organization from ConfigRef
	// +kubebuilder:validation:Optional
	Org string `json:"org,omitempty"`

	// Function is the VRL function code to transform the data
	// +kubebuilder:validation:Required
	Function string `json:"function"`

	// NumArgs is the number of arguments the function accepts
	// +kubebuilder:default=0
	// +optional
	NumArgs int32 `json:"numArgs,omitempty"`

	// Params is the parameters configuration for the function
	// +kubebuilder:default="string"
	// +optional
	Params string `json:"params,omitempty"`

	// TransType is the transformation type (0 for standard transformation)
	// +kubebuilder:default=0
	// +optional
	TransType int32 `json:"transType,omitempty"`

	// Test is the test configuration for the function
	// +optional
	Test *FunctionTest `json:"test,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// FunctionTest defines test configuration for a function
type FunctionTest struct {
	// Enabled indicates whether to test the function before creating/updating
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`

	// Events is the test events to validate the function
	// Can be JSON objects or strings containing JSON
	// +kubebuilder:validation:MinItems=1
	Events []runtime.RawExtension `json:"events"`
}

// FunctionDependency represents a function dependency
type FunctionDependency struct {
	// ID is the dependency ID
	ID string `json:"id"`

	// Name is the dependency name
	Name string `json:"name"`
}

// OpenObserveFunctionStatus defines the observed state of OpenObserveFunction
type OpenObserveFunctionStatus struct {
	// Conditions represent the latest available observations of the function's state
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// OpenObserveFunctionID is the function ID in OpenObserve
	OpenObserveFunctionID string `json:"openobserveFunctionId,omitempty"`

	// Organization is the organization where the function was created
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the function was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// LastSyncTime is the last time the function was synced with OpenObserve
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation observed by the controller
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Dependencies is the list of dependencies for this function
	Dependencies []FunctionDependency `json:"dependencies,omitempty"`

	// TestResults contains the results from the last test execution
	TestResults *TestResults `json:"testResults,omitempty"`

	// LastError is the last error encountered during reconciliation
	LastError string `json:"lastError,omitempty"`

	// DeletionRetryCount counts the delete failures recorded on Ready, in-use refusals aside; the same failure again is not counted
	// +optional
	DeletionRetryCount int `json:"deletionRetryCount,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// TestResults contains test execution results
type TestResults struct {
	// Success indicates whether the test was successful
	Success bool `json:"success"`

	// TestedAt is when the test was executed
	TestedAt *metav1.Time `json:"testedAt,omitempty"`

	// Message is the test result message
	Message string `json:"message,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Function",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Organization",type=string,JSONPath=`.spec.org`,priority=1
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Test",type=boolean,JSONPath=`.spec.test.enabled`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// OpenObserveFunction is the Schema for the openobservefunctions API
type OpenObserveFunction struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveFunctionSpec   `json:"spec,omitempty"`
	Status OpenObserveFunctionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveFunctionList contains a list of OpenObserveFunction
type OpenObserveFunctionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveFunction `json:"items"`
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *OpenObserveFunctionSpec) DeepCopyInto(out *OpenObserveFunctionSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)

	if in.Test != nil {
		in, out := &in.Test, &out.Test
		*out = new(FunctionTest)
		(*in).DeepCopyInto(*out)
	}
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new OpenObserveFunctionSpec.
func (in *OpenObserveFunctionSpec) DeepCopy() *OpenObserveFunctionSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFunctionSpec)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *FunctionTest) DeepCopyInto(out *FunctionTest) {
	*out = *in
	if in.Events != nil {
		in, out := &in.Events, &out.Events
		*out = make([]runtime.RawExtension, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new FunctionTest.
func (in *FunctionTest) DeepCopy() *FunctionTest {
	if in == nil {
		return nil
	}
	out := new(FunctionTest)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *FunctionDependency) DeepCopyInto(out *FunctionDependency) {
	*out = *in
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new FunctionDependency.
func (in *FunctionDependency) DeepCopy() *FunctionDependency {
	if in == nil {
		return nil
	}
	out := new(FunctionDependency)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *OpenObserveFunctionStatus) DeepCopyInto(out *OpenObserveFunctionStatus) {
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

	if in.Dependencies != nil {
		in, out := &in.Dependencies, &out.Dependencies
		*out = make([]FunctionDependency, len(*in))
		copy(*out, *in)
	}

	if in.TestResults != nil {
		in, out := &in.TestResults, &out.TestResults
		*out = new(TestResults)
		(*in).DeepCopyInto(*out)
	}
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new OpenObserveFunctionStatus.
func (in *OpenObserveFunctionStatus) DeepCopy() *OpenObserveFunctionStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFunctionStatus)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *TestResults) DeepCopyInto(out *TestResults) {
	*out = *in
	if in.TestedAt != nil {
		in, out := &in.TestedAt, &out.TestedAt
		*out = (*in).DeepCopy()
	}
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new TestResults.
func (in *TestResults) DeepCopy() *TestResults {
	if in == nil {
		return nil
	}
	out := new(TestResults)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *OpenObserveFunction) DeepCopyInto(out *OpenObserveFunction) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new OpenObserveFunction.
func (in *OpenObserveFunction) DeepCopy() *OpenObserveFunction {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFunction)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject is an autogenerated deepcopy function, copying the receiver, creating a new runtime.Object.
func (in *OpenObserveFunction) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// DeepCopyInto is an autogenerated deepcopy function, copying the receiver, writing into out. in must be non-nil.
func (in *OpenObserveFunctionList) DeepCopyInto(out *OpenObserveFunctionList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveFunction, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

// DeepCopy is an autogenerated deepcopy function, copying the receiver, creating a new OpenObserveFunctionList.
func (in *OpenObserveFunctionList) DeepCopy() *OpenObserveFunctionList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveFunctionList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject is an autogenerated deepcopy function, copying the receiver, creating a new runtime.Object.
func (in *OpenObserveFunctionList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
