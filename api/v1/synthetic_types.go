package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveSyntheticSpec defines the desired state of an OpenObserve synthetic check
type OpenObserveSyntheticSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the check in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the check's name
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// FolderID is the synthetics folder ID to keep the check in
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// FolderName is the synthetics folder to keep the check in, created when missing; it wins over folderId
	// +optional
	FolderName string `json:"folderName,omitempty"`

	// Description says what the check verifies
	// +kubebuilder:validation:MaxLength=4096
	// +optional
	Description string `json:"description,omitempty"`

	// Tags are selection tags such as prod or checkout
	// +kubebuilder:validation:MaxItems=20
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Type is the probe: http, tcp, tls, ssh or browser
	// +kubebuilder:validation:Enum=http;tcp;tls;ssh;browser
	Type string `json:"type"`

	// Target is a URL for http and browser, host:port for tcp, tls and ssh
	// +kubebuilder:validation:MinLength=1
	Target string `json:"target"`

	// Config holds the type's settings (method, headers, assertions, timeouts, browser steps) as the API takes them
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Config *runtime.RawExtension `json:"config,omitempty"`

	// Frequency is how often the check runs
	// +optional
	Frequency SyntheticFrequency `json:"frequency,omitempty"`

	// TzOffset is the offset from UTC in minutes, used when frequency.timezone is unset
	// +optional
	TzOffset int32 `json:"tzOffset,omitempty"`

	// Locations are the IDs of the locations to probe from
	// +kubebuilder:validation:MinItems=1
	Locations []string `json:"locations"`

	// Enabled runs the check; a disabled check stays configured but idle
	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`

	// Destinations are the alert destinations notified when the check fails
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// Template overrides the destinations' templates for this check's messages
	// +optional
	Template string `json:"template,omitempty"`

	// Retries is how many times a failed run is retried before it counts (tcp, tls, ssh, http: 0-3; browser: 0-2)
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=3
	// +optional
	Retries int32 `json:"retries,omitempty"`

	// WaitBeforeRetrySecs is the pause between retries, 0 to 300 seconds
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=300
	// +kubebuilder:default=5
	// +optional
	WaitBeforeRetrySecs *int32 `json:"waitBeforeRetrySecs,omitempty"`

	// AlertIfFails notifies only after this many consecutive failed runs, 1 to 100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +kubebuilder:default=1
	// +optional
	AlertIfFails *int32 `json:"alertIfFails,omitempty"`

	// CooldownMins is the quiet time between repeated notifications for a failing check, 0 to 1440 minutes
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1440
	// +optional
	CooldownMins int32 `json:"cooldownMins,omitempty"`

	// CollectRUMData collects real user monitoring data during a browser run
	// +optional
	CollectRUMData bool `json:"collectRumData,omitempty"`

	// SessionReplay captures a session replay of a browser run
	// +optional
	SessionReplay bool `json:"sessionReplay,omitempty"`

	// Auth authenticates against the target; credentials come only from a Secret
	// +optional
	Auth *SyntheticAuth `json:"auth,omitempty"`

	// Cookies are set in the browser before a browser journey runs; values come only from Secrets
	// +optional
	Cookies []SyntheticCookie `json:"cookies,omitempty"`

	// Variables are injected into the probe environment
	// +kubebuilder:validation:MaxItems=50
	// +optional
	Variables []SyntheticVariable `json:"variables,omitempty"`

	// Adopt takes over an existing check with the same name instead of reporting SyntheticExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// SyntheticFrequency is a check's schedule
type SyntheticFrequency struct {
	// Type is the unit: seconds, minutes, hours, days, weeks, months or cron
	// +kubebuilder:validation:Enum=seconds;minutes;hours;days;weeks;months;cron
	// +kubebuilder:default=minutes
	// +optional
	Type string `json:"type,omitempty"`

	// Interval is how many units between runs; not used with cron
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=5
	// +optional
	Interval int64 `json:"interval,omitempty"`

	// Cron is the schedule when type is cron
	// +optional
	Cron string `json:"cron,omitempty"`

	// Timezone is the IANA timezone of the cron schedule, for example America/New_York
	// +optional
	Timezone string `json:"timezone,omitempty"`
}

// SyntheticAuth is how a check authenticates against its target
type SyntheticAuth struct {
	// Type is basic (username and password), bearer (token) or secret (a secret stored in OpenObserve)
	// +kubebuilder:validation:Enum=basic;bearer;secret
	Type string `json:"type"`

	// SecretRef is the Secret in this namespace holding the credentials of basic and bearer auth
	// +optional
	SecretRef *SyntheticAuthSecretRef `json:"secretRef,omitempty"`

	// SecretName names a secret held by OpenObserve's secrets manager, for type secret
	// +optional
	SecretName string `json:"secretName,omitempty"`
}

// SyntheticAuthSecretRef names a Secret in the check's namespace and the keys holding its credentials
type SyntheticAuthSecretRef struct {
	// Name is the Secret's name
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// UsernameKey is the key holding the basic auth username (default username)
	// +optional
	UsernameKey string `json:"usernameKey,omitempty"`

	// PasswordKey is the key holding the basic auth password (default password)
	// +optional
	PasswordKey string `json:"passwordKey,omitempty"`

	// TokenKey is the key holding the bearer token (default token)
	// +optional
	TokenKey string `json:"tokenKey,omitempty"`
}

// SyntheticSecretKeyRef is the name SecretKeyRef had before Destination shared it; kept so existing code compiles.
type SyntheticSecretKeyRef = SecretKeyRef

// SyntheticCookie is one cookie injected into a browser check
type SyntheticCookie struct {
	// Name is the cookie's name
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// ValueFrom is the Secret key holding the cookie's value
	ValueFrom SyntheticSecretKeyRef `json:"valueFrom"`

	// Domain is the domain the cookie applies to
	// +kubebuilder:validation:MinLength=1
	Domain string `json:"domain"`

	// Path is the path the cookie applies to (default /)
	// +optional
	Path string `json:"path,omitempty"`

	// HTTPOnly sets the HttpOnly flag
	// +optional
	HTTPOnly bool `json:"httpOnly,omitempty"`

	// Secure sets the Secure flag
	// +optional
	Secure bool `json:"secure,omitempty"`
}

// SyntheticVariable is one variable injected into the probe environment; exactly one of value and valueFrom is set
type SyntheticVariable struct {
	// Name matches [A-Za-z_][A-Za-z0-9_]* and must not start with _AUTH_
	// +kubebuilder:validation:Pattern="^[A-Za-z_][A-Za-z0-9_]*$"
	Name string `json:"name"`

	// Value is a plain value; a secure variable must take its value from a Secret instead
	// +optional
	Value string `json:"value,omitempty"`

	// ValueFrom is the Secret key holding the value
	// +optional
	ValueFrom *SyntheticSecretKeyRef `json:"valueFrom,omitempty"`

	// Secure masks the value in the UI
	// +optional
	Secure bool `json:"secure,omitempty"`

	// Example is the placeholder the UI shows for a secure variable
	// +optional
	Example string `json:"example,omitempty"`
}

// OpenObserveSyntheticStatus defines the observed state of an OpenObserve synthetic check
type OpenObserveSyntheticStatus struct {
	// Conditions represent the latest available observations of the check's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// SyntheticID is the ID OpenObserve assigned to the check
	// +optional
	SyntheticID string `json:"syntheticId,omitempty"`

	// Organization is the organization identifier the check lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// FolderID is the synthetics folder the check was last synced into
	// +optional
	FolderID string `json:"folderId,omitempty"`

	// LastSyncTime is when the check was last written to OpenObserve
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
// +kubebuilder:resource:shortName=o2synthetic

// OpenObserveSynthetic is a synthetic check that probes a target on a schedule
type OpenObserveSynthetic struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveSyntheticSpec   `json:"spec,omitempty"`
	Status OpenObserveSyntheticStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveSyntheticList contains a list of OpenObserveSynthetic
type OpenObserveSyntheticList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveSynthetic `json:"items"`
}

func (in *OpenObserveSyntheticSpec) DeepCopyInto(out *OpenObserveSyntheticSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Tags = copySlice(in.Tags)
	if in.Config != nil {
		out.Config = in.Config.DeepCopy()
	}
	out.Locations = copySlice(in.Locations)
	out.Destinations = copySlice(in.Destinations)
	out.WaitBeforeRetrySecs = copyPtr(in.WaitBeforeRetrySecs)
	out.AlertIfFails = copyPtr(in.AlertIfFails)
	if in.Auth != nil {
		out.Auth = new(SyntheticAuth)
		*out.Auth = *in.Auth
		out.Auth.SecretRef = copyPtr(in.Auth.SecretRef)
	}
	out.Cookies = copySlice(in.Cookies)
	if in.Variables != nil {
		out.Variables = make([]SyntheticVariable, len(in.Variables))
		for i := range in.Variables {
			out.Variables[i] = in.Variables[i]
			out.Variables[i].ValueFrom = copyPtr(in.Variables[i].ValueFrom)
		}
	}
}

func (in *OpenObserveSyntheticSpec) DeepCopy() *OpenObserveSyntheticSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSyntheticSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSyntheticStatus) DeepCopyInto(out *OpenObserveSyntheticStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	if in.Conditions != nil {
		out.Conditions = make([]metav1.Condition, len(in.Conditions))
		for i := range in.Conditions {
			in.Conditions[i].DeepCopyInto(&out.Conditions[i])
		}
	}
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveSyntheticStatus) DeepCopy() *OpenObserveSyntheticStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSyntheticStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSynthetic) DeepCopyInto(out *OpenObserveSynthetic) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveSynthetic) DeepCopy() *OpenObserveSynthetic {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSynthetic)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSynthetic) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveSyntheticList) DeepCopyInto(out *OpenObserveSyntheticList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveSynthetic, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveSyntheticList) DeepCopy() *OpenObserveSyntheticList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveSyntheticList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveSyntheticList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
