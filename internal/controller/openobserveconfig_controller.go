package controller

import (
	"context"
	stderrors "errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// OpenObserveConfigReconciler reconciles an OpenObserveConfig object
type OpenObserveConfigReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Concurrency int // Maximum number of concurrent reconciles
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

func (r *OpenObserveConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveConfig instance
	config := &o2operator.OpenObserveConfig{}
	err := r.Get(ctx, req.NamespacedName, config)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("OpenObserveConfig resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get OpenObserveConfig")
		return ctrl.Result{}, err
	}

	// Check if we recently validated successfully to avoid frequent re-validation; a spec change is validated at once
	if config.Status.LastValidationTime != nil && config.Status.ObservedGeneration == config.Generation {
		timeSinceLastValidation := time.Since(config.Status.LastValidationTime.Time)
		if timeSinceLastValidation < time.Minute {
			// Skip validation if we validated less than a minute ago
			log.V(1).Info("Skipping validation, recently validated",
				"lastValidation", config.Status.LastValidationTime.Time,
				"timeSince", timeSinceLastValidation)
			return ctrl.Result{RequeueAfter: time.Minute - timeSinceLastValidation}, nil
		}
	}

	// Validate the config by attempting to connect
	err = r.validateConfig(ctx, config)
	setConfigPlan(config, err)
	if err != nil {
		log.Error(err, "Config validation failed")
		reason := o2operator.ReasonValidationFailed
		if stderrors.Is(err, configref.ErrEndpointRefused) {
			reason = o2operator.ReasonEndpointRefused
		}
		reason = credentialsReason(err, reason)
		r.setCondition(config, "Ready", metav1.ConditionFalse, reason, err.Error())
		r.setCondition(config, "ConnectionFailed", metav1.ConditionTrue, o2operator.ReasonConnectionError, err.Error())
		if updateErr := r.Status().Update(ctx, config); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
			return ctrl.Result{}, updateErr
		}
		// Requeue to retry validation
		return ctrl.Result{RequeueAfter: time.Minute * 5}, nil
	}

	// Config is valid and connection successful
	// Check if this is a new validation or just a periodic revalidation
	isNewValidation := config.Status.ObservedGeneration != config.Generation

	r.setCondition(config, "Ready", metav1.ConditionTrue, o2operator.ReasonValidated, "Connection to OpenObserve successful")
	r.setCondition(config, "ConnectionFailed", metav1.ConditionFalse, o2operator.ReasonConnected, "Successfully connected to OpenObserve")
	config.Status.LastValidationTime = &metav1.Time{Time: time.Now()}
	config.Status.ObservedGeneration = config.Generation

	if err := r.Status().Update(ctx, config); err != nil {
		log.Error(err, "Failed to update status")
		return ctrl.Result{}, err
	}

	// Only log at INFO level if this is a new validation or configuration change
	if isNewValidation {
		log.Info("OpenObserve config validated successfully", "endpoint", openobserve.CanonicalEndpoint(config.Spec.Endpoint), "organization", config.Spec.Organization)
	} else {
		log.V(1).Info("OpenObserve config revalidated", "endpoint", openobserve.CanonicalEndpoint(config.Spec.Endpoint), "organization", config.Spec.Organization)
	}

	// Revalidate periodically
	return ctrl.Result{RequeueAfter: time.Minute * 15}, nil
}

func (r *OpenObserveConfigReconciler) validateConfig(ctx context.Context, config *o2operator.OpenObserveConfig) error {
	log := log.FromContext(ctx)

	// Refused endpoints fail here, before the credentials Secret is read or anything is sent.
	client, err := configref.NewClient(ctx, r.Client, config)
	if err != nil {
		return err
	}

	if err := client.ValidateConnection(config.Spec.Organization); err != nil {
		log.Error(err, "Failed to validate connection to OpenObserve")
		return fmt.Errorf("connection validation failed: %w", err)
	}

	return nil
}

// setConfigPlan records the plan of a DryRun Config, which writes nothing to OpenObserve in any policy, and clears it otherwise.
func setConfigPlan(config *o2operator.OpenObserveConfig, validateErr error) {
	if !o2operator.IsDryRun(config.Spec.ManagementPolicy) {
		config.Status.PlannedChanges = nil
		return
	}
	next := &o2operator.PlannedChanges{Action: o2operator.PlanActionNoChange, ObservedGeneration: config.Generation,
		Message: "a Config writes nothing to OpenObserve; it is validated as in Enforce, and resources that use it follow their own managementPolicy"}
	if validateErr != nil {
		next.Action, next.Message = o2operator.PlanActionUnknown, "the connection check failed: "+withoutReply(validateErr).Error()
	}
	if samePlan(config.Status.PlannedChanges, next) {
		return
	}
	next.ComputedAt = &metav1.Time{Time: time.Now()}
	config.Status.PlannedChanges = next
}

func (r *OpenObserveConfigReconciler) setCondition(config *o2operator.OpenObserveConfig, conditionType string, status metav1.ConditionStatus, reason, message string) {
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: config.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	}

	meta.SetStatusCondition(&config.Status.Conditions, condition)
}

// SetupWithManager sets up the controller with the Manager
func (r *OpenObserveConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveConfig{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
