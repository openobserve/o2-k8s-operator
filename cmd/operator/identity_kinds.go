package main

import (
	"fmt"
	"os"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	o2controller "github.com/openobserve/o2-k8s-operator/v2/internal/controller"
	o2webhook "github.com/openobserve/o2-k8s-operator/v2/internal/webhook"
)

// identityKindsFromEnv reads O2_ENABLE_IDENTITY_KINDS; an unknown value is an error, so a typo never runs a kind the admin did not mean.
func identityKindsFromEnv() (map[string]bool, error) {
	return o2controller.ParseIdentityKinds(os.Getenv("O2_ENABLE_IDENTITY_KINDS"))
}

// setupIdentityKinds registers the four org-wide identity kinds: a real controller when enabled, a dormant one otherwise, and their webhooks.
func setupIdentityKinds(mgr ctrl.Manager, enableWebhooks bool, resync time.Duration) error {
	enabled, err := identityKindsFromEnv()
	if err != nil {
		return err
	}
	setupLog.Info("Identity kinds (O2_ENABLE_IDENTITY_KINDS)", "IngestionToken", enabled[o2controller.IdentityKindIngestionToken],
		"OpenObserveServiceAccount", enabled[o2controller.IdentityKindServiceAccount], "OpenObserveRole", enabled[o2controller.IdentityKindRole],
		"OpenObserveGroup", enabled[o2controller.IdentityKindGroup])
	c, scheme := mgr.GetClient(), mgr.GetScheme()
	kinds := []struct {
		kind      string
		newObject func() client.Object
		real      interface{ SetupWithManager(ctrl.Manager) error }
		path      string
		validator *o2webhook.IdentityValidator
	}{
		{o2controller.IdentityKindIngestionToken, func() client.Object { return &o2operator.OpenObserveIngestionToken{} },
			&o2controller.IngestionTokenReconciler{Client: c, Scheme: scheme, ResyncInterval: resync,
				Recorder: mgr.GetEventRecorderFor("ingestiontoken-controller")}, //nolint:staticcheck // controllers use the record.EventRecorder interface
			"/validate-openobserve-ai-v1alpha1-openobserveingestiontoken",
			o2webhook.NewIngestionTokenValidator(c, enabled[o2controller.IdentityKindIngestionToken])},
		{o2controller.IdentityKindServiceAccount, func() client.Object { return &o2operator.OpenObserveServiceAccount{} },
			&o2controller.ServiceAccountReconciler{Client: c, Scheme: scheme, ResyncInterval: resync},
			"/validate-openobserve-ai-v1alpha1-openobserveserviceaccount",
			o2webhook.NewServiceAccountValidator(c, enabled[o2controller.IdentityKindServiceAccount])},
		{o2controller.IdentityKindRole, func() client.Object { return &o2operator.OpenObserveRole{} },
			&o2controller.RoleReconciler{Client: c, Scheme: scheme, ResyncInterval: resync},
			"/validate-openobserve-ai-v1alpha1-openobserverole",
			o2webhook.NewRoleValidator(c, enabled[o2controller.IdentityKindRole])},
		{o2controller.IdentityKindGroup, func() client.Object { return &o2operator.OpenObserveGroup{} },
			&o2controller.GroupReconciler{Client: c, Scheme: scheme, ResyncInterval: resync},
			"/validate-openobserve-ai-v1alpha1-openobservegroup",
			o2webhook.NewGroupValidator(c, enabled[o2controller.IdentityKindGroup])},
	}
	for _, k := range kinds {
		r := k.real
		if !enabled[k.kind] {
			r = &o2controller.IdentityDormantReconciler{Client: c, Kind: k.kind, NewObject: k.newObject}
		}
		if err := r.SetupWithManager(mgr); err != nil {
			return fmt.Errorf("controller %s: %w", k.kind, err)
		}
		if !enableWebhooks {
			continue
		}
		if err := k.validator.InjectDecoder(admission.NewDecoder(scheme)); err != nil {
			return fmt.Errorf("webhook %s: %w", k.kind, err)
		}
		mgr.GetWebhookServer().Register(k.path, &webhook.Admission{Handler: k.validator})
		setupLog.Info("webhook registered", "path", k.path)
	}
	return nil
}
