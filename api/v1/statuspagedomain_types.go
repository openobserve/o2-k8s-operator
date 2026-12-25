package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveStatusPageDomainSpec defines the desired state of a status page custom domain
type OpenObserveStatusPageDomainSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization the page lives in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// StatusPageRef names a StatusPage resource in this namespace; exactly one of statusPageRef and statusPageId is set
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	// +optional
	StatusPageRef string `json:"statusPageRef,omitempty"`

	// StatusPageID is the ID of a status page the operator does not manage; server IDs are printable ASCII, never . or ..
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern=`^([!-\-/-~]|[!-\-/-~][!-~]|\.[!-\-/-~]|[!-~]{3,})$`
	// +optional
	StatusPageID string `json:"statusPageId,omitempty"`

	// Domain is the hostname to serve the page on, such as status.example.com
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`
	Domain string `json:"domain"`

	// Adopt takes over this organization's existing claim on the hostname instead of reporting DomainExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OpenObserveStatusPageDomainStatus defines the observed state of a status page custom domain
type OpenObserveStatusPageDomainStatus struct {
	// Conditions represent the latest available observations of the claim's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// DomainID is the ID OpenObserve assigned to the claim
	// +optional
	DomainID string `json:"domainId,omitempty"`

	// StatusPageID is the page the claim serves
	// +optional
	StatusPageID string `json:"statusPageId,omitempty"`

	// Organization is the organization identifier the claim lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// Endpoint is the normalized Config endpoint of the server the claim was made on; deletion never reaches another server
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// DNSRecord is the record to publish: TXT in proxy TLS mode, CNAME with built-in TLS
	// +optional
	DNSRecord *StatusPageDNSRecord `json:"dnsRecord,omitempty"`

	// VerificationState is pending, verified or failed
	// +optional
	VerificationState string `json:"verificationState,omitempty"`

	// FailureReason says why the last verification failed
	// +optional
	FailureReason string `json:"failureReason,omitempty"`

	// ServingState is where serving the page on the hostname stands, such as waiting_for_dns or serving
	// +optional
	ServingState string `json:"servingState,omitempty"`

	// IsHolder is true when this organization holds the hostname; only a holder is served
	// +optional
	IsHolder bool `json:"isHolder,omitempty"`

	// LastCheckedAt is when OpenObserve last checked the record
	// +optional
	LastCheckedAt *metav1.Time `json:"lastCheckedAt,omitempty"`

	// VerifiedAt is when the claim was verified
	// +optional
	VerifiedAt *metav1.Time `json:"verifiedAt,omitempty"`

	// ExpiresAt is when an unverified claim is released
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// LastVerifyTime is when the operator last asked OpenObserve to verify the claim
	// +optional
	LastVerifyTime *metav1.Time `json:"lastVerifyTime,omitempty"`

	// LastSyncTime is when the claim was last read from OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// StatusPageDNSRecord is a DNS record to publish
type StatusPageDNSRecord struct {
	// Type is TXT or CNAME
	Type string `json:"type"`

	// Name is the record's name
	Name string `json:"name"`

	// Value is the record's value
	Value string `json:"value"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2statuspagedomain

// OpenObserveStatusPageDomain is a custom hostname a status page is served on, once its DNS record proves ownership
type OpenObserveStatusPageDomain struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveStatusPageDomainSpec   `json:"spec,omitempty"`
	Status OpenObserveStatusPageDomainStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveStatusPageDomainList contains a list of OpenObserveStatusPageDomain
type OpenObserveStatusPageDomainList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveStatusPageDomain `json:"items"`
}

func (in *OpenObserveStatusPageDomainSpec) DeepCopyInto(out *OpenObserveStatusPageDomainSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
}

func (in *OpenObserveStatusPageDomainSpec) DeepCopy() *OpenObserveStatusPageDomainSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageDomainSpec)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageDomainStatus) DeepCopyInto(out *OpenObserveStatusPageDomainStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	out.DNSRecord = copyPtr(in.DNSRecord)
	out.LastCheckedAt = in.LastCheckedAt.DeepCopy()
	out.VerifiedAt = in.VerifiedAt.DeepCopy()
	out.ExpiresAt = in.ExpiresAt.DeepCopy()
	out.LastVerifyTime = in.LastVerifyTime.DeepCopy()
	out.LastSyncTime = in.LastSyncTime.DeepCopy()
}

func (in *OpenObserveStatusPageDomainStatus) DeepCopy() *OpenObserveStatusPageDomainStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageDomainStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageDomain) DeepCopyInto(out *OpenObserveStatusPageDomain) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveStatusPageDomain) DeepCopy() *OpenObserveStatusPageDomain {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageDomain)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageDomain) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveStatusPageDomainList) DeepCopyInto(out *OpenObserveStatusPageDomainList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveStatusPageDomain, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveStatusPageDomainList) DeepCopy() *OpenObserveStatusPageDomainList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveStatusPageDomainList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveStatusPageDomainList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
