package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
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

const sloFinalizer = "openobserve.ai/slo-finalizer"

// sloRetry is how long an SLO waits for its source alert, or before retrying a delete.
const sloRetry = 30 * time.Second

// SLOReconciler reconciles an OpenObserveSLO object
type SLOReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
	// Readback reads the SLO's measurement into status after a successful sync; nil reads nothing
	Readback *Readback
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=slos,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=slos/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=slos/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the OpenObserve SLO an SLO resource declares.
func (r *SLOReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	slo := &o2operator.OpenObserveSLO{}
	if err := r.Get(ctx, req.NamespacedName, slo); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if failed, result, err := r.Readback.clearStopped(ctx, r.Client, slo, sloLive(r.Readback, slo, slo.Status.Organization)); failed {
		return result, err
	}
	if handled, result, err := dryRunGate(ctx, r.Client, slo, sloFinalizer, r.dryRunKind(slo)); handled {
		return result, err
	}
	if !slo.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, slo)
	}
	if !controllerutil.ContainsFinalizer(slo, sloFinalizer) {
		controllerutil.AddFinalizer(slo, sloFinalizer)
		if err := r.Update(ctx, slo); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, slo.Spec.ConfigRef, slo.Namespace, slo.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, slo, reason, err)
	}
	source := ""
	if a := slo.Spec.SLI.Alert; a != nil {
		source = a.AlertID
		if a.AlertRef != "" {
			if source, err = alertRefID(ctx, r.Client, slo.Namespace, a.AlertRef, org); err != nil {
				return ctrl.Result{RequeueAfter: sloRetry}, r.fail(ctx, slo, o2operator.ReasonAlertNotReady, err)
			}
		}
	}
	// Ready is required too, so an SLO whose last reconcile failed syncs again once its Config recovers.
	if slo.Status.SloID != "" && slo.Status.ObservedGeneration == slo.Generation && slo.Status.SourceAlertID == source &&
		meta.IsStatusConditionTrue(slo.Status.Conditions, "Ready") && !resyncDue(slo.Status.LastSyncTime, r.ResyncInterval) {
		return r.Readback.readBack(ctx, r.Client, slo, o2, sloLive(r.Readback, slo, org), resyncFrom(slo.Status.LastSyncTime, r.ResyncInterval))
	}
	folderID, err := resolveFolderID(o2, org, "alerts", slo.Spec.FolderName, slo.Spec.FolderID)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, slo, o2operator.ReasonFolderError, err)
	}
	body, err := openobserve.SLOFromSpec(&slo.Spec, folderID, source)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, slo, o2operator.ReasonInvalidSpec, err)
	}

	id, action, err := r.write(ctx, slo, o2, org, body)
	if b, ok := err.(*blocked); ok {
		readyCondition(&slo.Status.Conditions, slo.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, slo)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, slo, o2operator.ReasonSyncFailed, err)
	}
	slo.Status.SloID, slo.Status.Organization, slo.Status.FolderID, slo.Status.SourceAlertID = id, org, folderID, source
	slo.Status.SliType = body.SliType
	if stored, err := o2.GetSLO(ctx, org, id, folderID); err == nil && stored != nil {
		slo.Status.SliType, slo.Status.DefinitionGeneration = stored.SliType, stored.DefinitionGeneration
	}
	slo.Status.ObservedGeneration = slo.Generation
	slo.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&slo.Status.Conditions, slo.Generation, metav1.ConditionTrue, action, fmt.Sprintf("SLO %q synced as %s", slo.Spec.Name, id))
	if err := r.Status().Update(ctx, slo); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("SLO synced", "name", slo.Spec.Name, "sloID", id, "action", action)
	return r.Readback.readBack(ctx, r.Client, slo, o2, sloLive(r.Readback, slo, org), resyncResult(r.ResyncInterval))
}

