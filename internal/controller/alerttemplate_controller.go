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
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const alertTemplateFinalizer = "openobserve.ai/alerttemplate-finalizer"

// AlertTemplateReconciler reconciles an AlertTemplate object
type AlertTemplateReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Concurrency int // Maximum number of concurrent reconciles
	// ResyncInterval is how often a synced object is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=alerttemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerttemplates/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerttemplates/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

func (r *AlertTemplateReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveAlertTemplate instance
	alertTemplate := &o2operator.OpenObserveAlertTemplate{}
	err := r.Get(ctx, req.NamespacedName, alertTemplate)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("AlertTemplate resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get AlertTemplate")
		return ctrl.Result{}, err
	}

	// Handle deletion
	if !alertTemplate.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(alertTemplate, alertTemplateFinalizer) {
			// Delete the alert template from OpenObserve
			if err := r.deleteExternalAlertTemplate(ctx, alertTemplate); err != nil {
				// Check if the template is in use (conflict error)
				if openobserve.IsConflictError(err) {
					// Template is in use, update status and don't retry
					log.Info("Alert template cannot be deleted - it is in use",
						"template", alertTemplate.Name,
						"error", err.Error())

					// Update status to indicate the template is in use
					r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "TemplateInUse",
						"Template cannot be deleted from OpenObserve: "+err.Error())
					if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to prevent continuous retries
					// The resource will remain in Kubernetes with the finalizer
					// User must remove the destination using this template first
					return ctrl.Result{}, nil
				}

				// For other errors, check retry count
				alertTemplate.Status.DeletionRetryCount++
				if alertTemplate.Status.DeletionRetryCount >= 3 {
					// Max retries exceeded, stop retrying
					log.Error(err, "Failed to delete external alert template after max retries",
						"template", alertTemplate.Name,
						"retryCount", alertTemplate.Status.DeletionRetryCount)

					// Update status to indicate deletion failed
					r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "DeletionFailed",
						fmt.Sprintf("Failed to delete from OpenObserve after %d attempts: %v", alertTemplate.Status.DeletionRetryCount, err))
					if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to stop retries
					return ctrl.Result{}, nil
				}

				// Update retry count in status
				if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
					log.Error(updateErr, "Failed to update retry count")
				}

				// Other errors should be retried (up to max)
				log.Error(err, "Failed to delete external alert template, will retry",
					"template", alertTemplate.Name,
					"retryCount", alertTemplate.Status.DeletionRetryCount)
				return ctrl.Result{}, err
			}

			// Remove finalizer
			controllerutil.RemoveFinalizer(alertTemplate, alertTemplateFinalizer)
			if err := r.Update(ctx, alertTemplate); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(alertTemplate, alertTemplateFinalizer) {
		controllerutil.AddFinalizer(alertTemplate, alertTemplateFinalizer)
		if err := r.Update(ctx, alertTemplate); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Resolve the OpenObserveConfig
	config, err := r.resolveConfig(ctx, alertTemplate)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(alertTemplate, "ConfigResolved", metav1.ConditionFalse, "ConfigNotFound", err.Error())
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(alertTemplate, "ConfigResolved", metav1.ConditionTrue, "ConfigFound", fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, credentialsReason(err, "ClientError"), err.Error())
		if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	// Use alertTemplate's org if specified, otherwise use config's organization
	orgName := alertTemplate.Spec.Org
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
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "OrgResolveFailed", err.Error())
		if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	server := serverOf(config)
	if alertTemplate.Status.ObservedGeneration > 0 && !sameServer(alertTemplate.Status.Endpoint, server) {
		// The recorded template is on another server, which this client cannot reach; it is left there, not deleted.
		log.Info("Config points at another server; the template is synced there as a new one", "previousEndpoint", alertTemplate.Status.Endpoint)
		alertTemplate.Status.ObservedGeneration = 0
		alertTemplate.Status.Organization, alertTemplate.Status.Endpoint = "", ""
	}

	// Check if alert template needs to be synced (created or updated)
	needsSync := alertTemplate.Status.ObservedGeneration != alertTemplate.Generation || alertTemplate.Status.Endpoint == "" ||
		resyncDue(alertTemplate.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Check if an alert template with this name already exists
		log.Info("Checking for existing alert template", "templateName", alertTemplate.Spec.Name, "organization", org)
		existing, err := o2Client.GetAlertTemplateByName(ctx, org, alertTemplate.Spec.Name)
		if err != nil && !openobserve.IsNotFoundError(err) {
			log.Error(err, "Failed to check for existing alert template")
			r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "CheckFailed", err.Error())
			if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
				log.Error(updateErr, "Failed to update status")
			}
			return ctrl.Result{}, err
		}

		if existing != nil {
			// Update existing alert template
			log.Info("Updating alert template in OpenObserve", "template", alertTemplate.Name, "organization", org)
			err := o2Client.UpdateAlertTemplate(ctx, org, alertTemplate.Spec.Name, alertTemplate)
			if err != nil {
				log.Error(err, "Failed to update alert template in OpenObserve")
				r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
				alertTemplate.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

				// Fetch fresh resource before updating status
				fresh := &o2operator.OpenObserveAlertTemplate{}
				if fetchErr := r.Get(ctx, types.NamespacedName{Name: alertTemplate.Name, Namespace: alertTemplate.Namespace}, fresh); fetchErr == nil {
					fresh.Status = alertTemplate.Status
					if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
						log.Error(updateErr, "Failed to update status")
					}
				}
				return ctrl.Result{}, err
			}

			alertTemplate.Status.Organization, alertTemplate.Status.Endpoint = org, server
			alertTemplate.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
			alertTemplate.Status.ObservedGeneration = alertTemplate.Generation
			r.setCondition(alertTemplate, "Ready", metav1.ConditionTrue, "Synced", "Alert template updated successfully in OpenObserve")
			r.setCondition(alertTemplate, "Synced", metav1.ConditionTrue, "Updated", "Alert template synchronized with OpenObserve")

			log.Info("Alert template updated successfully")
		} else {
			// Create new alert template
			log.Info("Creating alert template in OpenObserve", "template", alertTemplate.Name, "organization", org)
			_, err := o2Client.CreateAlertTemplate(ctx, org, alertTemplate)
			if err != nil {
				log.Error(err, "Failed to create alert template in OpenObserve")
				r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, "CreateFailed", err.Error())
				alertTemplate.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

				// Fetch fresh resource before updating status
				fresh := &o2operator.OpenObserveAlertTemplate{}
				if fetchErr := r.Get(ctx, types.NamespacedName{Name: alertTemplate.Name, Namespace: alertTemplate.Namespace}, fresh); fetchErr == nil {
					fresh.Status = alertTemplate.Status
					if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
						log.Error(updateErr, "Failed to update status")
					}
				}
				return ctrl.Result{}, err
			}

			alertTemplate.Status.Organization, alertTemplate.Status.Endpoint = org, server
			alertTemplate.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
			alertTemplate.Status.ObservedGeneration = alertTemplate.Generation
			r.setCondition(alertTemplate, "Ready", metav1.ConditionTrue, "Synced", "Alert template created successfully in OpenObserve")
			r.setCondition(alertTemplate, "Synced", metav1.ConditionTrue, "Created", fmt.Sprintf("Alert template created: %s", alertTemplate.Spec.Name))

			log.Info("Alert template created successfully")
		}

		// Fetch fresh resource before updating status to avoid conflicts
		fresh := &o2operator.OpenObserveAlertTemplate{}
		if err := r.Get(ctx, types.NamespacedName{Name: alertTemplate.Name, Namespace: alertTemplate.Namespace}, fresh); err != nil {
			log.Error(err, "Failed to fetch fresh resource")
			return ctrl.Result{}, err
		}

		// Update status on fresh resource
		fresh.Status = alertTemplate.Status
		if err := r.Status().Update(ctx, fresh); err != nil {
			if errors.IsConflict(err) {
				log.Info("Conflict updating status, will retry")
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			log.Error(err, "Failed to update status")
			return ctrl.Result{}, err
		}
		log.Info("Alert template synced successfully")
	}

	return resyncResult(r.ResyncInterval), nil
}

