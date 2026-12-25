package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// PrometheusRuleBindingSpec selects PrometheusRule objects and supplies what a stock rule does not carry.
type PrometheusRuleBindingSpec struct {
	// ConfigRef references the Config containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create alerts in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// RuleSelector selects PrometheusRule objects by their metadata labels
	// +kubebuilder:validation:Required
	RuleSelector metav1.LabelSelector `json:"ruleSelector"`

	// NamespaceSelector selects namespaces to read rules from; other namespaces need O2_PROMRULE_CROSS_NAMESPACE_BINDINGS
	// +optional
	NamespaceSelector *metav1.LabelSelector `json:"namespaceSelector,omitempty"`

	// Folder is the alert folder name, created if missing; empty means the default folder
	// +optional
	Folder string `json:"folder,omitempty"`

	// Destinations are the names of existing OpenObserve destinations
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=10
	Destinations []string `json:"destinations"`

	// Template overrides every destination's template
	// +optional
	Template string `json:"template,omitempty"`

	// Tags are added to every alert, alongside the ownership tags
	// +optional
	Tags []string `json:"tags,omitempty"`

	// Defaults apply to every selected rule
	// +optional
	Defaults PrometheusRuleDefaults `json:"defaults,omitempty"`

	// RuleAnnotations is Use (the default) to apply each rule's openobserve.io/ or openobserve_ settings annotations, or Ignore
	// +kubebuilder:validation:Enum=Use;Ignore
	// +optional
	RuleAnnotations string `json:"ruleAnnotations,omitempty"`

	// Overrides tune alerts by Prometheus alert name; the first match wins
	// +optional
	Overrides []PrometheusRuleOverride `json:"overrides,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// PrometheusRuleDefaults are binding-wide settings.
type PrometheusRuleDefaults struct {
	// Enabled applies to newly created alerts only
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// PerSeries fires one alert per returned series, as Prometheus does
	// +optional
	PerSeries *bool `json:"perSeries,omitempty"`

	// NotifyOnRecovery sends one notification when a firing alert recovers
	// +optional
	NotifyOnRecovery *bool `json:"notifyOnRecovery,omitempty"`

	// Period is the look-back window, whole minutes
	// +optional
	Period string `json:"period,omitempty"`

	// Frequency overrides the rule group's evaluation interval
	// +optional
	Frequency string `json:"frequency,omitempty"`

	// Silence is the minimum time between notifications for a firing alert
	// +optional
	Silence string `json:"silence,omitempty"`

	// SeverityLabel is the rule label mapped to the alert priority
	// +optional
	SeverityLabel string `json:"severityLabel,omitempty"`

	// TagLabels are rule labels turned into <label>:<value> tags; unset means alert_group, empty disables
	// +optional
	TagLabels []string `json:"tagLabels,omitempty"`

	// SeverityPriority maps severity values to priorities 1 (most urgent) to 5, merged over the built-in map
	// +optional
	SeverityPriority map[string]int `json:"severityPriority,omitempty"`
}

// PrometheusRuleOverride tunes the alerts produced from rules with one alert name.
type PrometheusRuleOverride struct {
	// Alert is the Prometheus alert name to match exactly
	// +kubebuilder:validation:Required
	Alert string `json:"alert"`

	// +optional
	Silence string `json:"silence,omitempty"`

	// +optional
	Period string `json:"period,omitempty"`

	// +optional
	Frequency string `json:"frequency,omitempty"`

	// +optional
	PerSeries *bool `json:"perSeries,omitempty"`

	// +optional
	NotifyOnRecovery *bool `json:"notifyOnRecovery,omitempty"`

	// +optional
	Template *string `json:"template,omitempty"`

	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// +optional
	Priority *int `json:"priority,omitempty"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// +optional
	DedupFields []string `json:"dedupFields,omitempty"`
}

