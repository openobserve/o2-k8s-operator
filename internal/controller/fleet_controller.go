package controller

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const fleetFinalizer = "openobserve.ai/fleet-finalizer"

// FleetReconciler reconciles an OpenObserveFleet: its name, its overrides and the configuration version it runs.
type FleetReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
	ObserveOnly    bool
}

// Reconcile creates, updates and deletes the fleet a Fleet resource declares.
func (r *FleetReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	fl := &o2operator.OpenObserveFleet{}
	if err := r.Get(ctx, req.NamespacedName, fl); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if r.ObserveOnly {
		clearPlanOutsideDryRun(fl)
		return orgObserveOnlyStop(ctx, r.Client, fl, "Fleet")
	}
	if handled, result, err := dryRunGate(ctx, r.Client, fl, fleetFinalizer, r.dryRunKind(fl)); handled {
		return result, err
	}
	if !fl.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, fl)
	}
	if !controllerutil.ContainsFinalizer(fl, fleetFinalizer) {
		controllerutil.AddFinalizer(fl, fleetFinalizer)
		if err := r.Update(ctx, fl); err != nil {
			return ctrl.Result{}, err
		}
	}
	config, reason, err := orgConfig(ctx, r.Client, fl.Spec.ConfigRef, fl.Namespace)
	if err != nil {
		return orgFail(ctx, r.Client, fl, reason, err)
	}
	o2, org, reason, err := orgConnect(ctx, r.Client, config, fl.Spec.Org, false)
	if err != nil {
		return orgFail(ctx, r.Client, fl, reason, err)
	}
	cfg, version, err := r.desired(ctx, fl, o2, org)
	if err != nil {
		return orgFail(ctx, r.Client, fl, o2operator.ReasonReferenceNotReady, err)
	}
	if fl.Status.FleetID != "" && fl.Status.ObservedGeneration == fl.Generation && fl.Status.DesiredConfig == cfg && fl.Status.DesiredVersion == version &&
		!resyncDue(fl.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, fl, o2, org, cfg, version)
	if err != nil {
		return orgFail(ctx, r.Client, fl, o2operator.ReasonSyncFailed, err)
	}
	fl.Status.ObservedGeneration = fl.Generation
	fl.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&fl.Status.Conditions, fl.Generation, metav1.ConditionTrue, action, fmt.Sprintf("fleet %q synced as %s", fl.Spec.Name, fl.Status.FleetID))
	if err := r.Status().Update(ctx, fl); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Fleet synced", "name", fl.Spec.Name, "fleetID", fl.Status.FleetID, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates or adopts the fleet, renames it, replaces its overrides and sets the version it runs.
func (r *FleetReconciler) write(ctx context.Context, fl *o2operator.OpenObserveFleet, o2 *openobserve.Client, org, cfg string, version int64) (string, error) {
	var current *openobserve.Fleet
	if fl.Status.FleetID != "" {
		f, err := o2.GetFleet(ctx, org, fl.Status.FleetID)
		if err != nil {
			return "", err
		}
		current = f
	}
	action := o2operator.ReasonUpdated
	if current == nil {
		id, err := o2.CreateFleet(ctx, org, fl.Spec.Name)
		switch {
		case openobserve.IsFleetConflict(err) && fl.Spec.Adopt:
			if current, err = o2.FindFleet(ctx, org, fl.Spec.Name); err != nil {
				return "", err
			}
			if current == nil {
				return "", fmt.Errorf("OpenObserve reports fleet %q exists but does not list it", fl.Spec.Name)
			}
			id, action = current.ID, o2operator.ReasonAdopted
		case openobserve.IsFleetConflict(err):
			return "", &blocked{o2operator.ReasonFleetExists, fmt.Sprintf("a fleet named %q already exists; set spec.adopt: true to manage it", fl.Spec.Name)}
		case err != nil:
			return "", err
		default:
			action = o2operator.ReasonCreated
		}
		fl.Status.FleetID, fl.Status.Organization = id, org
		fl.Status.DesiredConfig, fl.Status.DesiredVersion = "", 0
	} else if current.Name != fl.Spec.Name {
		if err := o2.RenameFleet(ctx, org, current.ID, fl.Spec.Name); err != nil {
			if openobserve.IsFleetConflict(err) {
				return "", &blocked{o2operator.ReasonNameTaken, fmt.Sprintf("another fleet is named %q", fl.Spec.Name)}
			}
			return "", err
		}
	}
	want := fleetSettingsAPI(fl.Spec.Settings)
	var have openobserve.FleetSettings
	if current != nil {
		have = current.Settings
	}
	if !reflect.DeepEqual(orgNormalize(want), orgNormalize(have)) {
		// PUT replaces every override, so a setting removed from the spec inherits the organization default again.
		if err := o2.PutFleetSettings(ctx, org, fl.Status.FleetID, want); err != nil {
			return "", err
		}
	}
	if cfg != "" {
		target := openobserve.FleetVersion{Config: cfg, Version: version}
		var running *openobserve.FleetVersion
		if current != nil {
			running = current.Desired()
		}
		if running == nil || *running != target {
			if err := o2.SetFleetDesired(ctx, org, fl.Status.FleetID, target); err != nil {
				return "", err
			}
		}
	}
	fl.Status.DesiredConfig, fl.Status.DesiredVersion = cfg, version
	return action, nil
}