// write creates, adopts or updates the SLO and returns its ID and the action taken.
func (r *SLOReconciler) write(ctx context.Context, slo *o2operator.OpenObserveSLO, o2 *openobserve.Client, org string, body *openobserve.SLO) (string, string, error) {
	id, action, known := slo.Status.SloID, o2operator.ReasonUpdated, slo.Status.FolderID
	if id == "" {
		existing, err := o2.FindSLO(ctx, org, body.FolderID, body.Name)
		if err != nil {
			return "", "", err
		}
		if existing != nil {
			if !slo.Spec.Adopt {
				return "", "", &blocked{o2operator.ReasonSLOExists,
					fmt.Sprintf("an SLO named %q already exists in the folder; set spec.adopt: true to manage it", body.Name)}
			}
			id, action, known = existing.ID, o2operator.ReasonAdopted, existing.FolderID
		}
	}
	if id != "" {
		// An update of a deleted SLO fails validation before the server looks it up, so existence is checked first.
		current, err := o2.GetSLO(ctx, org, id, known)
		if err != nil {
			return "", "", err
		}
		if current == nil {
			id = ""
		} else if current.FolderID != "" {
			known = current.FolderID
		}
	}
	if id == "" {
		// An SLO this account could not update or delete afterwards is never created.
		if ok, err := o2.CanManageSLOs(ctx, org, body.FolderID); err != nil || !ok {
			if err == nil {
				err = &blocked{o2operator.ReasonSLOAccessDenied, "the Config's account may create SLOs but not read, update or delete one " +
					"(OpenObserve answers 403 to GET /slos/{id}); grant it alert permissions on the SLO's folder"}
			}
			return "", "", err
		}
		created, err := o2.CreateSLO(ctx, org, body)
		return created, o2operator.ReasonCreated, err
	}
	return id, action, o2.UpdateSLO(ctx, org, id, known, body)
}

// finalize deletes the SLO from OpenObserve, which also deletes the SLO alerts that watch it.
func (r *SLOReconciler) finalize(ctx context.Context, slo *o2operator.OpenObserveSLO) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(slo, sloFinalizer) {
		return ctrl.Result{}, nil
	}
	if slo.Status.SloID != "" {
		o2, _, _, err := connectOrg(ctx, r.Client, slo.Spec.ConfigRef, slo.Namespace, slo.Spec.Org)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, slo, fmt.Sprintf("SLO %s in organization %s", slo.Status.SloID, slo.Status.Organization), err):
			return keptResult(deleteReason(err), err, sloRetry), r.fail(ctx, slo, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		default:
			if err := r.deleteSLO(ctx, o2, slo); err != nil && keepFinalizer(ctx, r.Client, slo, "SLO "+slo.Status.SloID, err) {
				return keptResult(deleteReason(err), err, sloRetry), r.fail(ctx, slo, deleteReason(err), err)
			}
		}
	}
	controllerutil.RemoveFinalizer(slo, sloFinalizer)
	return ctrl.Result{}, r.Update(ctx, slo)
}

// deleteSLO deletes the SLO from the folder it is in now, which Enterprise authorizes the delete against.
func (r *SLOReconciler) deleteSLO(ctx context.Context, o2 *openobserve.Client, slo *o2operator.OpenObserveSLO) error {
	org := slo.Status.Organization
	current, err := o2.GetSLO(ctx, org, slo.Status.SloID, slo.Status.FolderID)
	if err != nil || current == nil {
		return err
	}
	return o2.DeleteSLO(ctx, org, slo.Status.SloID, orDefault(current.FolderID, slo.Status.FolderID))
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile waits for a reference.
func (r *SLOReconciler) fail(ctx context.Context, slo *o2operator.OpenObserveSLO, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&slo.Status.Conditions, slo.Generation, metav1.ConditionFalse, reason, err.Error()) || slo.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, slo); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || deleteKept(reason) {
		return nil
	}
	return err
}

// slosReferencing maps an Alert to the SLOs in its namespace whose alert indicator names it.
func (r *SLOReconciler) slosReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveSLOList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, s := range list.Items {
		if a := s.Spec.SLI.Alert; a != nil && a.AlertRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: s.Namespace, Name: s.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *SLOReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveSLO{}).
		Watches(&o2operator.OpenObserveAlert{}, handler.EnqueueRequestsFromMapFunc(r.slosReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