func (r *AlertTemplateReconciler) resolveConfig(ctx context.Context, alertTemplate *o2operator.OpenObserveAlertTemplate) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, alertTemplate.Spec.ConfigRef, alertTemplate.Namespace)
}

func (r *AlertTemplateReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

func (r *AlertTemplateReconciler) deleteExternalAlertTemplate(ctx context.Context, alertTemplate *o2operator.OpenObserveAlertTemplate) error {
	log := log.FromContext(ctx)

	// ObservedGeneration is set only by a successful write; LastSyncTime also records rejected ones.
	if alertTemplate.Status.ObservedGeneration == 0 {
		log.Info("Alert template was never synced to OpenObserve, skipping external deletion")
		return nil
	}

	// Resolve config
	config, err := r.resolveConfig(ctx, alertTemplate)
	if err != nil {
		// A synced resource is only deleted with its namespace still granted; otherwise the finalizer stays.
		if configref.IsNotPermitted(err) {
			return err
		}
		log.Error(err, "Failed to resolve config for deletion, skipping")
		// Don't block deletion if config is gone
		return nil
	}

	// Create client
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create client for deletion, skipping")
		// Don't block deletion if we can't create client
		return nil
	}
	if !sameServer(alertTemplate.Status.Endpoint, serverOf(config)) {
		log.Info("The template was written to another server than the Config's, skipping deletion", "endpoint", alertTemplate.Status.Endpoint)
		return nil
	}

	// The organization last written successfully is the one deleted from; the spec may already name another.
	org := alertTemplate.Status.Organization
	if org == "" {
		orgName := alertTemplate.Spec.Org
		if orgName == "" {
			orgName = config.Spec.Organization
		}
		if orgName == "" {
			orgName = "default"
		}
		if org, err = o2Client.ResolveOrgIdentifier(ctx, orgName); err != nil {
			log.Error(err, "Failed to resolve organization for deletion, using name as-is", "orgName", orgName)
			org = orgName // Fallback to using name directly
		}
	}

	log.Info("Deleting alert template from OpenObserve", "template", alertTemplate.Name, "templateName", alertTemplate.Spec.Name, "org", org)
	err = o2Client.DeleteAlertTemplate(ctx, org, alertTemplate.Spec.Name)
	if err != nil && !openobserve.IsNotFoundError(err) {
		log.Error(err, "Failed to delete alert template from OpenObserve")
		return err
	}

	log.Info("Alert template deleted from OpenObserve successfully")
	return nil
}

func (r *AlertTemplateReconciler) setCondition(alertTemplate *o2operator.OpenObserveAlertTemplate, conditionType string, status metav1.ConditionStatus, reason, message string) {
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: alertTemplate.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	}

	meta.SetStatusCondition(&alertTemplate.Status.Conditions, condition)
}

// SetupWithManager sets up the controller with the Manager
func (r *AlertTemplateReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveAlertTemplate{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
