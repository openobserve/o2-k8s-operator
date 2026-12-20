package controller

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const alertCalibrationConfigFinalizer = "openobserve.ai/alertcalibrationconfig-finalizer"

// alertCalibrationHandler writes every field of the config; delete restores the defaults only with resetOnDelete.
type alertCalibrationHandler struct{}

// NewAlertCalibrationConfigReconciler returns the AlertCalibrationConfig controller.
func NewAlertCalibrationConfigReconciler(c client.Client, scheme *runtime.Scheme, resync time.Duration, observeOnly bool) *OrgSingletonReconciler {
	return &OrgSingletonReconciler{Client: c, Scheme: scheme, ResyncInterval: resync, ObserveOnly: observeOnly, handler: alertCalibrationHandler{}}
}

func (alertCalibrationHandler) kind() string      { return "AlertCalibrationConfig" }
func (alertCalibrationHandler) finalizer() string { return alertCalibrationConfigFinalizer }
func (alertCalibrationHandler) newObject() orgSingleton {
	return &o2operator.OpenObserveAlertCalibrationConfig{}
}
func (alertCalibrationHandler) newList() client.ObjectList {
	return &o2operator.OpenObserveAlertCalibrationConfigList{}
}

func (alertCalibrationHandler) read(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) (map[string]interface{}, map[string]interface{}, error) {
	got, err := o2.GetAlertCalibrationConfig(ctx, org)
	if err != nil {
		return nil, nil, err
	}
	return alertCalibrationByName(alertCalibrationBody(&obj.(*o2operator.OpenObserveAlertCalibrationConfig).Spec)), alertCalibrationByName(*got), nil
}

func (alertCalibrationHandler) write(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) error {
	return o2.PutAlertCalibrationConfig(ctx, org, alertCalibrationBody(&obj.(*o2operator.OpenObserveAlertCalibrationConfig).Spec))
}

func (alertCalibrationHandler) release(ctx context.Context, o2 *openobserve.Client, org string, obj orgSingleton) error {
	if !obj.(*o2operator.OpenObserveAlertCalibrationConfig).Spec.ResetOnDelete {
		return nil
	}
	err := o2.PutAlertCalibrationConfig(ctx, org, openobserve.AlertCalibrationConfig{Enabled: openobserve.AlertCalibrationDefaultEnabled,
		FrequencyMinutes: openobserve.AlertCalibrationDefaultFrequency, WindowMinutes: openobserve.AlertCalibrationDefaultWindow})
	if openobserve.IsFeatureDisabled(err) {
		// Nothing can be reset while the feature is off, and refusing would keep the resource forever.
		log.FromContext(ctx).Info("Alert calibration is switched off; the config keeps its values", "error", err.Error())
		return nil
	}
	return err
}

// alertCalibrationBody is the spec with the server defaults for unset fields.
func alertCalibrationBody(s *o2operator.OpenObserveAlertCalibrationConfigSpec) openobserve.AlertCalibrationConfig {
	out := openobserve.AlertCalibrationConfig{Enabled: openobserve.AlertCalibrationDefaultEnabled,
		FrequencyMinutes: openobserve.AlertCalibrationDefaultFrequency, WindowMinutes: openobserve.AlertCalibrationDefaultWindow}
	if s.Enabled != nil {
		out.Enabled = *s.Enabled
	}
	if s.FrequencyMinutes != nil {
		out.FrequencyMinutes = *s.FrequencyMinutes
	}
	if s.WindowMinutes != nil {
		out.WindowMinutes = *s.WindowMinutes
	}
	return out
}

func alertCalibrationByName(c openobserve.AlertCalibrationConfig) map[string]interface{} {
	return map[string]interface{}{"enabled": c.Enabled, "frequencyMinutes": c.FrequencyMinutes, "windowMinutes": c.WindowMinutes}
}
