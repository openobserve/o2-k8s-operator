package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const alertFinalizer = "openobserve.ai/finalizer"

// AlertReconciler reconciles an Alert object
type AlertReconciler struct {
	client.Client
	Scheme            *runtime.Scheme
	Concurrency       int           // Maximum number of concurrent reconciles
	ReconcileInterval time.Duration // How often to reconcile (default: 1 minute)
	// ResyncInterval is how often a synced alert is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
	// Recorder emits the FieldsDropped warning; nil records nothing
	Recorder record.EventRecorder
	// Readback reads the alert's live state into status after a successful sync; nil reads nothing
	Readback *Readback
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=slos,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

func (r *AlertReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveAlert instance
	alert := &o2operator.OpenObserveAlert{}
	err := r.Get(ctx, req.NamespacedName, alert)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("Alert resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Alert")
		return ctrl.Result{}, err
	}
	if failed, result, err := r.Readback.clearStopped(ctx, r.Client, alert, alertLive(r.Readback, alert, alert.Status.Organization)); failed {
		return result, err
	}
	if handled, result, err := dryRunGate(ctx, r.Client, alert, alertFinalizer, r.dryRunKind(alert)); handled {
		return result, err
	}

	// Handle deletion
	if !alert.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(alert, alertFinalizer) {
			// Delete the alert from OpenObserve
			// Every failure keeps the finalizer and is retried, unless its Config or Secret is gone or the namespace is being deleted.
			if err := r.deleteExternalAlert(ctx, alert); err != nil &&
				keepFinalizer(ctx, r.Client, alert, fmt.Sprintf("alert %s in organization %s", alert.Status.OpenObserveID, alert.Status.Organization), err) {
				// Check if the alert is in use (conflict error)
				if inUse(err) {
					log.Info("Alert cannot be deleted - it is in use",
						"alert", alert.Name,
						"error", err.Error())

					// The same refusal again is not written, so the retry does not rewrite the resource.
					if inUseFailure(&alert.Status.Conditions, alert.Generation, o2operator.ReasonAlertInUse, "Alert cannot be deleted from OpenObserve: "+err.Error()) {
						if updateErr := r.Status().Update(ctx, alert); updateErr != nil {
							log.Error(updateErr, "Failed to update status")
						}
					}

					return ctrl.Result{RequeueAfter: inUseRetry}, nil
				}

				if _, changed := deleteFailure(&alert.Status.Conditions, alert.Generation, err); changed {
					alert.Status.DeletionRetryCount++
					if updateErr := r.Status().Update(ctx, alert); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}
				}
				log.Info("Failed to delete external alert, will retry", "alert", alert.Name, "error", err.Error())
				return deleteRetry(err)
			}

			// Deletion successful, remove finalizer
			controllerutil.RemoveFinalizer(alert, alertFinalizer)
			if err := r.Update(ctx, alert); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(alert, alertFinalizer) {
		controllerutil.AddFinalizer(alert, alertFinalizer)
		if err := r.Update(ctx, alert); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Resolve the OpenObserveConfig
	config, err := r.resolveConfig(ctx, alert)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(alert, "ConfigResolved", metav1.ConditionFalse, o2operator.ReasonConfigNotFound, err.Error())
		r.setCondition(alert, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, alert); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(alert, "ConfigResolved", metav1.ConditionTrue, o2operator.ReasonConfigFound, fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(alert, "Ready", metav1.ConditionFalse, credentialsReason(err, o2operator.ReasonClientError), err.Error())
		if updateErr := r.Status().Update(ctx, alert); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	// Use alert's org if specified, otherwise use config's organization
	orgName := alert.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default" // Final fallback
	}

	// Resolve organization name to identifier
	org, err := o2Client.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		log.Error(err, "Failed to resolve organization", "orgName", orgName)
		r.setCondition(alert, "Ready", metav1.ConditionFalse, o2operator.ReasonOrgResolveFailed, err.Error())
		if updateErr := r.Status().Update(ctx, alert); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	server := serverOf(config)
	if alert.Status.OpenObserveID != "" && !sameServer(alert.Status.Endpoint, server) {
		// The recorded alert is on another server, which this client cannot reach; it is left there, not moved or deleted.
		log.Info("Config points at another server; the alert is synced there as a new one", "previousEndpoint", openobserve.CanonicalEndpoint(alert.Status.Endpoint))
		alert.Status.OpenObserveID, alert.Status.FolderID, alert.Status.Endpoint = "", "", ""
	}

	org, orgChanged := syncOrg(alert.Status.Organization, alert.Status.AppliedOrg, orgName, org)
	if orgChanged {
		log.Info("Organization changed, need to recreate alert",
			"oldOrg", alert.Status.Organization,
			"newOrg", org)
		if alert.Status.OpenObserveID != "" {
			log.Info("Deleting alert from old organization",
				"org", alert.Status.Organization,
				"alertID", alert.Status.OpenObserveID)
			if err := o2Client.DeleteAlertWithFolder(ctx, alert.Status.Organization, alert.Status.OpenObserveID, alert.Status.FolderID); err != nil {
				if !openobserve.IsNotFoundError(err) {
					log.Error(err, "Failed to delete alert from old organization", "org", alert.Status.Organization)
				}
			}
		}
		alert.Status.OpenObserveID = ""
		alert.Status.FolderID = ""
		alert.Status.Organization = org
	}

	// Persist the org and the configured name it came from before any sync, so a later name change is detectable.
	if alert.Status.Organization == "" || alert.Status.AppliedOrg != orgName {
		alert.Status.Organization = org
		alert.Status.AppliedOrg = orgName
		if err := r.Status().Update(ctx, alert); err != nil {
			log.Error(err, "Failed to update status with organization")
			return ctrl.Result{}, err
		}
	}

	sloID, err := r.resolveSloRef(ctx, alert, org)
	if err != nil {
		reason := o2operator.ReasonSloRefFailed
		if isRefNotReady(err) {
			reason = o2operator.ReasonSloNotReady
		}
		r.setCondition(alert, "Ready", metav1.ConditionFalse, reason, err.Error())
		if updateErr := r.Status().Update(ctx, alert); updateErr != nil && !errors.IsConflict(updateErr) {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	// Production-grade sync logic:
	// 1. Create if no ID exists (new alert)
	// 2. Update if generation changed (spec was modified)
	// The controller will reconcile based on ReconcileInterval (default 1 minute)
	// External deletions will be detected during update (404 error)
	needsSync := alert.Status.OpenObserveID == "" || alert.Status.Endpoint == "" || alert.Status.ObservedGeneration != alert.Generation ||
		alert.Status.SloID != sloID || !meta.IsStatusConditionTrue(alert.Status.Conditions, "Ready") || resyncDue(alert.Status.LastSyncTime, r.ResyncInterval)

	if !needsSync {
		// Already in sync - skip unnecessary API calls
		log.V(1).Info("Alert already in sync",
			"alert", alert.Name,
			"alertID", alert.Status.OpenObserveID,
			"generation", alert.Generation,
			"observedGeneration", alert.Status.ObservedGeneration)
	} else {
		// Create or update alert in OpenObserve
		if alert.Status.OpenObserveID == "" {
			// Adopt only a same-name alert in the target folder; another folder's alert is unrelated.
			folderID, err := o2Client.ResolveAlertFolderID(org, alert)
			if err != nil {
				return r.failSync(ctx, alert, o2operator.ReasonFolderError, err)
			}
			log.Info("Checking for existing alert", "alertName", alert.Spec.Name, "organization", org, "folderID", folderID)
			existing, err := o2Client.FindAlertByNameInFolder(org, folderID, alert.Spec.Name)
			if err != nil {
				// Only a successful lookup proves the name is free; creating on a failed one can duplicate the alert.
				return r.failSync(ctx, alert, o2operator.ReasonLookupFailed, err)
			}

			if existing != nil {
				log.Info("Found existing alert, adopting it", "alertID", existing.AlertID, "alertName", alert.Spec.Name)
				if err := o2Client.UpdateAlert(ctx, org, existing.AlertID, alert); err != nil {
					// Its ID is recorded only once the update is accepted, so deleting the resource meanwhile leaves it alone.
					return r.failSync(ctx, alert, o2operator.ReasonUpdateFailed, err)
				}
				alert.Status.OpenObserveID, alert.Status.FolderID, alert.Status.Endpoint = existing.AlertID, folderID, server
				alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				alert.Status.ObservedGeneration = alert.Generation
				r.setCondition(alert, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Adopted existing alert in OpenObserve")
				r.setCondition(alert, "Synced", metav1.ConditionTrue, o2operator.ReasonAdopted, fmt.Sprintf("Adopted alert with ID: %s", existing.AlertID))
			} else {
				// Create new alert
				log.Info("Creating alert in OpenObserve", "alert", alert.Name, "organization", org)
				resp, err := o2Client.CreateAlert(ctx, org, alert)
				if err != nil {
					log.Error(err, "Failed to create alert in OpenObserve")
					r.setCondition(alert, "Ready", metav1.ConditionFalse, o2operator.ReasonCreateFailed, err.Error())
					alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

					// Fetch fresh resource before updating status
					fresh := &o2operator.OpenObserveAlert{}
					if fetchErr := r.Get(ctx, types.NamespacedName{Name: alert.Name, Namespace: alert.Namespace}, fresh); fetchErr == nil {
						fresh.Status = alert.Status
						if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
							log.Error(updateErr, "Failed to update status")
						}
					}
					return ctrl.Result{}, err
				}

				// Update status with alert ID
				alertID := resp.ID
				if alertID == "" {
					alertID = alert.Spec.Name // Fallback to using the name as ID
				}
				alert.Status.OpenObserveID, alert.Status.FolderID, alert.Status.Endpoint = alertID, folderID, server
				alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				alert.Status.ObservedGeneration = alert.Generation
				r.setCondition(alert, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Alert created successfully in OpenObserve")
				r.setCondition(alert, "Synced", metav1.ConditionTrue, o2operator.ReasonCreated, fmt.Sprintf("Alert created with ID: %s", alertID))

				log.Info("Alert created successfully", "alertID", alertID)
			}
		} else {
			folderID, err := r.moveIfFolderChanged(ctx, o2Client, org, alert)
			if err != nil {
				return r.failSync(ctx, alert, o2operator.ReasonMoveFailed, err)
			}
			alert.Status.FolderID = folderID

			// Update existing alert
			log.Info("Updating alert in OpenObserve", "alert", alert.Name, "alertID", alert.Status.OpenObserveID, "organization", org)
			err = o2Client.UpdateAlert(ctx, org, alert.Status.OpenObserveID, alert)
			if err != nil {
				// Check if the alert was deleted externally (404 error)
				if openobserve.IsNotFoundError(err) {
					log.Info("Alert not found in OpenObserve (deleted externally), will recreate",
						"alertID", alert.Status.OpenObserveID,
						"alertName", alert.Spec.Name)

					// Clear the ID and retry creation
					alert.Status.OpenObserveID = ""

					// Create new alert
					log.Info("Creating alert in OpenObserve", "alert", alert.Name, "organization", org)
					resp, createErr := o2Client.CreateAlert(ctx, org, alert)
					if createErr != nil {
						log.Error(createErr, "Failed to recreate alert in OpenObserve")
						r.setCondition(alert, "Ready", metav1.ConditionFalse, o2operator.ReasonRecreateFailed, createErr.Error())
						alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

						// Update status
						fresh := &o2operator.OpenObserveAlert{}
						if fetchErr := r.Get(ctx, types.NamespacedName{Name: alert.Name, Namespace: alert.Namespace}, fresh); fetchErr == nil {
							fresh.Status = alert.Status
							if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
								log.Error(updateErr, "Failed to update status")
							}
						}
						return ctrl.Result{}, createErr
					}

					// Update status with new alert ID
					alertID := resp.ID
					if alertID == "" {
						alertID = alert.Spec.Name // Fallback to using the name as ID
					}
					alert.Status.OpenObserveID, alert.Status.Endpoint = alertID, server
					alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
					alert.Status.ObservedGeneration = alert.Generation
					r.setCondition(alert, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Alert recreated successfully in OpenObserve")
					r.setCondition(alert, "Synced", metav1.ConditionTrue, o2operator.ReasonRecreated, fmt.Sprintf("Alert recreated with ID: %s", alertID))

					log.Info("Alert recreated successfully after external deletion", "alertID", alertID)
				} else {
					// Other error - not a 404
					log.Error(err, "Failed to update alert in OpenObserve")
					r.setCondition(alert, "Ready", metav1.ConditionFalse, o2operator.ReasonUpdateFailed, err.Error())
					alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

					// Fetch fresh resource before updating status
					fresh := &o2operator.OpenObserveAlert{}
					if fetchErr := r.Get(ctx, types.NamespacedName{Name: alert.Name, Namespace: alert.Namespace}, fresh); fetchErr == nil {
						fresh.Status = alert.Status
						if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
							log.Error(updateErr, "Failed to update status")
						}
					}
					return ctrl.Result{}, err
				}
			} else {
				// Update successful
				alert.Status.Endpoint = server
				alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				alert.Status.ObservedGeneration = alert.Generation
				r.setCondition(alert, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Alert updated successfully in OpenObserve")
				r.setCondition(alert, "Synced", metav1.ConditionTrue, o2operator.ReasonUpdated, "Alert synchronized with OpenObserve")

				log.Info("Alert updated successfully")
			}
		}

		r.checkDroppedFields(ctx, o2Client, org, alert)
		alert.Status.SloID = sloID

		// A lost write of a just-created alert's ID would leave it unowned, so a conflict is retried on a fresh read.
		if err := writeStatusRetrying(ctx, r.Client, alert, func(fresh client.Object) {
			fresh.(*o2operator.OpenObserveAlert).Status = alert.Status
		}); err != nil {
			log.Error(err, "Failed to update status")
			return ctrl.Result{}, err
		}
		log.Info("Alert synced successfully")
	}

	// Determine reconcile interval (default 1 minute if not set)
	reconcileInterval := r.ReconcileInterval
	if reconcileInterval == 0 {
		reconcileInterval = 1 * time.Minute
	}

	return r.Readback.readBack(ctx, r.Client, alert, o2Client, alertLive(r.Readback, alert, org), ctrl.Result{RequeueAfter: reconcileInterval})
}

// moveIfFolderChanged moves the alert, keeping its ID and history, when the spec targets another folder; it returns that folder
func (r *AlertReconciler) moveIfFolderChanged(ctx context.Context, o2Client *openobserve.Client, org string, alert *o2operator.OpenObserveAlert) (string, error) {
	log := log.FromContext(ctx)
	desired, err := o2Client.ResolveAlertFolderID(org, alert)
	if err != nil {
		return "", err
	}
	known := alert.Status.FolderID
	if known == "" {
		known = desired
	}
	current, err := o2Client.FindAlertFolder(ctx, org, alert.Status.OpenObserveID, known)
	if err != nil {
		// Recording the desired folder without moving would report a sync while the alert stays where it was.
		return "", fmt.Errorf("find the folder of alert %s: %w", alert.Status.OpenObserveID, err)
	}
	if current == "" || current == desired {
		return desired, nil
	}
	log.Info("Alert folder changed, moving", "alertID", alert.Status.OpenObserveID, "from", current, "to", desired)
	if err := o2Client.MoveAlerts(ctx, org, current, desired, []string{alert.Status.OpenObserveID}); err != nil {
		return "", err
	}
	return desired, nil
}

// resolveSloRef points an slo alert's sloRef at the SLO resource's ID in memory and returns that ID, or "" without sloRef.
func (r *AlertReconciler) resolveSloRef(ctx context.Context, alert *o2operator.OpenObserveAlert, org string) (string, error) {
	sc := alert.Spec.QueryCondition.SloCondition
	if sc == nil || sc.SloRef == "" {
		return "", nil
	}
	id, err := sloRefID(ctx, r.Client, alert.Namespace, sc.SloRef, org)
	if err != nil {
		return "", err
	}
	// Only the in-memory copy changes: the reconcile writes status, never this spec.
	sc.SloID = id
	return id, nil
}

// alertsReferencing maps an SLO to the alerts in its namespace whose sloCondition.sloRef names it.
func (r *AlertReconciler) alertsReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveAlertList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, a := range list.Items {
		if sc := a.Spec.QueryCondition.SloCondition; sc != nil && sc.SloRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: a.Namespace, Name: a.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// checkDroppedFields reads the synced alert back and reports settings the server did not keep; it never fails the sync.
func (r *AlertReconciler) checkDroppedFields(ctx context.Context, o2Client *openobserve.Client, org string, alert *o2operator.OpenObserveAlert) {
	dropped, err := o2Client.AlertDroppedFields(ctx, org, alert.Status.OpenObserveID, alert.Status.FolderID, alert)
	if err != nil {
		log.FromContext(ctx).Info("Could not read the alert back to check for dropped settings", "error", err.Error())
		return
	}
	if len(dropped) == 0 {
		r.setCondition(alert, "FieldsDropped", metav1.ConditionFalse, o2operator.ReasonAllFieldsStored, "OpenObserve stored every setting the spec sets")
		return
	}
	msg := fmt.Sprintf("OpenObserve accepted the alert but did not store %s; the server is probably older than these settings",
		strings.Join(dropped, ", "))
	r.setCondition(alert, "FieldsDropped", metav1.ConditionTrue, o2operator.ReasonFieldsDropped, msg)
	if r.Recorder != nil {
		r.Recorder.Event(alert, corev1.EventTypeWarning, o2operator.ReasonFieldsDropped, msg)
	}
}

// failSync records a failed sync on the alert's status and returns err for a retry
func (r *AlertReconciler) failSync(ctx context.Context, alert *o2operator.OpenObserveAlert, reason string, err error) (ctrl.Result, error) {
	log.FromContext(ctx).Error(err, "Alert sync failed", "reason", reason)
	r.setCondition(alert, "Ready", metav1.ConditionFalse, reason, err.Error())
	alert.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
	fresh := &o2operator.OpenObserveAlert{}
	if fetchErr := r.Get(ctx, types.NamespacedName{Name: alert.Name, Namespace: alert.Namespace}, fresh); fetchErr == nil {
		fresh.Status = alert.Status
		if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	return ctrl.Result{}, err
}

func (r *AlertReconciler) resolveConfig(ctx context.Context, alert *o2operator.OpenObserveAlert) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, alert.Spec.ConfigRef, alert.Namespace)
}

func (r *AlertReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

func (r *AlertReconciler) deleteExternalAlert(ctx context.Context, alert *o2operator.OpenObserveAlert) error {
	log := log.FromContext(ctx)

	if alert.Status.OpenObserveID == "" {
		log.Info("No alert ID found, skipping deletion from OpenObserve")
		return nil
	}

	config, err := r.resolveConfig(ctx, alert)
	if err != nil {
		return err
	}
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		return err
	}

	// Determine and resolve the organization
	orgName := alert.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default"
	}

	if !sameServer(alert.Status.Endpoint, serverOf(config)) {
		log.Info("The alert was written to another server than the Config's, skipping deletion", "endpoint", openobserve.CanonicalEndpoint(alert.Status.Endpoint))
		return nil
	}

	// The org the alert was synced into is authoritative; re-resolving the name could point elsewhere.
	org := alert.Status.Organization
	if org == "" {
		org, err = o2Client.ResolveOrgIdentifier(ctx, orgName)
		if err != nil {
			// A guessed organization could answer 404 for an object that is still there, which would release the finalizer.
			return fmt.Errorf("failed to resolve organization %s: %w", orgName, err)
		}
	}

	// An alert synced before v2 has no recorded folder and may have moved in the UI since; a service account's delete is
	// refused without the folder it is in.
	folderID := alert.Status.FolderID
	if folderID == "" {
		hint := ""
		if alert.Spec.FolderName == "" || alert.Spec.FolderName == "default" {
			hint = orDefault(alert.Spec.FolderID, "default")
		}
		if folderID, err = o2Client.FindAlertFolder(ctx, org, alert.Status.OpenObserveID, hint); err != nil {
			if temporary(err) {
				return fmt.Errorf("find the folder of alert %s before deleting it: %w", alert.Status.OpenObserveID, err)
			}
			// A folder list refused for good must not block a delete whose 404 can still release the finalizer.
			log.Info("Could not find the alert's folder; deleting it from the default folder", "alertID", alert.Status.OpenObserveID, "error", err.Error())
			folderID = orDefault(alert.Spec.FolderID, "default")
		}
		folderID = orDefault(folderID, "default")
	}

	// Deleted by its stored ID alone: its destinations may already be gone in the same teardown.
	log.Info("Deleting alert from OpenObserve", "alert", alert.Name, "alertID", alert.Status.OpenObserveID, "org", org)
	err = o2Client.DeleteAlertWithFolder(ctx, org, alert.Status.OpenObserveID, folderID)
	if err != nil {
		log.Error(err, "Failed to delete alert from OpenObserve")
		return err
	}

	log.Info("Alert deleted from OpenObserve successfully")
	return nil
}

func (r *AlertReconciler) setCondition(alert *o2operator.OpenObserveAlert, conditionType string, status metav1.ConditionStatus, reason, message string) {
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: alert.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	}

	meta.SetStatusCondition(&alert.Status.Conditions, condition)
}

// SetupWithManager sets up the controller with the Manager
func (r *AlertReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveAlert{}, builder.WithPredicates(deletingUpdates)).
		Watches(&o2operator.OpenObserveSLO{}, handler.EnqueueRequestsFromMapFunc(r.alertsReferencing)).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
