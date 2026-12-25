package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveConfigSpec defines the desired state of OpenObserveConfig
type OpenObserveConfigSpec struct {
	// Endpoint is the OpenObserve API endpoint URL (e.g., https://api.openobserve.ai), without a user name or password
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^https?://[^/?#@]+([/?#].*)?$`
	Endpoint string `json:"endpoint"`

	// Organization is the OpenObserve organization name
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Organization string `json:"organization"`

	// CredentialsSecretRef references the Secret containing OpenObserve credentials
	// +kubebuilder:validation:Required
	CredentialsSecretRef SecretReference `json:"credentialsSecretRef"`

	// TLSVerify enables TLS certificate verification (default: true); false needs O2_ALLOW_INSECURE_ENDPOINTS=true
	// +kubebuilder:default=true
	// +optional
	TLSVerify *bool `json:"tlsVerify,omitempty"`

	// CABundleSecretRef names a Secret key in this namespace holding PEM CA certificates to trust for the endpoint
	// +optional
	CABundleSecretRef *SecretKeySelector `json:"caBundleSecretRef,omitempty"`

	// AllowedNamespaces lists the other namespaces whose resources may use this Config; "*" allows every namespace
	// +optional
	AllowedNamespaces []string `json:"allowedNamespaces,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// SecretKeySelector selects one key of a Secret in the Config's namespace
type SecretKeySelector struct {
	// Name is the name of the Secret
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Key is the key in the Secret (default: ca.crt)
	// +optional
	Key string `json:"key,omitempty"`
}

// SecretReference contains information to reference a Secret
type SecretReference struct {
	// Name is the name of the secret
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Key determines the authentication type
	// - "token": Service account authentication - expects 'username' and 'token' fields in secret
	// - "username", "password" or empty: User account authentication - expects 'username' and 'password' fields in secret
	// The validating webhook rejects any other value.
	// Service accounts use token as password in HTTP Basic Auth
	// +optional
	Key string `json:"key,omitempty"`
}

// OpenObserveConfigStatus defines the observed state of OpenObserveConfig
type OpenObserveConfigStatus struct {
	// Conditions represent the latest available observations of the config's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// LastValidationTime is when the config was last validated
	// +optional
	LastValidationTime *metav1.Time `json:"lastValidationTime,omitempty"`

	// ObservedGeneration reflects the generation of the most recently observed config
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2config
// +kubebuilder:printcolumn:name="Endpoint",type=string,JSONPath=`.spec.endpoint`
// +kubebuilder:printcolumn:name="Organization",type=string,JSONPath=`.spec.organization`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:webhook:path=/validate-openobserve-ai-v1alpha1-config,mutating=false,failurePolicy=fail,sideEffects=None,groups=openobserve.ai,resources=configs,verbs=create;update;delete,versions=v1alpha1,name=vconfig.kb.io,admissionReviewVersions=v1

// OpenObserveConfig is the Schema for the openobserveconfigs API
type OpenObserveConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveConfigSpec   `json:"spec,omitempty"`
	Status OpenObserveConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveConfigList contains a list of OpenObserveConfig
type OpenObserveConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveConfig `json:"items"`
}

// DeepCopy methods
func (in *SecretReference) DeepCopyInto(out *SecretReference) {
	*out = *in
}

func (in *SecretReference) DeepCopy() *SecretReference {
	if in == nil {
		return nil
	}
	out := new(SecretReference)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfigSpec) DeepCopyInto(out *OpenObserveConfigSpec) {
	*out = *in
	in.CredentialsSecretRef.DeepCopyInto(&out.CredentialsSecretRef)
	if in.TLSVerify != nil {
		in, out := &in.TLSVerify, &out.TLSVerify
		*out = new(bool)
		**out = **in
	}
	if in.CABundleSecretRef != nil {
		in, out := &in.CABundleSecretRef, &out.CABundleSecretRef
		*out = new(SecretKeySelector)
		**out = **in
	}
	if in.AllowedNamespaces != nil {
		in, out := &in.AllowedNamespaces, &out.AllowedNamespaces
		*out = make([]string, len(*in))
		copy(*out, *in)
	}
}

func (in *SecretKeySelector) DeepCopyInto(out *SecretKeySelector) {
	*out = *in
}

func (in *SecretKeySelector) DeepCopy() *SecretKeySelector {
	if in == nil {
		return nil
	}
	out := new(SecretKeySelector)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfigSpec) DeepCopy() *OpenObserveConfigSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveConfigSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfigStatus) DeepCopyInto(out *OpenObserveConfigStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	if in.Conditions != nil {
		in, out := &in.Conditions, &out.Conditions
		*out = make([]metav1.Condition, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if in.LastValidationTime != nil {
		in, out := &in.LastValidationTime, &out.LastValidationTime
		*out = (*in).DeepCopy()
	}
}

func (in *OpenObserveConfigStatus) DeepCopy() *OpenObserveConfigStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveConfigStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfig) DeepCopyInto(out *OpenObserveConfig) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveConfig) DeepCopy() *OpenObserveConfig {
	if in == nil {
		return nil
	}
	out := new(OpenObserveConfig)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfig) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveConfigList) DeepCopyInto(out *OpenObserveConfigList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]OpenObserveConfig, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *OpenObserveConfigList) DeepCopy() *OpenObserveConfigList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveConfigList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveConfigList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
