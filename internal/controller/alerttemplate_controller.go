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
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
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
	if handled, result, err := dryRunGate(ctx, r.Client, alertTemplate, alertTemplateFinalizer, r.dryRunKind(alertTemplate)); handled {
		return result, err
	}

	// Handle deletion
	if !alertTemplate.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(alertTemplate, alertTemplateFinalizer) {
			// Delete the alert template from OpenObserve
			// Every failure keeps the finalizer and is retried, unless its Config or Secret is gone or the namespace is being deleted.
			if err := r.deleteExternalAlertTemplate(ctx, alertTemplate); err != nil &&
				keepFinalizer(ctx, r.Client, alertTemplate, fmt.Sprintf("alert template %s in organization %s", alertTemplate.Spec.Name, alertTemplate.Status.Organization), err) {
				// Check if the template is in use (conflict error)
				if inUse(err) {
					log.Info("Alert template cannot be deleted - it is in use",
						"template", alertTemplate.Name,
						"error", err.Error())

					// The same refusal again is not written, so the retry does not rewrite the resource.
					if inUseFailure(&alertTemplate.Status.Conditions, alertTemplate.Generation, o2operator.ReasonTemplateInUse, "Template cannot be deleted from OpenObserve: "+err.Error()) {
						if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
							log.Error(updateErr, "Failed to update status")
						}
					}

					return ctrl.Result{RequeueAfter: inUseRetry}, nil
				}

				if _, changed := deleteFailure(&alertTemplate.Status.Conditions, alertTemplate.Generation, err); changed {
					alertTemplate.Status.DeletionRetryCount++
					if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}
				}
				log.Info("Failed to delete external alert template, will retry", "alertTemplate", alertTemplate.Name, "error", err.Error())
				return deleteRetry(err)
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
		r.setCondition(alertTemplate, "ConfigResolved", metav1.ConditionFalse, o2operator.ReasonConfigNotFound, err.Error())
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(alertTemplate, "ConfigResolved", metav1.ConditionTrue, o2operator.ReasonConfigFound, fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, credentialsReason(err, o2operator.ReasonClientError), err.Error())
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
		r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, o2operator.ReasonOrgResolveFailed, err.Error())
		if updateErr := r.Status().Update(ctx, alertTemplate); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	server := serverOf(config)
	if alertTemplate.Status.ObservedGeneration > 0 && !sameServer(alertTemplate.Status.Endpoint, server) {
		// The recorded template is on another server, which this client cannot reach; it is left there, not deleted.
		log.Info("Config points at another server; the template is synced there as a new one", "previousEndpoint", openobserve.CanonicalEndpoint(alertTemplate.Status.Endpoint))
		alertTemplate.Status.ObservedGeneration = 0
		alertTemplate.Status.Organization, alertTemplate.Status.Endpoint = "", ""
	}

	// Check if alert template needs to be synced (created or updated)
	needsSync := alertTemplate.Status.ObservedGeneration != alertTemplate.Generation || alertTemplate.Status.Endpoint == "" ||
		!meta.IsStatusConditionTrue(alertTemplate.Status.Conditions, "Ready") || resyncDue(alertTemplate.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Check if an alert template with this name already exists
		log.Info("Checking for existing alert template", "templateName", alertTemplate.Spec.Name, "organization", org)
		existing, err := o2Client.GetAlertTemplateByName(ctx, org, alertTemplate.Spec.Name)
		if err != nil && !openobserve.IsNotFoundError(err) {
			log.Error(err, "Failed to check for existing alert template")
			r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, o2operator.ReasonCheckFailed, err.Error())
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
				r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, o2operator.ReasonUpdateFailed, err.Error())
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
			r.setCondition(alertTemplate, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Alert template updated successfully in OpenObserve")
			r.setCondition(alertTemplate, "Synced", metav1.ConditionTrue, o2operator.ReasonUpdated, "Alert template synchronized with OpenObserve")

			log.Info("Alert template updated successfully")
		} else {
			// Create new alert template
			log.Info("Creating alert template in OpenObserve", "template", alertTemplate.Name, "organization", org)
			_, err := o2Client.CreateAlertTemplate(ctx, org, alertTemplate)
			if err != nil {
				log.Error(err, "Failed to create alert template in OpenObserve")
				r.setCondition(alertTemplate, "Ready", metav1.ConditionFalse, o2operator.ReasonCreateFailed, err.Error())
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
			r.setCondition(alertTemplate, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, "Alert template created successfully in OpenObserve")
			r.setCondition(alertTemplate, "Synced", metav1.ConditionTrue, o2operator.ReasonCreated, fmt.Sprintf("Alert template created: %s", alertTemplate.Spec.Name))

			log.Info("Alert template created successfully")
		}

		// A lost write of the organization and endpoint just written to would keep deletion from reaching the template.
		if err := writeStatusRetrying(ctx, r.Client, alertTemplate, func(fresh client.Object) {
			fresh.(*o2operator.OpenObserveAlertTemplate).Status = alertTemplate.Status
		}); err != nil {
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

	config, err := r.resolveConfig(ctx, alertTemplate)
	if err != nil {
		return err
	}
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		return err
	}
	if !sameServer(alertTemplate.Status.Endpoint, serverOf(config)) {
		log.Info("The template was written to another server than the Config's, skipping deletion", "endpoint", openobserve.CanonicalEndpoint(alertTemplate.Status.Endpoint))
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
			// A guessed organization could answer 404 for an object that is still there, which would release the finalizer.
			return fmt.Errorf("failed to resolve organization %s: %w", orgName, err)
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
		For(&o2operator.OpenObserveAlertTemplate{}, builder.WithPredicates(deletingUpdates)).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
