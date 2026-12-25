package controller

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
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
	if handled, result, err := dryRunGate(ctx, r.Client, destination, destinationFinalizer, r.dryRunKind(destination)); handled {
		return result, err
	}

	// Determine and set the destination category
	category := destination.GetCategory()
	destination.Status.DestinationCategory = category

	// Handle deletion
	if !destination.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(destination, destinationFinalizer) {
			// Delete the destination from OpenObserve
			// Every failure keeps the finalizer and is retried, unless its Config or Secret is gone or the namespace is being deleted.
			if err := r.deleteExternalDestination(ctx, destination); err != nil &&
				keepFinalizer(ctx, r.Client, destination, fmt.Sprintf("destination %s in organization %s", destination.Spec.Name, destination.Status.Organization), err) {
				// Check if the destination is in use (conflict error)
				if inUse(err) {
					log.Info("Destination cannot be deleted - it is in use",
						"destination", destination.Name,
						"error", err.Error())

					// The same refusal again is not written, so the retry does not rewrite the resource.
					if inUseFailure(&destination.Status.Conditions, destination.Generation, o2operator.ReasonDestinationInUse, "Destination cannot be deleted from OpenObserve: "+err.Error()) {
						if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
							log.Error(updateErr, "Failed to update status")
						}
					}

					return ctrl.Result{RequeueAfter: inUseRetry}, nil
				}

				if _, changed := deleteFailure(&destination.Status.Conditions, destination.Generation, err); changed {
					destination.Status.DeletionRetryCount++
					if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}
				}
				log.Info("Failed to delete external destination, will retry", "destination", destination.Name, "error", err.Error())
				return deleteRetry(err)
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
		r.setCondition(destination, "Validated", metav1.ConditionFalse, o2operator.ReasonValidationFailed, err.Error())
		r.setCondition(destination, "Ready", metav1.ConditionFalse, o2operator.ReasonValidationError, err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}
	r.setCondition(destination, "Validated", metav1.ConditionTrue, o2operator.ReasonValidationSucceeded, "Destination configuration is valid")

	headers, err := r.resolveHeadersFrom(ctx, destination)
	if err != nil {
		return r.headersBlocked(ctx, destination, o2operator.ReasonSecretError, err.Error())
	}
	if headers != nil {
		if b := unresolvedOutbound(nil, headers.sources); b != nil {
			return r.headersBlocked(ctx, destination, b.reason, b.msg)
		}
	}

	// Resolve the OpenObserveConfig; only sync against a validated config
	config, err := r.resolveConfig(ctx, destination)
	if err == nil {
		err = checkConfigReady(config)
	}
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(destination, "ConfigResolved", metav1.ConditionFalse, o2operator.ReasonConfigNotFound, err.Error())
		r.setCondition(destination, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(destination, "ConfigResolved", metav1.ConditionTrue, o2operator.ReasonConfigFound, fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(destination, "Ready", metav1.ConditionFalse, credentialsReason(err, o2operator.ReasonClientError), err.Error())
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
		err = headers.scrub(err)
		log.Error(err, "Failed to resolve organization", "orgName", orgName)
		r.setCondition(destination, "Ready", metav1.ConditionFalse, o2operator.ReasonOrgResolveFailed, err.Error())
		if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	// Only a write the server accepted records the organization and server. The organization last written on this server
	// is deleted only after the new one is written, so a move that fails never loses the destination.
	server := serverOf(config)
	sameRecordedServer := sameServer(destination.Status.Endpoint, server)
	oldOrg := ""
	if destination.Status.ObservedGeneration > 0 && sameRecordedServer && destination.Status.Organization != "" && destination.Status.Organization != org {
		oldOrg = destination.Status.Organization
	}

	// Log if this is an alert destination with a template
	// Template validation is handled by the webhook, so we just log here
	if destination.IsAlertDestination() && destination.Spec.Template != "" {
		log.Info("Alert destination uses template", "templateName", destination.Spec.Template, "category", category)
	}

	needsSync := destination.Status.ObservedGeneration != destination.Generation || oldOrg != "" || !sameRecordedServer ||
		destination.Status.Endpoint == "" || resyncDue(destination.Status.LastSyncTime, r.ResyncInterval)
	if !needsSync && headers != nil {
		current, err := o2Client.GetDestinationByName(ctx, org, destination.Spec.Name)
		// A wrong read is refused before the not-found test, whose text fallback could match the name it quotes.
		if err == nil {
			if err := openobserve.CheckDestinationRead(destination.Spec.Name, current); err != nil {
				return r.syncFailed(ctx, req, destination, o2operator.ReasonCheckFailed, headers.scrub(err))
			}
		}
		if err != nil && !openobserve.IsNotFoundError(err) {
			return r.syncFailed(ctx, req, destination, o2operator.ReasonCheckFailed, headers.scrub(err))
		}
		needsSync = headers.drifted(current)
	}
	if !needsSync {
		log.Info("Destination already in sync", "destination", destination.Name, "generation", destination.Generation)
		r.setCondition(destination, "Ready", metav1.ConditionTrue, o2operator.ReasonInSync, fmt.Sprintf("Destination is in sync as %s destination", category))
		if headers != nil {
			// A cleared SecretError must not wait for the next recheck to be recorded.
			if err := writeStatusRetrying(ctx, r.Client, destination, func(fresh client.Object) {
				fresh.(*o2operator.OpenObserveDestination).Status = destination.Status
			}); err != nil {
				log.Error(err, "Failed to update status")
				return ctrl.Result{}, err
			}
		} else if updateErr := r.Status().Update(ctx, destination); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return headersFromResult(headers, r.ResyncInterval, destination.Status.LastSyncTime), nil
	}

	log.Info("Checking for existing destination", "destinationName", destination.Spec.Name, "organization", org)
	existing, err := o2Client.GetDestinationByName(ctx, org, destination.Spec.Name)
	// Absence is told from the raw error; a lookup that answered is checked to be this destination, as the drift read is.
	if err == nil && headers != nil {
		err = openobserve.CheckDestinationRead(destination.Spec.Name, existing)
	}
	if err != nil && (stderrors.Is(err, openobserve.ErrNotThisDestination) || !openobserve.IsNotFoundError(err)) {
		return r.syncFailed(ctx, req, destination, o2operator.ReasonCheckFailed, headers.scrub(err))
	}
	reason := o2operator.ReasonCreateFailed
	if existing != nil {
		reason = o2operator.ReasonUpdateFailed
		log.Info("Updating destination in OpenObserve", "destination", destination.Name, "organization", org, "category", category)
		err = o2Client.UpdateDestination(ctx, org, destination.Spec.Name, headers.outbound(destination))
	} else {
		log.Info("Creating destination in OpenObserve", "destination", destination.Name, "organization", org, "category", category)
		err = o2Client.CreateDestination(ctx, org, headers.outbound(destination))
	}
	err = headers.scrub(err)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		r.setCondition(destination, "Ready", metav1.ConditionFalse, b.reason, b.msg)
		if err := writeStatusRetrying(ctx, r.Client, destination, func(fresh client.Object) {
			fresh.(*o2operator.OpenObserveDestination).Status = destination.Status
		}); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
	}
	if err != nil {
		return r.syncFailed(ctx, req, destination, reason, err)
	}
	log.Info("Successfully wrote destination to OpenObserve", "destination", destination.Name, "organization", org)

	r.setCondition(destination, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, fmt.Sprintf("Destination synced successfully as %s destination", category))
	destination.Status.Organization, destination.Status.Endpoint = org, server
	destination.Status.ObservedGeneration = destination.Generation
	destination.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
	if err := writeStatusRetrying(ctx, r.Client, destination, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveDestination).Status = destination.Status
	}); err != nil {
		log.Error(err, "Failed to update status after successful sync")
		return ctrl.Result{}, err
	}
	if oldOrg != "" {
		if err := o2Client.DeleteDestination(ctx, oldOrg, destination.Spec.Name); err != nil && !openobserve.IsNotFoundError(err) {
			oldCopyLeft(ctx, destination, oldOrg, org, eventCause(headers.scrub(err)))
		}
	}
	return headersFromResult(headers, r.ResyncInterval, destination.Status.LastSyncTime), nil
}

