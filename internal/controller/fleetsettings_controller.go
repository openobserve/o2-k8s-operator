package controller

import (
	"context"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const fleetSettingsFinalizer = "openobserve.ai/fleetsettings-finalizer"

// fleetBuiltinDefaults are the server's built-in fleet defaults (FleetSettings::builtin), which a null field means.
var fleetBuiltinDefaults = openobserve.FleetSettings{
	HeartbeatIntervalSecs: ptrTo[int64](30), OfflineHeartbeats: ptrTo[int64](3), RetentionDays: ptrTo[int64](30),
	OfflineRatioPercent: ptrTo[int64](20), PhaseTimeoutSecs: ptrTo[int64](1800),
	Gate: &openobserve.FleetGate{ObserveSecs: 600, WindowSecs: 300, PassPercent: 95},
}

// fleetSettingsHandler replaces the organization's fleet settings, as its PUT does.
type fleetSettingsHandler struct{}

// NewFleetSettingsReconciler returns the FleetSettings controller.
func NewFleetSettingsReconciler(c client.Client, scheme *runtime.Scheme, resync time.Duration, observeOnly bool) *OrgSingletonReconciler {
	return &OrgSingletonReconciler{Client: c, Scheme: scheme, ResyncInterval: resync, ObserveOnly: observeOnly, handler: fleetSettingsHandler{}}
}

func (fleetSettingsHandler) kind() string            { return "FleetSettings" }
func (fleetSettingsHandler) finalizer() string       { return fleetSettingsFinalizer }
func (fleetSettingsHandler) newObject() orgSingleton { return &o2operator.OpenObserveFleetSettings{} }
func (fleetSettingsHandler) newList() client.ObjectList {
	return &o2operator.OpenObserveFleetSettingsList{}
}

func (fleetSettingsHandler) read(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) (map[string]interface{}, map[string]interface{}, error) {
	got, err := o2.GetFleetOrgSettings(ctx, org)
	if err != nil {
		return nil, nil, err
	}
	want := fleetOrgSettingsBody(&obj.(*o2operator.OpenObserveFleetSettings).Spec)
	want.FleetDefaults = fleetWithDefaults(want.FleetDefaults)
	got.FleetDefaults = fleetWithDefaults(got.FleetDefaults)
	return fleetOrgSettingsByName(want), fleetOrgSettingsByName(*got), nil
}

func (fleetSettingsHandler) write(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) error {
	return o2.PutFleetOrgSettings(ctx, org, fleetOrgSettingsBody(&obj.(*o2operator.OpenObserveFleetSettings).Spec))
}

func (fleetSettingsHandler) release(ctx context.Context, o2 *openobserve.Client, org string, obj orgSingleton) error {
	if !obj.(*o2operator.OpenObserveFleetSettings).Spec.ResetOnDelete {
		return nil
	}
	// PUT replaces every field, and an empty body is the defaults.
	err := o2.PutFleetOrgSettings(ctx, org, openobserve.FleetOrgSettings{RestrictedComponents: []string{}})
	if openobserve.IsFeatureDisabled(err) {
		log.FromContext(ctx).Info("Fleet management is switched off; the fleet settings keep their values", "error", err.Error())
		return nil
	}
	return err
}

// fleetOrgSettingsBody is the PUT for the spec; an unset field is null, the server's built-in default.
func fleetOrgSettingsBody(s *o2operator.OpenObserveFleetSettingsSpec) openobserve.FleetOrgSettings {
	return openobserve.FleetOrgSettings{
		TargetCollectorVersion: s.TargetCollectorVersion,
		RestrictedComponents:   append([]string{}, s.RestrictedComponents...),
		FleetDefaults:          fleetSettingsAPI(s.FleetDefaults),
	}
}

// fleetSettingsAPI converts settings to the API form; nil is every field null.
func fleetSettingsAPI(v *o2operator.FleetSettingsValues) openobserve.FleetSettings {
	if v == nil {
		return openobserve.FleetSettings{}
	}
	out := openobserve.FleetSettings{HeartbeatIntervalSecs: v.HeartbeatIntervalSecs, OfflineHeartbeats: v.OfflineHeartbeats,
		RetentionDays: v.RetentionDays, OfflineRatioPercent: v.OfflineRatioPercent, PhaseTimeoutSecs: v.PhaseTimeoutSecs}
	if v.Gate != nil {
		out.Gate = &openobserve.FleetGate{ObserveSecs: v.Gate.ObserveSecs, WindowSecs: v.Gate.WindowSecs, PassPercent: v.Gate.PassPercent}
	}
	return out
}

// fleetWithDefaults fills null fields with the built-in defaults, which is what the server stores for them.
func fleetWithDefaults(s openobserve.FleetSettings) openobserve.FleetSettings {
	d := fleetBuiltinDefaults
	if s.HeartbeatIntervalSecs != nil {
		d.HeartbeatIntervalSecs = s.HeartbeatIntervalSecs
	}
	if s.OfflineHeartbeats != nil {
		d.OfflineHeartbeats = s.OfflineHeartbeats
	}
	if s.RetentionDays != nil {
		d.RetentionDays = s.RetentionDays
	}
	if s.OfflineRatioPercent != nil {
		d.OfflineRatioPercent = s.OfflineRatioPercent
	}
	if s.PhaseTimeoutSecs != nil {
		d.PhaseTimeoutSecs = s.PhaseTimeoutSecs
	}
	if s.Gate != nil {
		d.Gate = s.Gate
	}
	return d
}

// fleetOrgSettingsByName keys the settings by spec field name; restricted components compare as a set.
func fleetOrgSettingsByName(s openobserve.FleetOrgSettings) map[string]interface{} {
	comps := append([]string{}, s.RestrictedComponents...)
	sort.Strings(comps)
	return map[string]interface{}{
		"targetCollectorVersion": s.TargetCollectorVersion,
		"restrictedComponents":   comps,
		"fleetDefaults":          fleetSettingsByName(s.FleetDefaults),
	}
}

// fleetSettingsByName is the settings in the spec's field names.
func fleetSettingsByName(s openobserve.FleetSettings) o2operator.FleetSettingsValues {
	out := o2operator.FleetSettingsValues{HeartbeatIntervalSecs: s.HeartbeatIntervalSecs, OfflineHeartbeats: s.OfflineHeartbeats,
		RetentionDays: s.RetentionDays, OfflineRatioPercent: s.OfflineRatioPercent, PhaseTimeoutSecs: s.PhaseTimeoutSecs}
	if s.Gate != nil {
		out.Gate = &o2operator.FleetGate{ObserveSecs: s.Gate.ObserveSecs, WindowSecs: s.Gate.WindowSecs, PassPercent: s.Gate.PassPercent}
	}
	return out
}

func ptrTo[T any](v T) *T { return &v }
