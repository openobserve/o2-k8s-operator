package webhook

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const orgWebhookConsentAnnotation = "openobserve.ai/org-wide-kinds"

var (
	orgCollectorVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	orgComponentType    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,62}$`)
	orgFleetConfigID    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// OrgValidator validates an org kind: the O2_ENABLE_ORG_KINDS gate, the Config's consent, the spec, and one per organization.
type OrgValidator struct {
	Client  client.Client
	decoder admission.Decoder
	// Kind names the kind in messages.
	Kind string
	// Enabled is whether O2_ENABLE_ORG_KINDS turns the kind on.
	Enabled bool
	// newObject returns an empty object of the kind.
	newObject func() client.Object
	// parts returns the spec, for the unchanged-spec shortcut, the Config reference and spec.org.
	parts func(client.Object) (interface{}, o2operator.ConfigReference, string)
	// specErrors returns what OpenObserve or the operator refuses in the spec.
	specErrors func(client.Object) []string
	// changeErrors, when set, returns the changes from old the server cannot apply.
	changeErrors func(old, obj client.Object) []string
	// newList, when set, makes the kind a singleton: a create sharing (endpoint, organization) with another object is refused.
	newList func() client.ObjectList
}

// Handle admits a create or spec change only for an enabled kind on a consenting Config; metadata changes and deletes always pass.
func (v *OrgValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	obj := v.newObject()
	if err := v.decoder.Decode(req, obj); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		return admission.Allowed("")
	}
	spec, ref, specOrg := v.parts(obj)
	var errs []string
	if req.Operation == "UPDATE" {
		old := v.newObject()
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil {
			// Finalizer and other metadata changes must pass even while the kind is off, or nothing could be cleaned up.
			if oldSpec, _, _ := v.parts(old); equality.Semantic.DeepEqual(oldSpec, spec) {
				return admission.Allowed("")
			}
			if v.changeErrors != nil {
				errs = append(errs, v.changeErrors(old, obj)...)
			}
		}
	}
	if !v.Enabled {
		return admission.Denied(fmt.Sprintf("%s is an org-wide kind and is off in this operator; a cluster admin enables it with O2_ENABLE_ORG_KINDS (Helm: config.orgKinds)", v.Kind))
	}
	errs = append(errs, v.specErrors(obj)...)
	if len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, ref, obj.GetNamespace())
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if !orgWebhookConsented(config) {
		return admission.Denied(fmt.Sprintf("Config %s/%s does not allow org-wide kinds: the owner of its credentials adds \"org\" to its annotation %s",
			config.Namespace, config.Name, orgWebhookConsentAnnotation))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if v.newList != nil && req.Operation == "CREATE" {
		holder, err := v.holder(ctx, obj, orgWebhookEndpoint(config.Spec.Endpoint), orgFirst(specOrg, config.Spec.Organization))
		if err != nil {
			return admission.Errored(http.StatusInternalServerError, err)
		}
		if holder != "" {
			return admission.Denied(fmt.Sprintf("%s %s already manages organization %s on this server; an organization has one %s",
				v.Kind, holder, orgFirst(specOrg, config.Spec.Organization), v.Kind))
		}
	}
	return admission.Allowed("")
}

// InjectDecoder injects the decoder
func (v *OrgValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}

// holder returns namespace/name of an object of the kind, in any namespace, that manages (endpoint, org).
func (v *OrgValidator) holder(ctx context.Context, self client.Object, endpoint, org string) (string, error) {
	list := v.newList()
	if err := v.Client.List(ctx, list); err != nil {
		return "", fmt.Errorf("failed to list the %s objects: %w", v.Kind, err)
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		o, ok := item.(orgWebhookSingleton)
		if !ok || (o.GetNamespace() == self.GetNamespace() && o.GetName() == self.GetName()) {
			continue
		}
		e, g := v.key(ctx, o)
		if e == endpoint && strings.EqualFold(g, org) {
			return o.GetNamespace() + "/" + o.GetName(), nil
		}
	}
	return "", nil
}

// key is the (endpoint, organization) an existing object manages: its status when synced, else its spec and Config.
func (v *OrgValidator) key(ctx context.Context, o orgWebhookSingleton) (string, string) {
	ref, specOrg, _ := o.SingletonRef()
	st := o.SingletonStatus()
	endpoint, org := st.Endpoint, st.Organization
	if endpoint == "" || org == "" {
		ns := ref.Namespace
		if ns == "" {
			ns = o.GetNamespace()
		}
		config := &o2operator.OpenObserveConfig{}
		if err := v.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: ref.Name}, config); err == nil {
			endpoint = orgFirst(endpoint, orgWebhookEndpoint(config.Spec.Endpoint))
			org = orgFirst(org, specOrg, config.Spec.Organization)
		}
	}
	return endpoint, orgFirst(org, specOrg)
}

// orgWebhookSingleton is the view of a singleton the one-per-organization check reads.
type orgWebhookSingleton interface {
	client.Object
	SingletonRef() (o2operator.ConfigReference, string, string)
	SingletonStatus() *o2operator.OrgSingletonStatus
}

// NewOrgSettingsValidator validates OrgSettings resources.
func NewOrgSettingsValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "OrgSettings", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveOrgSettings{} },
		newList:   func() client.ObjectList { return &o2operator.OpenObserveOrgSettingsList{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveOrgSettings).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string {
			return orgSettingsSpecErrors(&o.(*o2operator.OpenObserveOrgSettings).Spec)
		},
	}
}

// NewAlertCalibrationConfigValidator validates AlertCalibrationConfig resources.
func NewAlertCalibrationConfigValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "AlertCalibrationConfig", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveAlertCalibrationConfig{} },
		newList:   func() client.ObjectList { return &o2operator.OpenObserveAlertCalibrationConfigList{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveAlertCalibrationConfig).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string {
			return alertCalibrationSpecErrors(&o.(*o2operator.OpenObserveAlertCalibrationConfig).Spec)
		},
	}
}

// NewFleetSettingsValidator validates FleetSettings resources.
func NewFleetSettingsValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "FleetSettings", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveFleetSettings{} },
		newList:   func() client.ObjectList { return &o2operator.OpenObserveFleetSettingsList{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveFleetSettings).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string {
			return fleetSettingsSpecErrors(&o.(*o2operator.OpenObserveFleetSettings).Spec)
		},
	}
}

// NewOncallRoutingConfigValidator validates OncallRoutingConfig resources.
func NewOncallRoutingConfigValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "OncallRoutingConfig", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveOncallRoutingConfig{} },
		newList:   func() client.ObjectList { return &o2operator.OpenObserveOncallRoutingConfigList{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveOncallRoutingConfig).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string {
			return oncallRoutingSpecErrors(&o.(*o2operator.OpenObserveOncallRoutingConfig).Spec)
		},
	}
}

// NewFleetConfigValidator validates FleetConfig resources.
func NewFleetConfigValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "FleetConfig", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveFleetConfig{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveFleetConfig).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string { return fleetConfigSpecErrors(o.(*o2operator.OpenObserveFleetConfig)) },
		changeErrors: func(old, o client.Object) []string {
			a, b := old.(*o2operator.OpenObserveFleetConfig), o.(*o2operator.OpenObserveFleetConfig)
			var errs []string
			if a.EffectiveConfigID() != b.EffectiveConfigID() {
				errs = append(errs, "spec.configId: the configuration's ID cannot change; create a new FleetConfig")
			}
			if a.Spec.Description != b.Spec.Description {
				errs = append(errs, "spec.description: OpenObserve cannot change a configuration's description; create a new FleetConfig")
			}
			return errs
		},
	}
}

// NewFleetValidator validates Fleet resources.
func NewFleetValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "Fleet", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveFleet{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveFleet).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string { return fleetSpecErrors(&o.(*o2operator.OpenObserveFleet).Spec) },
	}
}

// NewFleetTokenValidator validates FleetToken resources.
func NewFleetTokenValidator(c client.Client, enabled bool) *OrgValidator {
	return &OrgValidator{Client: c, Kind: "FleetToken", Enabled: enabled,
		newObject: func() client.Object { return &o2operator.OpenObserveFleetToken{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference, string) {
			s := o.(*o2operator.OpenObserveFleetToken).Spec
			return s, s.ConfigRef, s.Org
		},
		specErrors: func(o client.Object) []string {
			return fleetTokenSpecErrors(&o.(*o2operator.OpenObserveFleetToken).Spec)
		},
		changeErrors: func(old, o client.Object) []string {
			a, b := old.(*o2operator.OpenObserveFleetToken).Spec, o.(*o2operator.OpenObserveFleetToken).Spec
			if a.Name != b.Name || a.FleetRef != b.FleetRef || a.FleetID != b.FleetID ||
				!equality.Semantic.DeepEqual(a.ExpiresInDays, b.ExpiresInDays) || !equality.Semantic.DeepEqual(a.MaxUses, b.MaxUses) {
				return []string{"spec: OpenObserve cannot change an enrollment token; name, fleetRef, fleetId, expiresInDays and maxUses are fixed, so create a new FleetToken"}
			}
			return nil
		},
	}
}

// orgSettingsSpecErrors mirrors terraform's openobserve_org_settings validators.
func orgSettingsSpecErrors(s *o2operator.OpenObserveOrgSettingsSpec) []string {
	var errs []string
	if v := s.ScrapeInterval; v != nil && (*v < 1 || *v > 4294967295) {
		errs = append(errs, fmt.Sprintf("spec.scrapeInterval: %d must be between 1 and 4294967295", *v))
	}
	if v := s.MaxSeriesPerQuery; v != nil && (*v < 1000 || *v > 1000000) {
		errs = append(errs, fmt.Sprintf("spec.maxSeriesPerQuery: %d must be between 1000 and 1000000", *v))
	}
	for name, v := range map[string]*string{"traceIdFieldName": s.TraceIDFieldName, "spanIdFieldName": s.SpanIDFieldName} {
		if v != nil && *v == "" {
			errs = append(errs, "spec."+name+": must not be empty")
		}
	}
	if s.CrossLinks != nil {
		for i, l := range *s.CrossLinks {
			if l.Name == "" || len(l.Name) > 256 {
				errs = append(errs, fmt.Sprintf("spec.crossLinks[%d].name: must be 1 to 256 bytes", i))
			}
			if l.URL == "" {
				errs = append(errs, fmt.Sprintf("spec.crossLinks[%d].url: must not be empty", i))
			}
			for _, f := range l.Fields {
				if f == "" {
					errs = append(errs, fmt.Sprintf("spec.crossLinks[%d].fields: a field must not be empty", i))
				}
			}
		}
	}
	return errs
}

// alertCalibrationSpecErrors mirrors terraform's openobserve_alert_calibration_config bounds.
func alertCalibrationSpecErrors(s *o2operator.OpenObserveAlertCalibrationConfigSpec) []string {
	var errs []string
	if v := s.FrequencyMinutes; v != nil && (*v < 60 || *v > 43200) {
		errs = append(errs, fmt.Sprintf("spec.frequencyMinutes: %d must be between 60 and 43200", *v))
	}
	if v := s.WindowMinutes; v != nil && (*v < 1 || *v > 129600) {
		errs = append(errs, fmt.Sprintf("spec.windowMinutes: %d must be between 1 and 129600", *v))
	}
	return errs
}

// fleetSettingsSpecErrors mirrors terraform's openobserve_fleet_settings validators, duplicate components included.
func fleetSettingsSpecErrors(s *o2operator.OpenObserveFleetSettingsSpec) []string {
	var errs []string
	if v := s.TargetCollectorVersion; v != nil && !orgCollectorVersion.MatchString(*v) {
		errs = append(errs, fmt.Sprintf("spec.targetCollectorVersion: %q must be MAJOR.MINOR.PATCH, such as 0.163.1, with no leading v or zeros", *v))
	}
	seen := map[string]string{}
	for _, c := range s.RestrictedComponents {
		if !orgComponentType.MatchString(c) {
			errs = append(errs, fmt.Sprintf("spec.restrictedComponents: %q must be letters, digits and _, starting with a letter, at most 63 characters", c))
			continue
		}
		key := strings.ReplaceAll(strings.ToLower(c), "_", "")
		if prev, dup := seen[key]; dup {
			errs = append(errs, fmt.Sprintf("spec.restrictedComponents: %q and %q are the same component to the server, which ignores case and _; list one", prev, c))
		}
		seen[key] = c
	}
	return append(errs, fleetValuesErrors("spec.fleetDefaults", s.FleetDefaults)...)
}

// fleetValuesErrors checks the bounds the server enforces on fleet settings (FleetSettings::validate).
func fleetValuesErrors(field string, v *o2operator.FleetSettingsValues) []string {
	if v == nil {
		return nil
	}
	var errs []string
	check := func(name string, p *int64, lo, hi int64) {
		if p != nil && (*p < lo || *p > hi) {
			errs = append(errs, fmt.Sprintf("%s.%s: %d must be between %d and %d", field, name, *p, lo, hi))
		}
	}
	check("heartbeatIntervalSecs", v.HeartbeatIntervalSecs, 5, 3600)
	check("offlineHeartbeats", v.OfflineHeartbeats, 1, 100)
	check("retentionDays", v.RetentionDays, 0, 3650)
	check("offlineRatioPercent", v.OfflineRatioPercent, 1, 100)
	check("phaseTimeoutSecs", v.PhaseTimeoutSecs, 60, 86400)
	if g := v.Gate; g != nil {
		check("gate.observeSecs", &g.ObserveSecs, 0, 86400)
		check("gate.windowSecs", &g.WindowSecs, 30, 86400)
		check("gate.passPercent", &g.PassPercent, 1, 100)
	}
	return errs
}

// oncallRoutingSpecErrors requires exactly one way to name the default team.
func oncallRoutingSpecErrors(s *o2operator.OpenObserveOncallRoutingConfigSpec) []string {
	set := 0
	for _, v := range []string{s.DefaultTeamRef, s.DefaultTeamID, s.DefaultTeamName} {
		if v != "" {
			set++
		}
	}
	var errs []string
	if set != 1 {
		errs = append(errs, "spec: set exactly one of defaultTeamRef, defaultTeamId and defaultTeamName")
	}
	if s.DefaultTeamID != strings.TrimSpace(s.DefaultTeamID) {
		errs = append(errs, "spec.defaultTeamId: has leading or trailing whitespace")
	}
	return errs
}

// fleetConfigSpecErrors mirrors terraform's openobserve_fleet_config validators.
func fleetConfigSpecErrors(fc *o2operator.OpenObserveFleetConfig) []string {
	var errs []string
	id := fc.EffectiveConfigID()
	if !orgFleetConfigID.MatchString(id) {
		errs = append(errs, fmt.Sprintf("spec.configId: %q must be 1 to 63 lowercase letters, digits and -, starting with a letter or digit", id))
	}
	if id == "new" || id == "validate" {
		errs = append(errs, fmt.Sprintf("spec.configId: %q is reserved", id))
	}
	if len([]rune(fc.Spec.Description)) > 1024 || len([]rune(fc.Spec.Message)) > 1024 {
		errs = append(errs, "spec.description and spec.message: at most 1024 characters each")
	}
	if strings.TrimSpace(fc.Spec.YAML) == "" {
		errs = append(errs, "spec.yaml: must not be empty")
	}
	return append(errs, placeholderErrors(openobserve.FleetConfigPlaceholderPaths(fc.Spec))...)
}

// fleetSpecErrors mirrors terraform's openobserve_fleet validators.
func fleetSpecErrors(s *o2operator.OpenObserveFleetSpec) []string {
	var errs []string
	switch {
	case s.Name != strings.TrimSpace(s.Name):
		errs = append(errs, fmt.Sprintf("spec.name: %q has leading or trailing whitespace", s.Name))
	case s.Name == "default":
		errs = append(errs, "spec.name: default is the built-in fleet, which cannot be managed")
	case len([]rune(s.Name)) > 256:
		errs = append(errs, "spec.name: at most 256 characters")
	}
	if s.FleetConfigRef != "" && s.ConfigID != "" {
		errs = append(errs, "spec.fleetConfigRef and spec.configId: set one, not both")
	}
	if s.ConfigVersion != nil && s.FleetConfigRef == "" && s.ConfigID == "" {
		errs = append(errs, "spec.configVersion: needs spec.fleetConfigRef or spec.configId")
	}
	return append(errs, fleetValuesErrors("spec.settings", s.Settings)...)
}

// fleetTokenSpecErrors mirrors terraform's openobserve_fleet_token validators.
func fleetTokenSpecErrors(s *o2operator.OpenObserveFleetTokenSpec) []string {
	var errs []string
	if s.Name != strings.TrimSpace(s.Name) || s.Name == "" {
		errs = append(errs, fmt.Sprintf("spec.name: %q must be non-empty with no leading or trailing whitespace", s.Name))
	}
	if len([]rune(s.Name)) > 240 {
		errs = append(errs, "spec.name: at most 240 characters, leaving room for the rotation suffix")
	}
	if s.FleetRef != "" && s.FleetID != "" {
		errs = append(errs, "spec.fleetRef and spec.fleetId: set one, not both")
	}
	if v := s.ExpiresInDays; v != nil && (*v < 1 || *v > 3650) {
		errs = append(errs, fmt.Sprintf("spec.expiresInDays: %d must be between 1 and 3650", *v))
	}
	if v := s.MaxUses; v != nil && *v < 1 {
		errs = append(errs, fmt.Sprintf("spec.maxUses: %d must be at least 1", *v))
	}
	if s.TokenSecretRef.Name == "" {
		errs = append(errs, "spec.tokenSecretRef.name: required; the token is returned only once and is kept only in this Secret")
	}
	return errs
}

// orgWebhookConsented reports whether the Config's annotation lists org.
func orgWebhookConsented(config *o2operator.OpenObserveConfig) bool {
	for _, t := range strings.Split(config.Annotations[orgWebhookConsentAnnotation], ",") {
		if strings.TrimSpace(t) == "org" {
			return true
		}
	}
	return false
}

// orgWebhookEndpoint normalizes an endpoint exactly as the controller does: lowercase scheme and host, no trailing slash.
func orgWebhookEndpoint(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/")
}

func orgFirst(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
