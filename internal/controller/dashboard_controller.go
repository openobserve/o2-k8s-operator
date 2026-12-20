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
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const dashboardFinalizer = "openobserve.ai/finalizer"

// DashboardReconciler reconciles a Dashboard object
type DashboardReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Concurrency int // Maximum number of concurrent reconciles
	// ResyncInterval is how often a synced object is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=dashboards,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=dashboards/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=dashboards/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

func (r *DashboardReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveDashboard instance
	dashboard := &o2operator.OpenObserveDashboard{}
	err := r.Get(ctx, req.NamespacedName, dashboard)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("Dashboard resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Dashboard")
		return ctrl.Result{}, err
	}

	// Handle deletion
	if !dashboard.DeletionTimestamp.IsZero() {
		log.Info("Dashboard deletion requested", "dashboard", dashboard.Name, "hasFinalizer", controllerutil.ContainsFinalizer(dashboard, dashboardFinalizer), "dashboardID", dashboard.Status.DashboardID)
		if controllerutil.ContainsFinalizer(dashboard, dashboardFinalizer) {
			log.Info("Deleting dashboard from OpenObserve", "dashboardID", dashboard.Status.DashboardID)
			// Delete the dashboard from OpenObserve
			if err := r.deleteExternalDashboard(ctx, dashboard); err != nil {
				// Check if the dashboard is in use (conflict error)
				if openobserve.IsConflictError(err) {
					// Dashboard is in use, update status and don't retry
					log.Info("Dashboard cannot be deleted - it is in use",
						"dashboard", dashboard.Name,
						"error", err.Error())

					// Update status to indicate the dashboard is in use
					r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "DashboardInUse",
						"Dashboard cannot be deleted from OpenObserve: "+err.Error())
					if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to prevent continuous retries
					return ctrl.Result{}, nil
				}

				// For other errors, check retry count
				dashboard.Status.DeletionRetryCount++
				if dashboard.Status.DeletionRetryCount >= 3 {
					// Max retries exceeded, stop retrying
					log.Error(err, "Failed to delete external dashboard after max retries",
						"dashboard", dashboard.Name,
						"retryCount", dashboard.Status.DeletionRetryCount)

					// Update status to indicate deletion failed
					r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "DeletionFailed",
						fmt.Sprintf("Failed to delete from OpenObserve after %d attempts: %v", dashboard.Status.DeletionRetryCount, err))
					if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to stop retries
					return ctrl.Result{}, nil
				}

				// Update retry count in status
				if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
					log.Error(updateErr, "Failed to update retry count")
				}

				// Other errors should be retried (up to max)
				log.Error(err, "Failed to delete external dashboard, will retry",
					"dashboard", dashboard.Name,
					"retryCount", dashboard.Status.DeletionRetryCount)
				return ctrl.Result{}, err
			}

			// Deletion successful, remove finalizer
			controllerutil.RemoveFinalizer(dashboard, dashboardFinalizer)
			if err := r.Update(ctx, dashboard); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(dashboard, dashboardFinalizer) {
		controllerutil.AddFinalizer(dashboard, dashboardFinalizer)
		if err := r.Update(ctx, dashboard); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Resolve the OpenObserveConfig
	config, err := r.resolveConfig(ctx, dashboard)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(dashboard, "ConfigResolved", metav1.ConditionFalse, "ConfigNotFound", err.Error())
		r.setCondition(dashboard, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(dashboard, "ConfigResolved", metav1.ConditionTrue, "ConfigFound", fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(dashboard, "Ready", metav1.ConditionFalse, credentialsReason(err, "ClientError"), err.Error())
		if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	// Use dashboard's org if specified, otherwise use config's organization, or default
	orgName := dashboard.Spec.Org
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
		r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "OrgResolveFailed", err.Error())
		if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	org, orgChanged := syncOrg(dashboard.Status.Organization, dashboard.Status.AppliedOrg, orgName, org)
	if orgChanged {
		log.Info("Organization changed, need to recreate dashboard",
			"oldOrg", dashboard.Status.Organization,
			"newOrg", org)
		if dashboard.Status.DashboardID != "" {
			log.Info("Attempting to delete dashboard from old organization",
				"org", dashboard.Status.Organization,
				"dashboardID", dashboard.Status.DashboardID,
				"folderID", dashboard.Status.FolderID)
			if err := o2Client.DeleteDashboard(ctx, dashboard.Status.Organization, dashboard.Status.DashboardID, dashboard.Status.FolderID); err != nil {
				// The old org might not be accessible to this account; creating in the new org still proceeds.
				log.Error(err, "Failed to delete dashboard from old organization",
					"org", dashboard.Status.Organization,
					"dashboardID", dashboard.Status.DashboardID)
			}
		}
		dashboard.Status.DashboardID = ""
		dashboard.Status.Organization = org
		dashboard.Status.FolderID = ""
	}

	// Persist the org and the configured name it came from before any sync, so a later name change is detectable.
	if dashboard.Status.Organization == "" || dashboard.Status.AppliedOrg != orgName || orgChanged {
		dashboard.Status.Organization = org
		dashboard.Status.AppliedOrg = orgName
		if err := r.Status().Update(ctx, dashboard); err != nil {
			log.Error(err, "Failed to update status with organization")
			return ctrl.Result{}, err
		}
	}

	// Determine the folder to use (default to "default" if not specified)
	folderName := dashboard.Spec.FolderName
	if folderName == "" {
		folderName = "default"
	}

	// Get or create the folder
	folderID, err := o2Client.GetOrCreateFolder(org, "dashboards", folderName)
	if err != nil {
		log.Error(err, "Failed to get or create folder", "folderName", folderName)
		r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "FolderError", err.Error())
		if updateErr := r.Status().Update(ctx, dashboard); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved folder", "folderName", folderName, "folderID", folderID)

	// Check if dashboard needs to be synced (created or updated)
	needsSync := dashboard.Status.DashboardID == "" || dashboard.Status.ObservedGeneration != dashboard.Generation ||
		resyncDue(dashboard.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Create or update dashboard in OpenObserve
		if dashboard.Status.DashboardID == "" {
			// Before creating, check if a dashboard with the same title already exists in the folder
			log.Info("Checking for existing dashboard by title", "title", dashboard.Spec.Title, "organization", org, "orgName", orgName, "folder", folderName, "folderID", folderID)
			existing, err := o2Client.GetDashboardByTitle(ctx, org, folderID, dashboard.Spec.Title)
			if err != nil {
				log.Error(err, "Failed to check for existing dashboard by title")
				// Continue with creation attempt
			}

			if existing != nil {
				// Dashboard already exists - adopt it and update
				log.Info("Found existing dashboard, adopting it", "dashboardID", existing.DashboardID, "title", dashboard.Spec.Title)
				dashboard.Status.DashboardID = existing.DashboardID
				dashboard.Status.FolderID = folderID
				dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				dashboard.Status.ObservedGeneration = dashboard.Generation
				r.setCondition(dashboard, "Ready", metav1.ConditionTrue, "Synced", "Adopted existing dashboard in OpenObserve")
				r.setCondition(dashboard, "Synced", metav1.ConditionTrue, "Adopted", fmt.Sprintf("Adopted dashboard with ID: %s", existing.DashboardID))

				// Now update the dashboard with current spec
				log.Info("Updating adopted dashboard", "dashboardID", existing.DashboardID, "organization", org)
				if err := o2Client.UpdateDashboard(ctx, org, existing.DashboardID, folderID, existing.Hash, dashboard); err != nil {
					log.Error(err, "Failed to update adopted dashboard")
					r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
					dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				}
			} else {
				// Create new dashboard
				log.Info("Creating dashboard in OpenObserve", "dashboard", dashboard.Name, "organization", org, "folder", folderName)
				resp, err := o2Client.CreateDashboard(ctx, org, folderID, dashboard)
				if err != nil {
					log.Error(err, "Failed to create dashboard in OpenObserve")
					r.setCondition(dashboard, "Ready", metav1.ConditionFalse, "CreateFailed", err.Error())
					dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

					// Fetch fresh resource before updating status
					fresh := &o2operator.OpenObserveDashboard{}
					if fetchErr := r.Get(ctx, types.NamespacedName{Name: dashboard.Name, Namespace: dashboard.Namespace}, fresh); fetchErr == nil {
						fresh.Status = dashboard.Status
						if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
							log.Error(updateErr, "Failed to update status")
						}
					}
					return ctrl.Result{}, err
				}

				// Update status with the real dashboard ID from response
				dashboard.Status.DashboardID = resp.DashboardID
				dashboard.Status.FolderID = folderID
				dashboard.Status.Organization = org
				dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				dashboard.Status.ObservedGeneration = dashboard.Generation
				r.setCondition(dashboard, "Ready", metav1.ConditionTrue, "Synced", "Dashboard created successfully in OpenObserve")
				r.setCondition(dashboard, "Synced", metav1.ConditionTrue, "Created", fmt.Sprintf("Dashboard created with ID: %s", resp.DashboardID))

				log.Info("Dashboard created successfully", "dashboardID", resp.DashboardID)
			}
		} else {
			// Before updating, check if dashboard exists in OpenObserve
			log.Info("Checking if dashboard exists before update", "dashboardID", dashboard.Status.DashboardID, "organization", org)
			existing, err := o2Client.GetDashboard(ctx, org, dashboard.Status.DashboardID)
			if err != nil {
				// Recreating on a failed read would leave a duplicate dashboard behind.
				return r.failSync(ctx, dashboard, "GetFailed", err)
			}
			if existing == nil {
				log.Info("Dashboard not found in OpenObserve (may have been deleted externally), will recreate",
					"dashboardID", dashboard.Status.DashboardID,
					"dashboardTitle", dashboard.Spec.Title)

				dashboard.Status.DashboardID = ""
				resp, createErr := o2Client.CreateDashboard(ctx, org, folderID, dashboard)
				if createErr != nil {
					return r.failSync(ctx, dashboard, "RecreateFailed", createErr)
				}

				dashboard.Status.DashboardID = resp.DashboardID
				dashboard.Status.FolderID = folderID
				dashboard.Status.Organization = org
				dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				dashboard.Status.ObservedGeneration = dashboard.Generation
				r.setCondition(dashboard, "Ready", metav1.ConditionTrue, "Synced", "Dashboard recreated successfully in OpenObserve")
				r.setCondition(dashboard, "Synced", metav1.ConditionTrue, "Recreated", fmt.Sprintf("Dashboard recreated with ID: %s", resp.DashboardID))
				log.Info("Dashboard recreated successfully after external deletion", "dashboardID", resp.DashboardID)
			} else {
				// The GET body carries no folder, so the stored status folder (or a list scan) says where it is.
				currentFolder, findErr := o2Client.FindDashboardFolder(ctx, org, dashboard.Status.DashboardID, dashboard.Status.FolderID)
				if findErr != nil {
					log.Error(findErr, "Failed to find the dashboard's folder, assuming the status folder")
					currentFolder = dashboard.Status.FolderID
				}
				hash := existing.Hash
				if currentFolder != "" && currentFolder != folderID {
					log.Info("Dashboard folder changed, moving", "dashboardID", dashboard.Status.DashboardID,
						"from", currentFolder, "to", folderID)
					if err := o2Client.MoveDashboard(ctx, org, dashboard.Status.DashboardID, currentFolder, folderID); err != nil {
						return r.failSync(ctx, dashboard, "MoveFailed", err)
					}
					if moved, err := o2Client.GetDashboard(ctx, org, dashboard.Status.DashboardID); err == nil && moved != nil {
						hash = moved.Hash
					}
				}

				log.Info("Updating dashboard in OpenObserve", "dashboard", dashboard.Name, "dashboardID", dashboard.Status.DashboardID, "organization", org)
				if err := o2Client.UpdateDashboard(ctx, org, dashboard.Status.DashboardID, folderID, hash, dashboard); err != nil {
					return r.failSync(ctx, dashboard, "UpdateFailed", err)
				}

				dashboard.Status.FolderID = folderID
				dashboard.Status.Organization = org
				dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				dashboard.Status.ObservedGeneration = dashboard.Generation
				r.setCondition(dashboard, "Ready", metav1.ConditionTrue, "Synced", "Dashboard updated successfully in OpenObserve")
				r.setCondition(dashboard, "Synced", metav1.ConditionTrue, "Updated", "Dashboard synchronized with OpenObserve")
				log.Info("Dashboard updated successfully")
			}
		}

		// Fetch fresh resource before updating status to avoid conflicts
		fresh := &o2operator.OpenObserveDashboard{}
		if err := r.Get(ctx, types.NamespacedName{Name: dashboard.Name, Namespace: dashboard.Namespace}, fresh); err != nil {
			log.Error(err, "Failed to fetch fresh resource")
			return ctrl.Result{}, err
		}

		// Update status on fresh resource
		fresh.Status = dashboard.Status
		if err := r.Status().Update(ctx, fresh); err != nil {
			if errors.IsConflict(err) {
				log.Info("Conflict updating status, will retry")
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			log.Error(err, "Failed to update status")
			return ctrl.Result{}, err
		}
		log.Info("Dashboard synced successfully")
	}

	return resyncResult(r.ResyncInterval), nil
}

// failSync records a failed sync on the dashboard's status and returns err for a retry
func (r *DashboardReconciler) failSync(ctx context.Context, dashboard *o2operator.OpenObserveDashboard, reason string, err error) (ctrl.Result, error) {
	log.FromContext(ctx).Error(err, "Dashboard sync failed", "reason", reason)
	r.setCondition(dashboard, "Ready", metav1.ConditionFalse, reason, err.Error())
	dashboard.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
	fresh := &o2operator.OpenObserveDashboard{}
	if fetchErr := r.Get(ctx, types.NamespacedName{Name: dashboard.Name, Namespace: dashboard.Namespace}, fresh); fetchErr == nil {
		fresh.Status = dashboard.Status
		if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	return ctrl.Result{}, err
}

func (r *DashboardReconciler) resolveConfig(ctx context.Context, dashboard *o2operator.OpenObserveDashboard) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, dashboard.Spec.ConfigRef, dashboard.Namespace)
}