// desired resolves the configuration and version the fleet runs; empty when the spec names none.
func (r *FleetReconciler) desired(ctx context.Context, fl *o2operator.OpenObserveFleet, o2 *openobserve.Client, org string) (string, int64, error) {
	s := fl.Spec
	switch {
	case s.FleetConfigRef != "":
		fc := &o2operator.OpenObserveFleetConfig{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: fl.Namespace, Name: s.FleetConfigRef}, fc); err != nil {
			if errors.IsNotFound(err) {
				return "", 0, &refNotReady{fmt.Sprintf("FleetConfig %s does not exist in namespace %s", s.FleetConfigRef, fl.Namespace)}
			}
			return "", 0, err
		}
		if err := referenceBlocked("FleetConfig "+s.FleetConfigRef, fc.Status.Conditions); err != nil {
			return "", 0, err
		}
		if fc.Status.ConfigID == "" || fc.Status.Version == 0 || !fc.DeletionTimestamp.IsZero() {
			return "", 0, &refNotReady{fmt.Sprintf("FleetConfig %s has no published version yet", s.FleetConfigRef)}
		}
		if fc.Status.Organization != "" && fc.Status.Organization != org {
			return "", 0, &blocked{o2operator.ReasonReferenceInOtherOrg, fmt.Sprintf("FleetConfig %s is in organization %s, not %s", s.FleetConfigRef, fc.Status.Organization, org)}
		}
		if s.ConfigVersion != nil {
			return fc.Status.ConfigID, *s.ConfigVersion, nil
		}
		return fc.Status.ConfigID, fc.Status.Version, nil
	case s.ConfigID != "":
		if s.ConfigVersion != nil {
			return s.ConfigID, *s.ConfigVersion, nil
		}
		c, err := o2.GetFleetConfig(ctx, org, s.ConfigID)
		if err != nil {
			return "", 0, err
		}
		if c == nil || c.LatestVersion == 0 {
			return "", 0, &refNotReady{fmt.Sprintf("fleet configuration %s does not exist or has no published version", s.ConfigID)}
		}
		return s.ConfigID, c.LatestVersion, nil
	}
	return "", 0, nil
}

// finalize deletes the fleet; the server refuses while collectors or unrevoked tokens remain, and the finalizer stays.
func (r *FleetReconciler) finalize(ctx context.Context, fl *o2operator.OpenObserveFleet) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(fl, fleetFinalizer) {
		return ctrl.Result{}, nil
	}
	if fl.Status.FleetID != "" {
		reason, err := remoteDelete(ctx, r.Client, fl.Spec.ConfigRef, fl, fl.Spec.Org, "fleet", func(o2 *openobserve.Client) error {
			return o2.DeleteFleet(ctx, fl.Status.Organization, fl.Status.FleetID)
		})
		if openobserve.IsFleetConflict(err) {
			reason, err = o2operator.ReasonFleetInUse, &blocked{o2operator.ReasonFleetInUse, fmt.Sprintf("OpenObserve keeps fleet %s while it holds collectors or unrevoked enrollment tokens; "+
				"delete its FleetTokens first, the delete is retried: %s", fl.Status.FleetID, openobserve.OncallMessage(err))}
		}
		if err != nil {
			return orgFail(ctx, r.Client, fl, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(fl, fleetFinalizer)
	return ctrl.Result{}, r.Update(ctx, fl)
}

// SetupWithManager sets up the controller with the Manager; a FleetConfig's new version requeues the fleets that run it.
func (r *FleetReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveFleet{}).
		Watches(&o2operator.OpenObserveFleetConfig{}, handler.EnqueueRequestsFromMapFunc(r.fleetsOfConfig)).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// fleetsOfConfig maps a FleetConfig to the Fleets of its namespace that reference it.
func (r *FleetReconciler) fleetsOfConfig(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveFleetList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, f := range list.Items {
		if f.Spec.FleetConfigRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: f.Namespace, Name: f.Name})
		}
	}
	return requestsFor(ctx, err, names)
}
