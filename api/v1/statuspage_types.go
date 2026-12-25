package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// StatusPagePasswordLabel must be "true" on a Secret before the operator sends one of its keys as a page password.
const StatusPagePasswordLabel = "openobserve.ai/status-page-password"

// OpenObserveStatusPageSpec defines the desired state of an OpenObserve status page
type OpenObserveStatusPageSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the page in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Adopt takes over an existing page with the same name instead of reporting StatusPageExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// Name is the page's title
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// Description is shown under the title
	// +optional
	Description string `json:"description,omitempty"`

	// Visibility is draft (not published), public, or password (published behind passwordSecretRef)
	// +kubebuilder:validation:Enum=draft;public;password
	// +kubebuilder:default=draft
	// +optional
	Visibility string `json:"visibility,omitempty"`

	// PasswordSecretRef is the Secret key holding the page password; set exactly when visibility is password
	// +optional
	PasswordSecretRef *StatusPageSecretKeyRef `json:"passwordSecretRef,omitempty"`

	// Branding sets the brand name, accent color, logo and favicon
	// +optional
	Branding *StatusPageBranding `json:"branding,omitempty"`

	// Display sets what the public page shows
	// +optional
	Display *StatusPageDisplay `json:"display,omitempty"`

	// ConfirmFailures is how many consecutive failed runs mark a component down, 1 to 10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	// +kubebuilder:default=2
	// +optional
	ConfirmFailures int32 `json:"confirmFailures,omitempty"`

	// ConfirmRecovery is how many consecutive passing runs mark a component up again, 1 to 10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	// +kubebuilder:default=2
	// +optional
	ConfirmRecovery int32 `json:"confirmRecovery,omitempty"`

	// ConfirmAfterSecs is how long a failure must last before it counts; once set, OpenObserve cannot unset it
	// +kubebuilder:validation:Minimum=0
	// +optional
	ConfirmAfterSecs *int64 `json:"confirmAfterSecs,omitempty"`

	// Components are the page's rows, in display order
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:XValidation:rule="self.all(c, self.exists_one(d, d.name == c.name))",message="component names must be unique; a component keeps its server ID and history by name"
	// +optional
	Components []StatusPageComponent `json:"components,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// StatusPageSecretKeyRef selects one key of a Secret in the page's namespace
type StatusPageSecretKeyRef struct {
	// Name is the Secret's name
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Key is the key holding the password (default password)
	// +kubebuilder:default=password
	// +optional
	Key string `json:"key,omitempty"`
}

// StatusPageBranding is how a page is branded
type StatusPageBranding struct {
	// BrandName replaces the organization name in the page header
	// +optional
	BrandName string `json:"brandName,omitempty"`

	// AccentColor is a #RRGGBB color
	// +kubebuilder:validation:Pattern="^#[0-9A-Fa-f]{6}$"
	// +optional
	AccentColor string `json:"accentColor,omitempty"`

	// LogoImage is the base64-encoded logo, at most 256 KiB; Enterprise only
	// +kubebuilder:validation:MaxLength=349528
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9+/]*={0,2}$`
	// +optional
	LogoImage string `json:"logoImage,omitempty"`

	// FaviconImage is the base64-encoded browser tab icon, at most 256 KiB; Enterprise only
	// +kubebuilder:validation:MaxLength=349528
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9+/]*={0,2}$`
	// +optional
	FaviconImage string `json:"faviconImage,omitempty"`
}

// StatusPageDisplay is what a public page shows
type StatusPageDisplay struct {
	// Noindex asks search engines not to index the page (default true)
	// +optional
	Noindex *bool `json:"noindex,omitempty"`

	// ShowUptimePercent shows each component's uptime percentage (default true)
	// +optional
	ShowUptimePercent *bool `json:"showUptimePercent,omitempty"`

	// ShowTimelineBars shows each component's daily history bars (default true)
	// +optional
	ShowTimelineBars *bool `json:"showTimelineBars,omitempty"`

	// ShowResponseTime shows each component's response time (default false)
	// +optional
	ShowResponseTime *bool `json:"showResponseTime,omitempty"`
}

// StatusPageComponent is one row of a page and the synthetic checks behind it
type StatusPageComponent struct {
	// Name is the row's label, unique in the page; renaming a component starts its history again
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// Description is shown with the row
	// +optional
	Description string `json:"description,omitempty"`

	// SyntheticRefs name Synthetic resources in this namespace whose checks the row shows
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	SyntheticRefs []string `json:"syntheticRefs,omitempty"`

	// SyntheticIDs are IDs of synthetic checks the operator does not manage
	// +kubebuilder:validation:MaxItems=100
	// +kubebuilder:validation:items:Pattern=`^([!-\-/-~]|[!-\-/-~][!-~]|\.[!-\-/-~]|[!-~]{3,})$`
	// +optional
	SyntheticIDs []string `json:"syntheticIds,omitempty"`
}

// OpenObserveStatusPageStatus defines the observed state of an OpenObserve status page
type OpenObserveStatusPageStatus struct {
	// Conditions represent the latest available observations of the page's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// StatusPageID is the ID OpenObserve assigned to the page
	// +optional
	StatusPageID string `json:"statusPageId,omitempty"`

	// Slug is the random part of the page's public address
	// +optional
	Slug string `json:"slug,omitempty"`

	// PublicURL is where the page is published, once its visibility is public or password
	// +optional
	PublicURL string `json:"publicURL,omitempty"`

	// Organization is the organization identifier the page lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the page was written to; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// Components are the server IDs of the page's components, kept so a sync updates them rather than recreating them
	// +optional
	Components []StatusPageComponentStatus `json:"components,omitempty"`

	// ComponentCount is how many components the page has
	// +optional
	ComponentCount int32 `json:"componentCount,omitempty"`

	// PasswordSecret is the version and key of the password Secret last sent, never its value
	// +optional
	PasswordSecret *StatusPageSecretVersion `json:"passwordSecret,omitempty"`

	// LastSyncTime is when the page was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// StatusPageComponentStatus is one component as OpenObserve stores it
type StatusPageComponentStatus struct {
	// Name is the component's name
	Name string `json:"name"`

	// ID is the ID OpenObserve assigned to the component
	// +optional
	ID string `json:"id,omitempty"`

	// CheckIDs are the synthetic check IDs last written for the component
	// +optional
	CheckIDs []string `json:"checkIds,omitempty"`
}

// StatusPageSecretVersion identifies one version of a Secret
type StatusPageSecretVersion struct {
	// UID is the Secret's UID
	// +optional
	UID string `json:"uid,omitempty"`

	// ResourceVersion is the Secret's resourceVersion
	// +optional
	ResourceVersion string `json:"resourceVersion,omitempty"`

	// Key is the Secret key the password was read from
	// +optional
	Key string `json:"key,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2statuspage