// headersBlocked records a headersFrom Secret that cannot be used; nothing is sent and no write is recorded, and it is read again soon.
func (r *DestinationReconciler) headersBlocked(ctx context.Context, destination *o2operator.OpenObserveDestination, reason, msg string) (ctrl.Result, error) {
	log.FromContext(ctx).Info("Destination headersFrom cannot be resolved", "reason", reason, "message", msg)
	r.setCondition(destination, "Ready", metav1.ConditionFalse, reason, msg)
	if err := r.Status().Update(ctx, destination); err != nil && !errors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: headersFromRetry}, nil
}

// syncFailed records a failed check or write on a fresh copy and returns err for a retry.
func (r *DestinationReconciler) syncFailed(ctx context.Context, req ctrl.Request, destination *o2operator.OpenObserveDestination,
	reason string, err error) (ctrl.Result, error) {
	log.FromContext(ctx).Error(err, "Failed to sync destination", "reason", reason)
	r.setCondition(destination, "Ready", metav1.ConditionFalse, reason, err.Error())
	// lastSyncTime is only set by a write the server accepted; a failure must not postpone the next drift resync.
	fresh := &o2operator.OpenObserveDestination{}
	if getErr := r.Get(ctx, req.NamespacedName, fresh); getErr != nil {
		return ctrl.Result{}, getErr
	}
	fresh.Status = destination.Status
	if updateErr := writeStatusRetrying(ctx, r.Client, fresh, func(newer client.Object) {
		newer.(*o2operator.OpenObserveDestination).Status = destination.Status
	}); updateErr != nil {
		log.FromContext(ctx).Error(updateErr, "Failed to update status")
	}
	return ctrl.Result{}, err
}

// validateDestination validates the destination configuration
func (r *DestinationReconciler) validateDestination(destination *o2operator.OpenObserveDestination) error {
	spec := destination.Spec
	if errs := openobserve.HeadersFromErrors(spec); len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}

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

	config, err := r.resolveConfig(ctx, destination)
	if err != nil {
		return err
	}
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		return err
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
			return fmt.Errorf("failed to resolve organization %s: %w", orgName, quietFor(destination, err))
		}
	}

	// Absence and in-use are told from the raw reply, before quietFor drops its text.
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
		return quietFor(destination, err)
	}

	log.Info("Successfully deleted destination from OpenObserve", "destination", destination.Spec.Name)
	return nil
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
		For(&o2operator.OpenObserveDestination{}, builder.WithPredicates(deletingUpdates)).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}

// oldCopyLeft announces that a moved destination's copy in organization from could not be deleted and must be by hand.
func oldCopyLeft(ctx context.Context, destination *o2operator.OpenObserveDestination, from, to string, err error) {
	msg := fmt.Sprintf("destination %s moved to organization %s, and its copy in organization %s could not be deleted and is left "+
		"there; delete it in OpenObserve (%v)", destination.Spec.Name, to, from, err)
	log.FromContext(ctx).Info("The moved destination's old copy was not deleted", "organization", from, "cause", err.Error())
	if finalizerEvents != nil {
		finalizerEvents.Event(destination, "Warning", o2operator.ReasonOldCopyLeftInOpenObserve, msg)
	}
}
