package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const destinationFinalizer = "openobserve.ai/destination-finalizer"

// DestinationReconciler reconciles a Destination object
type DestinationReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Concurrency int // Maximum number of concurrent reconciles
	// ResyncInterval is how often a synced object is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=destinations,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=destinations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=destinations/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

func (r *DestinationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveDestination instance
	destination := &o2operator.OpenObserveDestination{}
	err := r.Get(ctx, req.NamespacedName, destination)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("Destination resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Destination")
		return ctrl.Result{}, err
	}

	// Determine and set the destination category
	category := destination.GetCategory()
	destination.Status.DestinationCategory = category

	// Handle deletion
	if !destination.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(destination, destinationFinalizer) {
			// Delete the destination from OpenObserve
			if err := r.deleteExternalDestination(ctx, destination); err != nil {
				// Check if the destination is in use (conflict error)
				if openobserve.IsConflictError(err) {
					// Destination is in use, update status and don't retry
					log.Info("Destination cannot be deleted - it is in use",
						"destination", destination.Name,
						"error", err.Error())

					// Update status to indicate the destination is in use
					r.setCondition(destination, "Ready", metav1.ConditionFalse, "DestinationInUse",
						"Destination cannot be deleted from OpenObserve: "+err.Error())
					if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to prevent continuous retries
					// The resource will remain in Kubernetes with the finalizer
					// User must remove references to this destination first
					return ctrl.Result{}, nil
				}

				// For other errors, check retry count
				destination.Status.DeletionRetryCount++
				if destination.Status.DeletionRetryCount >= 3 {
					// Max retries exceeded, stop retrying
					log.Error(err, "Failed to delete external destination after max retries",
						"destination", destination.Name,
						"retryCount", destination.Status.DeletionRetryCount)

					// Update status to indicate deletion failed
					r.setCondition(destination, "Ready", metav1.ConditionFalse, "DeletionFailed",
						fmt.Sprintf("Failed to delete from OpenObserve after %d attempts: %v", destination.Status.DeletionRetryCount, err))
					if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to stop retries
					return ctrl.Result{}, nil
				}

				// Update retry count in status
				if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
					log.Error(updateErr, "Failed to update retry count")
				}

				// Other errors should be retried (up to max)
				log.Error(err, "Failed to delete external destination, will retry",
					"destination", destination.Name,
					"retryCount", destination.Status.DeletionRetryCount)
				return ctrl.Result{}, err
			}

			// Deletion successful, remove finalizer
			controllerutil.RemoveFinalizer(destination, destinationFinalizer)
			if err := r.Update(ctx, destination); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(destination, destinationFinalizer) {
		controllerutil.AddFinalizer(destination, destinationFinalizer)
		if err := r.Update(ctx, destination); err != nil {
			return ctrl.Result{}, err
		}
	}

	if b := unresolvedCredentials(openobserve.PlaceholderPaths(destination.Spec)); b != nil {
		r.setCondition(destination, "Ready", metav1.ConditionFalse, b.reason, b.msg)
		if err := r.Status().Update(ctx, destination); err != nil && !errors.IsConflict(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Validate destination configuration
	if err := r.validateDestination(destination); err != nil {
		log.Error(err, "Destination validation failed")
		r.setCondition(destination, "Validated", metav1.ConditionFalse, "ValidationFailed", err.Error())
		r.setCondition(destination, "Ready", metav1.ConditionFalse, "ValidationError", err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}
	r.setCondition(destination, "Validated", metav1.ConditionTrue, "ValidationSucceeded", "Destination configuration is valid")

	// Resolve the OpenObserveConfig; only sync against a validated config
	config, err := r.resolveConfig(ctx, destination)
	if err == nil {
		err = checkConfigReady(config)
	}
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(destination, "ConfigResolved", metav1.ConditionFalse, "ConfigNotFound", err.Error())
		r.setCondition(destination, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(destination, "ConfigResolved", metav1.ConditionTrue, "ConfigFound", fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(destination, "Ready", metav1.ConditionFalse, credentialsReason(err, "ClientError"), err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	orgName := destination.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default"
	}

	// Resolve organization name to identifier
	org, err := o2Client.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		log.Error(err, "Failed to resolve organization", "orgName", orgName)
		r.setCondition(destination, "Ready", metav1.ConditionFalse, "OrgResolveFailed", err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	// Only a successful write records the organization and server; nothing else is this resource's to move or delete.
	server := serverOf(config)
	if destination.Status.ObservedGeneration == 0 || !sameServer(destination.Status.Endpoint, server) {
		forgetDestinationTarget(destination)
	}
	orgChanged := destination.Status.Organization != "" && destination.Status.Organization != org
	if orgChanged {
		log.Info("Organization changed, deleting the destination from the old organization",
			"oldOrg", destination.Status.Organization, "newOrg", org, "destinationName", destination.Spec.Name)
		if err := o2Client.DeleteDestination(ctx, destination.Status.Organization, destination.Spec.Name); err != nil {
			if !openobserve.IsNotFoundError(err) {
				log.Error(err, "Failed to delete destination from old organization", "org", destination.Status.Organization)
				// Continue with creation in new org even if deletion fails
			}
		}
		forgetDestinationTarget(destination)
	}

	// Log if this is an alert destination with a template
	// Template validation is handled by the webhook, so we just log here
	if destination.IsAlertDestination() && destination.Spec.Template != "" {
		log.Info("Alert destination uses template", "templateName", destination.Spec.Template, "category", category)
	}

	// Check if destination needs to be synced (created or updated)
	needsSync := destination.Status.ObservedGeneration != destination.Generation || orgChanged || destination.Status.Endpoint == "" ||
		resyncDue(destination.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Check if a destination with this name already exists
		log.Info("Checking for existing destination", "destinationName", destination.Spec.Name, "organization", org)
		existing, err := o2Client.GetDestinationByName(ctx, org, destination.Spec.Name)
		if err != nil && !openobserve.IsNotFoundError(err) {
			log.Error(err, "Failed to check for existing destination")
			r.setCondition(destination, "Ready", metav1.ConditionFalse, "CheckFailed", err.Error())
			if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
				log.Error(updateErr, "Failed to update status")
			}
			return ctrl.Result{}, err
		}

		if existing != nil {
			// Update existing destination
			log.Info("Updating destination in OpenObserve", "destination", destination.Name, "organization", org, "category", category)
			err := o2Client.UpdateDestination(ctx, org, destination.Spec.Name, destination)
			if err != nil {
				log.Error(err, "Failed to update destination in OpenObserve")
				r.setCondition(destination, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
				destination.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

				// Fetch fresh resource before updating status
				freshDestination := &o2operator.OpenObserveDestination{}
				if getErr := r.Get(ctx, req.NamespacedName, freshDestination); getErr != nil {
					log.Error(getErr, "Failed to get fresh destination resource")
					return ctrl.Result{}, getErr
				}

				// Update status on fresh resource
				freshDestination.Status = destination.Status
				if updateErr := r.Status().Update(ctx, freshDestination); updateErr != nil {
					log.Error(updateErr, "Failed to update status")
				}
				return ctrl.Result{}, err
			}
			log.Info("Successfully updated destination in OpenObserve", "destination", destination.Name)
		} else {
			// Create new destination
			log.Info("Creating destination in OpenObserve", "destination", destination.Name, "organization", org, "category", category)
			err := o2Client.CreateDestination(ctx, org, destination)
			if err != nil {
				log.Error(err, "Failed to create destination in OpenObserve")
				r.setCondition(destination, "Ready", metav1.ConditionFalse, "CreateFailed", err.Error())
				destination.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

				// Fetch fresh resource before updating status
				freshDestination := &o2operator.OpenObserveDestination{}
				if getErr := r.Get(ctx, req.NamespacedName, freshDestination); getErr != nil {
					log.Error(getErr, "Failed to get fresh destination resource")
					return ctrl.Result{}, getErr
				}

				// Update status on fresh resource
				freshDestination.Status = destination.Status
				if updateErr := r.Status().Update(ctx, freshDestination); updateErr != nil {
					log.Error(updateErr, "Failed to update status")
				}
				return ctrl.Result{}, err
			}
			log.Info("Successfully created destination in OpenObserve", "destination", destination.Name)
		}

		// Update status to reflect successful sync
		r.setCondition(destination, "Ready", metav1.ConditionTrue, "Synced", fmt.Sprintf("Destination synced successfully as %s destination", category))
		destination.Status.Organization, destination.Status.Endpoint = org, server
		destination.Status.ObservedGeneration = destination.Generation
		destination.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}

		// Fetch fresh resource before updating status
		freshDestination := &o2operator.OpenObserveDestination{}
		if getErr := r.Get(ctx, req.NamespacedName, freshDestination); getErr != nil {
			log.Error(getErr, "Failed to get fresh destination resource")
			return ctrl.Result{}, getErr
		}

		// Update status on fresh resource
		freshDestination.Status = destination.Status
		if updateErr := r.Status().Update(ctx, freshDestination); updateErr != nil {
			log.Error(updateErr, "Failed to update status after successful sync")
			return ctrl.Result{}, updateErr
		}
	} else {
		// Already in sync
		log.Info("Destination already in sync", "destination", destination.Name, "generation", destination.Generation)
		r.setCondition(destination, "Ready", metav1.ConditionTrue, "InSync", fmt.Sprintf("Destination is in sync as %s destination", category))
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
	}

	return resyncResult(r.ResyncInterval), nil
}

// validateDestination validates the destination configuration
func (r *DestinationReconciler) validateDestination(destination *o2operator.OpenObserveDestination) error {
	spec := destination.Spec

	switch spec.Type {
	case "email":
		// Email destination requirements
		if len(spec.Emails) == 0 {
			return fmt.Errorf("email destination requires at least one email address")
		}
		if spec.Method == "" {
			destination.Spec.Method = "post" // Set default
		}

	case "sns":
		// SNS destination requirements
		if spec.ActionID == "" {
			return fmt.Errorf("SNS destination requires actionId")
		}
		if spec.AWSRegion == "" {
			return fmt.Errorf("SNS destination requires awsRegion")
		}
		if spec.SNSTopicArn == "" {
			return fmt.Errorf("SNS destination requires snsTopicArn")
		}
		if spec.Method == "" {
			destination.Spec.Method = "post" // Set default
		}

	case "http":
		// HTTP destination requirements
		if spec.URL == "" {
			return fmt.Errorf("HTTP destination requires url")
		}
		if spec.Method == "" {
			destination.Spec.Method = "post" // Set default
		}

		// Check if it's a pipeline destination
		if destination.IsPipelineDestination() {
			// Pipeline destinations don't use templates
			if spec.Template != "" {
				return fmt.Errorf("pipeline destinations cannot have a template")
			}
			// Validate destination type name
			validTypes := map[string]bool{
				"custom":        true,
				"openobserve":   true,
				"splunk":        true,
				"newrelic":      true,
				"elasticsearch": true,
				"dynatrace":     true,
				"datadog":       true,
			}
			if !validTypes[spec.DestinationTypeName] {
				return fmt.Errorf("invalid destinationTypeName: %s", spec.DestinationTypeName)
			}
		}

	default:
		return fmt.Errorf("invalid destination type: %s", spec.Type)
	}

	return nil
}

func (r *DestinationReconciler) resolveConfig(ctx context.Context, destination *o2operator.OpenObserveDestination) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, destination.Spec.ConfigRef, destination.Namespace)
}

func (r *DestinationReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

func (r *DestinationReconciler) deleteExternalDestination(ctx context.Context, destination *o2operator.OpenObserveDestination) error {
	log := log.FromContext(ctx)

	// Only a successful write sets ObservedGeneration; deleting by name otherwise could remove a destination this resource never managed.
	if destination.Status.ObservedGeneration == 0 {
		log.Info("Destination was never synced to OpenObserve, skipping external deletion")
		return nil
	}

	// Resolve config and create client
	config, err := r.resolveConfig(ctx, destination)
	if err != nil {
		// A synced resource is only deleted with its namespace still granted; otherwise the finalizer stays.
		if configref.IsNotPermitted(err) {
			return err
		}
		// If config is not found during deletion, consider it a success
		if errors.IsNotFound(err) {
			log.Info("OpenObserveConfig not found during deletion, skipping external deletion")
			return nil
		}
		return err
	}

	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client during deletion")
		// Consider this non-fatal during deletion
		return nil
	}
	if !sameServer(destination.Status.Endpoint, serverOf(config)) {
		log.Info("The destination was written to another server than the Config's, skipping external deletion", "endpoint", openobserve.CanonicalEndpoint(destination.Status.Endpoint))
		return nil
	}

	// The organization last written successfully is the one deleted from; the spec may already name another.
	org := destination.Status.Organization
	if org == "" {
		orgName := destination.Spec.Org
		if orgName == "" {
			orgName = config.Spec.Organization
		}
		if orgName == "" {
			orgName = "default"
		}
		if org, err = o2Client.ResolveOrgIdentifier(ctx, orgName); err != nil {
			log.Error(err, "Failed to resolve organization during deletion")
			// Consider this non-fatal during deletion
			return nil
		}
	}

	// Delete the destination from OpenObserve
	err = o2Client.DeleteDestination(ctx, org, destination.Spec.Name)
	if err != nil {
		if openobserve.IsNotFoundError(err) {
			log.Info("Destination not found in OpenObserve, already deleted")
			return nil
		}
		// Check if the error is due to destination being in use
		if openobserve.IsConflictError(err) {
			return fmt.Errorf("cannot delete destination: it is currently in use by alerts")
		}
		return err
	}

	log.Info("Successfully deleted destination from OpenObserve", "destination", destination.Spec.Name)
	return nil
}

// forgetDestinationTarget drops the recorded target, so the next successful write records a new one.
func forgetDestinationTarget(destination *o2operator.OpenObserveDestination) {
	destination.Status.ObservedGeneration = 0
	destination.Status.Organization, destination.Status.Endpoint = "", ""
}

func (r *DestinationReconciler) setCondition(destination *o2operator.OpenObserveDestination, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&destination.Status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: destination.Generation,
		Reason:             reason,
		Message:            message,
	})
}

// SetupWithManager sets up the controller with the Manager.
func (r *DestinationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveDestination{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