// OpenObserveStatusPage is a public status page showing the state of synthetic checks
type OpenObserveStatusPage struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveStatusPageSpec   `json:"spec,omitempty"`
	Status OpenObserveStatusPageStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveStatusPageList contains a list of OpenObserveStatusPage
type OpenObserveStatusPageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveStatusPage `json:"items"`
}

func (in *OpenObserveStatusPageSpec) DeepCopyInto(out *OpenObserveStatusPageSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.PasswordSecretRef = copyPtr(in.PasswordSecretRef)
	out.Branding = copyPtr(in.Branding)
	if in.Display != nil {
		out.Display = &StatusPageDisplay{Noindex: copyPtr(in.Display.Noindex), ShowUptimePercent: copyPtr(in.Display.ShowUptimePercent),
			ShowTimelineBars: copyPtr(in.Display.ShowTimelineBars), ShowResponseTime: copyPtr(in.Display.ShowResponseTime)}
	}
	out.ConfirmAfterSecs = copyPtr(in.ConfirmAfterSecs)
	if in.Components != nil {
		out.Components = make([]StatusPageComponent, len(in.Components))
		for i, c := range in.Components {
			out.Components[i] = c
			out.Components[i].SyntheticRefs = copySlice(c.SyntheticRefs)
			out.Components[i].SyntheticIDs = copySlice(c.SyntheticIDs)
		}
	}
}

func (in *OpenObserveStatusPageSpec) DeepCopy() *OpenObserveStatusPageSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageStatus) DeepCopyInto(out *OpenObserveStatusPageStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.Components != nil {
		out.Components = make([]StatusPageComponentStatus, len(in.Components))
		for i, c := range in.Components {
			out.Components[i] = c
			out.Components[i].CheckIDs = copySlice(c.CheckIDs)
		}
	}
	out.PasswordSecret = copyPtr(in.PasswordSecret)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveStatusPageStatus) DeepCopy() *OpenObserveStatusPageStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPage) DeepCopyInto(out *OpenObserveStatusPage) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveStatusPage) DeepCopy() *OpenObserveStatusPage {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPage)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPage) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveStatusPageList) DeepCopyInto(out *OpenObserveStatusPageList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveStatusPage, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveStatusPageList) DeepCopy() *OpenObserveStatusPageList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
