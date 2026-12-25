package controller

import (
	"context"
	"fmt"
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

const anomalyAlertFinalizer = "openobserve.ai/anomalyalert-finalizer"

// AnomalyAlertReconciler reconciles an OpenObserveAnomalyAlert object
type AnomalyAlertReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=anomalyalerts,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=anomalyalerts/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=anomalyalerts/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the anomaly alert an AnomalyAlert resource declares.
func (r *AnomalyAlertReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	a := &o2operator.OpenObserveAnomalyAlert{}
	if err := r.Get(ctx, req.NamespacedName, a); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, a, anomalyAlertFinalizer, r.dryRunKind(a)); handled {
		return result, err
	}
	if !a.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, a)
	}
	if !controllerutil.ContainsFinalizer(a, anomalyAlertFinalizer) {
		controllerutil.AddFinalizer(a, anomalyAlertFinalizer)
		if err := r.Update(ctx, a); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, a.Spec.ConfigRef, a.Namespace, a.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, a, reason, err)
	}
	if a.Status.AnomalyID != "" && a.Status.ObservedGeneration == a.Generation && !resyncDue(a.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	var id, action, folderID string
	// A first sync checks the feature before the folder, which would otherwise be created where the feature is missing.
	if a.Status.AnomalyID == "" {
		_, err = o2.ListAnomalies(ctx, org)
	}
	if err == nil {
		if folderID, err = resolveFolderID(o2, org, "alerts", a.Spec.FolderName, a.Spec.FolderID); err != nil {
			return ctrl.Result{}, r.fail(ctx, a, o2operator.ReasonFolderError, err)
		}
		id, action, err = r.write(ctx, a, o2, org, folderID)
	}
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, a)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, a, o2operator.ReasonSyncFailed, err)
	}
	a.Status.AnomalyID, a.Status.Organization, a.Status.FolderID = id, org, folderID
	a.Status.ScheduleInterval = a.Spec.ScheduleInterval
	if stored, err := o2.GetAnomaly(ctx, org, id); err == nil && stored != nil {
		a.Status.IsTrained, a.Status.TrainingStatus, a.Status.LastError = stored.IsTrained, stored.StatusLabel(), ""
		if stored.LastError != nil {
			a.Status.LastError = *stored.LastError
		}
	}
	a.Status.ObservedGeneration = a.Generation
	a.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionTrue, action, fmt.Sprintf("anomaly alert %q synced as %s", a.Spec.Name, id))
	if err := r.Status().Update(ctx, a); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Anomaly alert synced", "name", a.Spec.Name, "anomalyID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates, adopts or updates the anomaly alert and returns its ID and the action taken.
func (r *AnomalyAlertReconciler) write(ctx context.Context, a *o2operator.OpenObserveAnomalyAlert, o2 *openobserve.Client, org, folderID string) (string, string, error) {
	id, action, sentSchedule := a.Status.AnomalyID, o2operator.ReasonUpdated, a.Status.ScheduleInterval
	if id == "" {
		existing, err := o2.FindAnomalies(ctx, org, a.Spec.Name)
		if err != nil {
			return "", "", err
		}
		switch {
		case len(existing) > 0 && !a.Spec.Adopt:
			return "", "", &blocked{o2operator.ReasonAnomalyAlertExists,
				fmt.Sprintf("an anomaly alert named %q already exists; set spec.adopt: true to manage it", a.Spec.Name)}
		case len(existing) > 1:
			return "", "", fmt.Errorf("%d anomaly alerts are named %q; adopt needs exactly one", len(existing), a.Spec.Name)
		case len(existing) == 1:
			id, action, sentSchedule = existing[0].AnomalyID, o2operator.ReasonAdopted, existing[0].ScheduleInterval
		}
	}
	if id != "" {
		current, err := o2.GetAnomaly(ctx, org, id)
		if err != nil {
			return "", "", err
		}
		if current == nil {
			id = ""
		} else if current.StreamName != a.Spec.StreamName {
			return "", "", &blocked{o2operator.ReasonStreamMismatch, fmt.Sprintf("anomaly alert %s reads stream %q, not %q; the stream cannot change",
				id, current.StreamName, a.Spec.StreamName)}
		}
	}
	if id == "" {
		created, err := o2.CreateAnomaly(ctx, org, openobserve.AnomalyFromSpec(&a.Spec, folderID, true, true))
		return created, o2operator.ReasonCreated, err
	}
	body := openobserve.AnomalyFromSpec(&a.Spec, folderID, false, sentSchedule != a.Spec.ScheduleInterval)
	return id, action, o2.UpdateAnomaly(ctx, org, id, body)
}

// finalize deletes the anomaly alert from OpenObserve before the resource goes.
func (r *AnomalyAlertReconciler) finalize(ctx context.Context, a *o2operator.OpenObserveAnomalyAlert) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(a, anomalyAlertFinalizer) {
		return ctrl.Result{}, nil
	}
	if a.Status.AnomalyID != "" {
		reason, err := remoteDelete(ctx, r.Client, a.Spec.ConfigRef, a, a.Spec.Org, "anomaly alert", func(o2 *openobserve.Client) error {
			return o2.DeleteAnomaly(ctx, a.Status.Organization, a.Status.AnomalyID)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, a, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(a, anomalyAlertFinalizer)
	return ctrl.Result{}, r.Update(ctx, a)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *AnomalyAlertReconciler) fail(ctx context.Context, a *o2operator.OpenObserveAnomalyAlert, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionFalse, reason, err.Error()) || a.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, a); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) {
		return nil
	}
	return err
}

// SetupWithManager sets up the controller with the Manager
func (r *AnomalyAlertReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveAnomalyAlert{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
