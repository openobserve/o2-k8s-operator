package main

import (
	"fmt"
	"os"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	o2controller "github.com/openobserve/o2-k8s-operator/v2/internal/controller"
	o2webhook "github.com/openobserve/o2-k8s-operator/v2/internal/webhook"
)

// orgKind ties one org kind's controller, dormant stand-in and webhook together.
type orgKind struct {
	name      string
	path      string
	newObject func() client.Object
	setup     func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error
	validator func(c client.Client, enabled bool) *o2webhook.OrgValidator
}

// orgKinds lists the org kinds in O2_ENABLE_ORG_KINDS order.
var orgKinds = []orgKind{
	{"OrgSettings", "/validate-openobserve-ai-v1alpha1-openobserveorgsettings",
		func() client.Object { return &o2operator.OpenObserveOrgSettings{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return o2controller.NewOrgSettingsReconciler(mgr.GetClient(), mgr.GetScheme(), resync, observeOnly).SetupWithManager(mgr)
		}, o2webhook.NewOrgSettingsValidator},
	{"AlertCalibrationConfig", "/validate-openobserve-ai-v1alpha1-openobservealertcalibrationconfig",
		func() client.Object { return &o2operator.OpenObserveAlertCalibrationConfig{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return o2controller.NewAlertCalibrationConfigReconciler(mgr.GetClient(), mgr.GetScheme(), resync, observeOnly).SetupWithManager(mgr)
		}, o2webhook.NewAlertCalibrationConfigValidator},
	{"FleetSettings", "/validate-openobserve-ai-v1alpha1-openobservefleetsettings",
		func() client.Object { return &o2operator.OpenObserveFleetSettings{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return o2controller.NewFleetSettingsReconciler(mgr.GetClient(), mgr.GetScheme(), resync, observeOnly).SetupWithManager(mgr)
		}, o2webhook.NewFleetSettingsValidator},
	{"OncallRoutingConfig", "/validate-openobserve-ai-v1alpha1-openobserveoncallroutingconfig",
		func() client.Object { return &o2operator.OpenObserveOncallRoutingConfig{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return o2controller.NewOncallRoutingConfigReconciler(mgr.GetClient(), mgr.GetScheme(), resync, observeOnly).SetupWithManager(mgr)
		}, o2webhook.NewOncallRoutingConfigValidator},
	{"FleetConfig", "/validate-openobserve-ai-v1alpha1-openobservefleetconfig",
		func() client.Object { return &o2operator.OpenObserveFleetConfig{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return (&o2controller.FleetConfigReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), ResyncInterval: resync, ObserveOnly: observeOnly}).SetupWithManager(mgr)
		}, o2webhook.NewFleetConfigValidator},
	{"Fleet", "/validate-openobserve-ai-v1alpha1-openobservefleet",
		func() client.Object { return &o2operator.OpenObserveFleet{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return (&o2controller.FleetReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), ResyncInterval: resync, ObserveOnly: observeOnly}).SetupWithManager(mgr)
		}, o2webhook.NewFleetValidator},
	{"FleetToken", "/validate-openobserve-ai-v1alpha1-openobservefleettoken",
		func() client.Object { return &o2operator.OpenObserveFleetToken{} },
		func(mgr ctrl.Manager, resync time.Duration, observeOnly bool) error {
			return (&o2controller.FleetTokenReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), ResyncInterval: resync, ObserveOnly: observeOnly}).SetupWithManager(mgr)
		}, o2webhook.NewFleetTokenValidator},
}

// setupOrgKinds registers each org kind's controller, or its dormant stand-in when O2_ENABLE_ORG_KINDS leaves it off, and its webhook.
func setupOrgKinds(mgr ctrl.Manager, enableWebhooks bool, resync time.Duration) error {
	enabled, observeOnly, err := orgKindSettings(os.Getenv("O2_ENABLE_ORG_KINDS"), os.Getenv("O2_ORG_KINDS_OBSERVE_ONLY"))
	if err != nil {
		return err
	}
	setupLog.Info("Org-wide kinds", "enabled", enabled, "observeOnly", observeOnly)
	decoder := admission.NewDecoder(mgr.GetScheme())
	for _, k := range orgKinds {
		if _, err := mgr.GetRESTMapper().RESTMapping(schema.GroupKind{Group: o2operator.GroupVersion.Group, Kind: k.name}, o2operator.GroupVersion.Version); err != nil {
			// A controller for a kind whose CRD is not installed would stop the whole manager when its cache cannot sync.
			setupLog.Info("CRD not installed; the kind is skipped until the operator restarts after its CRD is applied", "kind", k.name, "error", err.Error())
			continue
		}
		if enabled[k.name] {
			err = k.setup(mgr, resync, observeOnly)
		} else {
			err = (&o2controller.OrgDormantReconciler{Client: mgr.GetClient(), Kind: k.name, NewObject: k.newObject}).SetupWithManager(mgr)
		}
		if err != nil {
			return fmt.Errorf("%s controller: %w", k.name, err)
		}
		if !enableWebhooks {
			continue
		}
		v := k.validator(mgr.GetClient(), enabled[k.name])
		if err := v.InjectDecoder(decoder); err != nil {
			return fmt.Errorf("%s webhook: %w", k.name, err)
		}
		mgr.GetWebhookServer().Register(k.path, &webhook.Admission{Handler: v})
		setupLog.Info("webhook registered", "path", k.path)
	}
	return nil
}

// orgKindSettings parses the two settings; a value it does not know stops the operator rather than guessing.
func orgKindSettings(kinds, observeOnly string) (map[string]bool, bool, error) {
	enabled, err := o2controller.ParseOrgKinds(kinds)
	if err != nil {
		return nil, false, err
	}
	observe, err := o2controller.ParseOrgObserveOnly(observeOnly)
	if err != nil {
		return nil, false, err
	}
	return enabled, observe, nil
}