func (r *DashboardReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

func (r *DashboardReconciler) deleteExternalDashboard(ctx context.Context, dashboard *o2operator.OpenObserveDashboard) error {
	log := log.FromContext(ctx)

	// Only the dashboard this resource created is deleted; same-title dashboards may belong to someone else.
	dashboardID := dashboard.Status.DashboardID
	if dashboardID == "" {
		log.Info("Dashboard was never created in OpenObserve, nothing to delete", "dashboard", dashboard.Name)
		return nil
	}

	config, err := r.resolveConfig(ctx, dashboard)
	if err != nil {
		return fmt.Errorf("failed to resolve OpenObserveConfig: %w", err)
	}
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("failed to create OpenObserve client: %w", err)
	}

	org := dashboard.Status.Organization
	if org == "" {
		orgName := dashboard.Spec.Org
		if orgName == "" {
			orgName = config.Spec.Organization
		}
		if org, err = o2Client.ResolveOrgIdentifier(ctx, orgName); err != nil {
			return fmt.Errorf("failed to resolve organization: %w", err)
		}
	}

	folderID, err := o2Client.FindDashboardFolder(ctx, org, dashboardID, dashboard.Status.FolderID)
	if err != nil {
		log.Error(err, "Failed to find the dashboard's folder, using the status folder", "dashboardID", dashboardID)
		folderID = dashboard.Status.FolderID
	} else if folderID == "" {
		log.Info("Dashboard not found in OpenObserve, may have been deleted manually", "dashboardID", dashboardID)
		return nil
	}
	if folderID == "" {
		folderID = "default"
	}

	log.Info("Deleting dashboard from OpenObserve", "org", org, "dashboardID", dashboardID, "folderID", folderID)
	if err := o2Client.DeleteDashboard(ctx, org, dashboardID, folderID); err != nil {
		return fmt.Errorf("failed to delete dashboard %s: %w", dashboardID, err)
	}
	return nil
}

func (r *DashboardReconciler) setCondition(dashboard *o2operator.OpenObserveDashboard, conditionType string, status metav1.ConditionStatus, reason, message string) {
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: dashboard.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	}
	meta.SetStatusCondition(&dashboard.Status.Conditions, condition)
}

// SetupWithManager sets up the controller with the Manager.
func (r *DashboardReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency == 0 {
		concurrency = 1 // Default to 1 if not specified
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveDashboard{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