// PrometheusRuleBindingStatus is the observed state of a binding.
type PrometheusRuleBindingStatus struct {
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +optional
	Organization string `json:"organization,omitempty"`

	// SelectedRules is the number of PrometheusRule objects matched
	// +optional
	SelectedRules int `json:"selectedRules"`

	// AlertingRules is the number of alerting rules found in them
	// +optional
	AlertingRules int `json:"alertingRules"`

	// +optional
	RecordingRulesSkipped int `json:"recordingRulesSkipped"`

	// ManagedAlerts is the number of OpenObserve alerts carrying this binding's tag
	// +optional
	ManagedAlerts int `json:"managedAlerts"`

	// +optional
	FailedRules int `json:"failedRules"`

	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// Failures are the most recent translation or apply errors, capped at 20
	// +optional
	Failures []PrometheusRuleFailure `json:"failures,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// PrometheusRuleFailure names one rule that could not be applied.
type PrometheusRuleFailure struct {
	Rule   string `json:"rule"`
	Group  string `json:"group,omitempty"`
	Alert  string `json:"alert,omitempty"`
	Reason string `json:"reason"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=prb

// PrometheusRuleBinding syncs selected PrometheusRule objects into OpenObserve alerts.
type PrometheusRuleBinding struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PrometheusRuleBindingSpec   `json:"spec,omitempty"`
	Status PrometheusRuleBindingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// PrometheusRuleBindingList contains a list of PrometheusRuleBinding.
type PrometheusRuleBindingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PrometheusRuleBinding `json:"items"`
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleBindingSpec) DeepCopyInto(out *PrometheusRuleBindingSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	in.RuleSelector.DeepCopyInto(&out.RuleSelector)
	if in.NamespaceSelector != nil {
		out.NamespaceSelector = in.NamespaceSelector.DeepCopy()
	}
	out.Destinations = copyStrings(in.Destinations)
	out.Tags = copyStrings(in.Tags)
	in.Defaults.DeepCopyInto(&out.Defaults)
	if in.Overrides != nil {
		out.Overrides = make([]PrometheusRuleOverride, len(in.Overrides))
		for i := range in.Overrides {
			in.Overrides[i].DeepCopyInto(&out.Overrides[i])
		}
	}
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleDefaults) DeepCopyInto(out *PrometheusRuleDefaults) {
	*out = *in
	out.Enabled = copyBool(in.Enabled)
	out.PerSeries = copyBool(in.PerSeries)
	out.NotifyOnRecovery = copyBool(in.NotifyOnRecovery)
	out.TagLabels = copyStrings(in.TagLabels)
	if in.SeverityPriority != nil {
		out.SeverityPriority = make(map[string]int, len(in.SeverityPriority))
		for k, v := range in.SeverityPriority {
			out.SeverityPriority[k] = v
		}
	}
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleOverride) DeepCopyInto(out *PrometheusRuleOverride) {
	*out = *in
	if in.Template != nil {
		t := *in.Template
		out.Template = &t
	}
	out.Destinations = copyStrings(in.Destinations)
	if in.Priority != nil {
		p := *in.Priority
		out.Priority = &p
	}
	out.Enabled = copyBool(in.Enabled)
	out.PerSeries = copyBool(in.PerSeries)
	out.NotifyOnRecovery = copyBool(in.NotifyOnRecovery)
	out.DedupFields = copyStrings(in.DedupFields)
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleBindingStatus) DeepCopyInto(out *PrometheusRuleBindingStatus) {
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
	if in.Failures != nil {
		out.Failures = make([]PrometheusRuleFailure, len(in.Failures))
		copy(out.Failures, in.Failures)
	}
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleBinding) DeepCopyInto(out *PrometheusRuleBinding) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

// DeepCopy returns a deep copy of the receiver.
func (in *PrometheusRuleBinding) DeepCopy() *PrometheusRuleBinding {
	if in == nil {
		return nil
	}
	out := new(PrometheusRuleBinding)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *PrometheusRuleBinding) DeepCopyObject() runtime.Object {
	return in.DeepCopy()
}

// DeepCopyInto copies the receiver into out.
func (in *PrometheusRuleBindingList) DeepCopyInto(out *PrometheusRuleBindingList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]PrometheusRuleBinding, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy returns a deep copy of the receiver.
func (in *PrometheusRuleBindingList) DeepCopy() *PrometheusRuleBindingList {
	if in == nil {
		return nil
	}
	out := new(PrometheusRuleBindingList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *PrometheusRuleBindingList) DeepCopyObject() runtime.Object {
	return in.DeepCopy()
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func copyBool(in *bool) *bool {
	if in == nil {
		return nil
	}
	b := *in
	return &b
}
