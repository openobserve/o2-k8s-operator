package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const fleetConfigFinalizer = "openobserve.ai/fleetconfig-finalizer"

// FleetConfigReconciler reconciles an OpenObserveFleetConfig: it validates each new yaml and publishes it as the next version.
type FleetConfigReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
	ObserveOnly    bool
}

// Reconcile creates the configuration, publishes a version for every yaml change and deletes it once nothing uses it.
func (r *FleetConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	fc := &o2operator.OpenObserveFleetConfig{}
	if err := r.Get(ctx, req.NamespacedName, fc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if r.ObserveOnly {
		return orgObserveOnlyStop(ctx, r.Client, fc, "FleetConfig")
	}
	if !fc.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, fc)
	}
	if !controllerutil.ContainsFinalizer(fc, fleetConfigFinalizer) {
		controllerutil.AddFinalizer(fc, fleetConfigFinalizer)
		if err := r.Update(ctx, fc); err != nil {
			return ctrl.Result{}, err
		}
	}
	if b := unresolvedCredentials(openobserve.FleetConfigPlaceholderPaths(fc.Spec)); b != nil {
		return orgFail(ctx, r.Client, fc, b.reason, b)
	}
	config, reason, err := orgConfig(ctx, r.Client, fc.Spec.ConfigRef, fc.Namespace)
	if err != nil {
		return orgFail(ctx, r.Client, fc, reason, err)
	}
	hash := fleetYAMLHash(fc.Spec.YAML)
	if fc.Status.ConfigID != "" && fc.Status.YAMLHash == hash && fc.Status.ObservedGeneration == fc.Generation && !resyncDue(fc.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	o2, org, reason, err := orgConnect(ctx, r.Client, config, fc.Spec.Org, false)
	if err != nil {
		return orgFail(ctx, r.Client, fc, reason, err)
	}
	action, err := r.write(ctx, fc, o2, org, hash)
	if err != nil {
		return orgFail(ctx, r.Client, fc, "SyncFailed", err)
	}
	fc.Status.ObservedGeneration = fc.Generation
	fc.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&fc.Status.Conditions, fc.Generation, metav1.ConditionTrue, action,
		fmt.Sprintf("fleet configuration %s at version %d", fc.Status.ConfigID, fc.Status.Version))
	if err := r.Status().Update(ctx, fc); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Fleet configuration synced", "configID", fc.Status.ConfigID, "version", fc.Status.Version, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates or adopts the configuration and publishes the yaml when it is not the latest version.
func (r *FleetConfigReconciler) write(ctx context.Context, fc *o2operator.OpenObserveFleetConfig, o2 *openobserve.Client, org, hash string) (string, error) {
	id := fc.EffectiveConfigID()
	existing, err := o2.GetFleetConfig(ctx, org, id)
	if err != nil {
		return "", err
	}
	action := "Updated"
	switch {
	case existing == nil:
		if err := fleetValidate(ctx, o2, org, fc.Spec.YAML); err != nil {
			return "", err
		}
		if err := o2.CreateFleetConfig(ctx, org, id, fc.Spec.Description, fc.Spec.YAML); err != nil {
			if openobserve.IsFleetConflict(err) {
				return "", &blocked{"FleetConfigExists", fmt.Sprintf("a fleet configuration %q already exists; set spec.adopt: true to manage it", id)}
			}
			return "", err
		}
		fc.Status.ConfigID, fc.Status.Organization, fc.Status.Version, fc.Status.YAMLHash = id, org, 0, ""
		action = "Created"
	case fc.Status.ConfigID == "":
		if !fc.Spec.Adopt {
			return "", &blocked{"FleetConfigExists", fmt.Sprintf("a fleet configuration %q already exists; set spec.adopt: true to manage it", id)}
		}
		fc.Status.ConfigID, fc.Status.Organization, fc.Status.Version = id, org, existing.LatestVersion
		action = "Adopted"
		if existing.LatestVersion > 0 {
			latest, err := o2.FleetConfigVersionYAML(ctx, org, id, existing.LatestVersion)
			if err != nil {
				return "", err
			}
			if latest == fc.Spec.YAML {
				fc.Status.YAMLHash = hash
			}
		}
	case existing.LatestVersion != fc.Status.Version:
		// A version published outside Kubernetes is replaced by the spec's yaml as the next version.
		fc.Status.YAMLHash = ""
	}
	if fc.Status.YAMLHash == hash && fc.Status.Version > 0 {
		return action, nil
	}
	if action != "Created" {
		if err := fleetValidate(ctx, o2, org, fc.Spec.YAML); err != nil {
			return "", err
		}
	}
	version, err := o2.PublishFleetConfigVersion(ctx, org, id, fc.Spec.YAML, fc.Spec.Message)
	if issues, ok := openobserve.FleetValidationIssues(err); ok {
		return "", &blocked{"ValidationFailed", "OpenObserve refused to publish the yaml: " + strings.Join(issues.Errors(), "; ")}
	}
	if err != nil {
		return "", err
	}
	fc.Status.Version, fc.Status.YAMLHash = version, hash
	if action == "Updated" {
		action = "Published"
	}
	return action, nil
}

// finalize deletes the configuration; while a fleet, collector or rollout uses it the server refuses, and the finalizer stays.
func (r *FleetConfigReconciler) finalize(ctx context.Context, fc *o2operator.OpenObserveFleetConfig) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(fc, fleetConfigFinalizer) {
		return ctrl.Result{}, nil
	}
	if fc.Status.ConfigID != "" {
		reason, err := remoteDelete(ctx, r.Client, fc.Spec.ConfigRef, fc.Namespace, fc.Spec.Org, "fleet configuration", func(o2 *openobserve.Client) error {
			return o2.DeleteFleetConfig(ctx, fc.Status.Organization, fc.Status.ConfigID)
		})
		if openobserve.IsFleetInUse(err) {
			reason, err = "ConfigInUse", &blocked{"ConfigInUse", fmt.Sprintf("OpenObserve keeps fleet configuration %s while a fleet, collector or rollout uses it; "+
				"move or delete those first, the delete is retried: %s", fc.Status.ConfigID, openobserve.OncallMessage(err))}
		}
		if err != nil {
			return orgFail(ctx, r.Client, fc, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(fc, fleetConfigFinalizer)
	return ctrl.Result{}, r.Update(ctx, fc)
}

// SetupWithManager sets up the controller with the Manager
func (r *FleetConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveFleetConfig{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// fleetValidate runs the server's validation; any error finding stops the publish.
func fleetValidate(ctx context.Context, o2 *openobserve.Client, org, yaml string) error {
	issues, err := o2.ValidateFleetConfig(ctx, org, yaml)
	if err != nil {
		return err
	}
	if errs := issues.Errors(); len(errs) > 0 {
		return &blocked{"ValidationFailed", "OpenObserve refuses this collector configuration, so nothing was published: " + strings.Join(errs, "; ")}
	}
	return nil
}

func fleetYAMLHash(yaml string) string {
	sum := sha256.Sum256([]byte(yaml))
	return hex.EncodeToString(sum[:])
}
