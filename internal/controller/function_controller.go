package controller

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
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

const functionFinalizer = "openobserve.ai/function-finalizer"

// FunctionReconciler reconciles an OpenObserveFunction object
type FunctionReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Concurrency int // Maximum number of concurrent reconciles
	// ResyncInterval is how often a synced object is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=functions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=functions/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=functions/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

func (r *FunctionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObserveFunction instance
	function := &o2operator.OpenObserveFunction{}
	err := r.Get(ctx, req.NamespacedName, function)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("Function resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Function")
		return ctrl.Result{}, err
	}

	// Handle deletion
	if !function.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(function, functionFinalizer) {
			// Check for dependencies before deletion
			if err := r.checkAndDeleteFunction(ctx, function); err != nil {
				// Check if the function is in use (conflict error)
				if openobserve.IsConflictError(err) {
					// Function is in use, update status and don't retry
					log.Info("Function cannot be deleted - it is in use",
						"function", function.Name,
						"error", err.Error())

					// Update status to indicate the function is in use
					function.Status.LastError = err.Error()
					r.setCondition(function, "Ready", metav1.ConditionFalse, "FunctionInUse",
						"Function cannot be deleted from OpenObserve: "+err.Error())
					if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to prevent continuous retries
					// The resource will remain in Kubernetes with the finalizer
					// User must remove references to this function first
					return ctrl.Result{}, nil
				}

				// For other errors, check retry count
				function.Status.DeletionRetryCount++
				if function.Status.DeletionRetryCount >= 3 {
					// Max retries exceeded, stop retrying
					log.Error(err, "Failed to delete external function after max retries",
						"function", function.Name,
						"retryCount", function.Status.DeletionRetryCount)

					// Update status to indicate deletion failed
					function.Status.LastError = fmt.Sprintf("Failed to delete from OpenObserve after %d attempts: %v", function.Status.DeletionRetryCount, err)
					r.setCondition(function, "Ready", metav1.ConditionFalse, "DeletionFailed", function.Status.LastError)
					if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to stop retries
					return ctrl.Result{}, nil
				}

				// Update retry count in status
				function.Status.LastError = err.Error()
				r.setCondition(function, "Ready", metav1.ConditionFalse, "DeletionFailed", err.Error())
				if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
					log.Error(updateErr, "Failed to update retry count")
				}

				// Other errors should be retried (up to max)
				log.Error(err, "Failed to delete external function, will retry",
					"function", function.Name,
					"retryCount", function.Status.DeletionRetryCount)
				return ctrl.Result{}, err
			}

			// Deletion successful, remove finalizer
			controllerutil.RemoveFinalizer(function, functionFinalizer)
			if err := r.Update(ctx, function); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(function, functionFinalizer) {
		controllerutil.AddFinalizer(function, functionFinalizer)
		if err := r.Update(ctx, function); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Resolve the OpenObserveConfig; only sync against a validated config
	config, err := r.resolveConfig(ctx, function)
	if err == nil {
		err = checkConfigReady(config)
	}
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(function, "ConfigResolved", metav1.ConditionFalse, "ConfigNotFound", err.Error())
		r.setCondition(function, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		function.Status.LastError = err.Error()
		if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(function, "ConfigResolved", metav1.ConditionTrue, "ConfigFound", fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(function, "Ready", metav1.ConditionFalse, credentialsReason(err, "ClientError"), err.Error())
		function.Status.LastError = err.Error()
		if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	orgName := function.Spec.Org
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
		r.setCondition(function, "Ready", metav1.ConditionFalse, "OrgResolveFailed", err.Error())
		function.Status.LastError = err.Error()
		if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	server := serverOf(config)
	if function.Status.OpenObserveFunctionID != "" && !sameServer(function.Status.Endpoint, server) {
		// The recorded function is on another server, which this client cannot reach; it is left there, not moved or deleted.
		log.Info("Config points at another server; the function is synced there as a new one", "previousEndpoint", openobserve.CanonicalEndpoint(function.Status.Endpoint))
		function.Status.OpenObserveFunctionID, function.Status.Endpoint = "", ""
	}

	// Check if organization has changed
	orgChanged := function.Status.Organization != "" && function.Status.Organization != org
	if orgChanged {
		log.Info("Organization changed, need to recreate function",
			"oldOrg", function.Status.Organization,
			"newOrg", org)
		// Delete from old organization if function exists
		if function.Status.OpenObserveFunctionID != "" {
			oldClient := o2Client
			log.Info("Deleting function from old organization",
				"org", function.Status.Organization,
				"functionName", function.Status.OpenObserveFunctionID)
			if err := oldClient.DeleteFunction(ctx, function.Status.Organization, function.Status.OpenObserveFunctionID); err != nil {
				if !openobserve.IsNotFoundError(err) {
					log.Error(err, "Failed to delete function from old organization", "org", function.Status.Organization)
					// Continue with creation in new org even if deletion fails
				}
			}
		}
		// Clear the function ID so it will be recreated
		function.Status.OpenObserveFunctionID = ""
		function.Status.Organization = org
	}

	// Update organization in status if not set
	if function.Status.Organization == "" {
		function.Status.Organization = org
		log.Info("Setting initial organization in status", "org", org)
		// Save the status immediately so it persists for next reconciliation
		if err := r.updateStatusSafely(ctx, function); err != nil {
			log.Error(err, "Failed to update status with initial organization")
			return ctrl.Result{}, err
		}
	}

	// Test function if testing is enabled AND not already tested by webhook
	// Note: Webhook already tests functions when test.enabled=true during CREATE/UPDATE
	// This reconciliation test is mainly for retries or when webhook validation was skipped
	if function.Spec.Test != nil && function.Spec.Test.Enabled && !functionTestPassed(function) {
		log.Info("Running function test during reconciliation", "functionName", function.Spec.Name)
		testResult, err := r.testFunction(ctx, o2Client, org, function)
		if stderrors.Is(err, openobserve.ErrFunctionTestUnavailable) {
			// The server blocks test runs (OpenObserve Cloud); store the function untested rather than never.
			function.Status.TestResults = &o2operator.TestResults{
				Success:  false,
				TestedAt: &metav1.Time{Time: metav1.Now().Time},
				Message:  "not run: the OpenObserve server does not allow function test runs",
			}
			r.setCondition(function, "TestPassed", metav1.ConditionUnknown, "TestUnavailable",
				"The OpenObserve server does not allow function test runs, so spec.test was skipped")
		} else if err != nil {
			log.Error(err, "Function test failed during reconciliation")
			function.Status.TestResults = &o2operator.TestResults{
				Success:  false,
				TestedAt: &metav1.Time{Time: metav1.Now().Time},
				Message:  err.Error(),
			}
			r.setCondition(function, "TestPassed", metav1.ConditionFalse, "TestFailed", err.Error())
			r.setCondition(function, "Ready", metav1.ConditionFalse, "TestFailed", "Function test failed")
			function.Status.LastError = err.Error()
			if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
				log.Error(updateErr, "Failed to update status")
			}
			return ctrl.Result{}, err
		}

		if err == nil {
			function.Status.TestResults = &o2operator.TestResults{
				Success:  true,
				TestedAt: &metav1.Time{Time: metav1.Now().Time},
				Message:  testResult,
			}
			r.setCondition(function, "TestPassed", metav1.ConditionTrue, "TestSucceeded", "Function test passed successfully")
			log.Info("Function test passed during reconciliation", "functionName", function.Spec.Name)
		}
	} else if function.Spec.Test != nil && function.Spec.Test.Enabled {
		log.V(1).Info("Skipping test during reconciliation - this generation already passed", "functionName", function.Spec.Name)
	}

	// Check if function needs to be synced (created or updated)
	needsSync := function.Status.OpenObserveFunctionID == "" || function.Status.Endpoint == "" || function.Status.ObservedGeneration != function.Generation ||
		resyncDue(function.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Create or update function in OpenObserve
		if function.Status.OpenObserveFunctionID == "" {
			// Check if a function with this name already exists
			log.Info("Checking for existing function", "functionName", function.Spec.Name, "organization", org)
			exists, err := functionExists(ctx, o2Client, org, function.Spec.Name)
			if err != nil {
				// Only a successful lookup proves the name is free; creating on a failed one can collide with a function it never saw.
				r.setCondition(function, "Ready", metav1.ConditionFalse, "LookupFailed", err.Error())
				function.Status.LastError = err.Error()
				if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
					log.Error(updateErr, "Failed to update status")
				}
				return ctrl.Result{}, err
			}
			if !exists {
				log.Info("Creating new function", "functionName", function.Spec.Name, "organization", org)
				if err := o2Client.CreateFunction(ctx, org, function); err != nil {
					log.Error(err, "Failed to create function in OpenObserve")
					r.setCondition(function, "Ready", metav1.ConditionFalse, "CreateFailed", err.Error())
					function.Status.LastError = err.Error()
					if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}
					return ctrl.Result{}, err
				}
				function.Status.OpenObserveFunctionID, function.Status.Endpoint = function.Spec.Name, server
				r.setCondition(function, "Synced", metav1.ConditionTrue, "Created", "Function created in OpenObserve")
			} else {
				// Function already exists - adopt it and update
				log.Info("Found existing function, adopting it", "functionName", function.Spec.Name, "organization", org)
				// Its name is recorded only once the update is accepted, so deleting the resource meanwhile leaves it alone.
				if err := o2Client.UpdateFunction(ctx, org, function.Spec.Name, function); err != nil {
					log.Error(err, "Failed to update function in OpenObserve")
					r.setCondition(function, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
					function.Status.LastError = err.Error()
					if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}
					return ctrl.Result{}, err
				}
				function.Status.OpenObserveFunctionID, function.Status.Endpoint = function.Spec.Name, server
				r.setCondition(function, "Synced", metav1.ConditionTrue, "Updated", "Function updated in OpenObserve")
			}
		} else {
			// Update existing function
			log.Info("Updating function", "functionName", function.Spec.Name, "organization", org)
			if err := o2Client.UpdateFunction(ctx, org, function.Spec.Name, function); err != nil {
				log.Error(err, "Failed to update function in OpenObserve")
				r.setCondition(function, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
				function.Status.LastError = err.Error()
				if updateErr := r.updateStatusSafely(ctx, function); updateErr != nil {
					log.Error(updateErr, "Failed to update status")
				}
				return ctrl.Result{}, err
			}
			function.Status.Endpoint = server
			r.setCondition(function, "Synced", metav1.ConditionTrue, "Updated", "Function updated in OpenObserve")
		}

		// Check for function dependencies
		deps, err := o2Client.GetFunctionDependencies(ctx, org, function.Spec.Name)
		if err != nil {
			log.Error(err, "Failed to get function dependencies", "functionName", function.Spec.Name)
			// Non-critical error, continue
		} else if len(deps) > 0 {
			function.Status.Dependencies = deps
			r.setCondition(function, "HasDependencies", metav1.ConditionTrue, "DependenciesFound", fmt.Sprintf("Function has %d dependencies", len(deps)))
		} else {
			function.Status.Dependencies = nil
			r.setCondition(function, "HasDependencies", metav1.ConditionFalse, "NoDependencies", "Function has no dependencies")
		}

		// Update status
		function.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
		function.Status.ObservedGeneration = function.Generation
		function.Status.LastError = ""
		r.setCondition(function, "Ready", metav1.ConditionTrue, "Synced", "Function synced successfully with OpenObserve")

		if err := r.updateStatusSafely(ctx, function); err != nil {
			log.Error(err, "Failed to update status")
			// If it's a conflict error, return for retry
			if errors.IsConflict(err) {
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			return ctrl.Result{}, err
		}
	} else if ready := meta.FindStatusCondition(function.Status.Conditions, "Ready"); ready != nil && ready.Status != metav1.ConditionTrue &&
		(ready.Reason == "ConfigError" || ready.Reason == "ClientError" || ready.Reason == "UnresolvedCredentials" || ready.Reason == "OrgResolveFailed") {
		// Already in sync, but a transient failure before the sync step (for example the
		// config was briefly not ready) left Ready=False; clear it now that it succeeded
		function.Status.LastError = ""
		r.setCondition(function, "Ready", metav1.ConditionTrue, "InSync", "Function is in sync with OpenObserve")
		if err := r.updateStatusSafely(ctx, function); err != nil {
			log.Error(err, "Failed to update status")
			return ctrl.Result{}, err
		}
	}

	return resyncResult(r.ResyncInterval), nil
}

// checkAndDeleteFunction checks for dependencies and deletes the function
func (r *FunctionReconciler) checkAndDeleteFunction(ctx context.Context, function *o2operator.OpenObserveFunction) error {
	log := log.FromContext(ctx)

	// Never synced (for example its config was never ready): there is nothing of ours in
	// OpenObserve, and deleting by name could remove a function this resource never managed
	if function.Status.OpenObserveFunctionID == "" {
		log.Info("Function was never synced to OpenObserve, skipping external deletion")
		return nil
	}

	// Resolve config and create client
	config, err := r.resolveConfig(ctx, function)
	if err != nil {
		// If config is not found during deletion, consider it a success
		if errors.IsNotFound(err) {
			log.Info("OpenObserveConfig not found during deletion, skipping external deletion")
			return nil
		}
		return fmt.Errorf("failed to resolve config: %w", err)
	}

	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}
	if !sameServer(function.Status.Endpoint, serverOf(config)) {
		log.Info("The function was written to another server than the Config's, skipping external deletion", "endpoint", openobserve.CanonicalEndpoint(function.Status.Endpoint))
		return nil
	}

	// The organization and name last written successfully are deleted; the spec may already name another organization.
	org, name := function.Status.Organization, function.Status.OpenObserveFunctionID
	if org == "" {
		orgName := function.Spec.Org
		if orgName == "" {
			orgName = config.Spec.Organization
		}
		if orgName == "" {
			orgName = "default"
		}
		if org, err = o2Client.ResolveOrgIdentifier(ctx, orgName); err != nil {
			return fmt.Errorf("failed to resolve organization: %w", err)
		}
	}

	// Check for dependencies before deletion
	deps, err := o2Client.GetFunctionDependencies(ctx, org, name)
	if err != nil {
		log.Error(err, "Failed to check dependencies, proceeding with deletion")
	} else if len(deps) > 0 {
		// Format dependency names for error message
		depNames := make([]string, len(deps))
		for i, dep := range deps {
			depNames[i] = dep.Name
		}
		return fmt.Errorf("cannot delete function: currently used by %d dependencies: %v", len(deps), depNames)
	}

	// Delete the function
	log.Info("Deleting function from OpenObserve",
		"functionName", name,
		"organization", org)

	if err := o2Client.DeleteFunction(ctx, org, name); err != nil {
		// If function doesn't exist, that's fine - consider it deleted
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "404") {
			log.Info("Function not found in OpenObserve, considering it already deleted",
				"functionName", name)
			return nil
		}

		// If deletion fails due to dependencies (409 conflict)
		if strings.Contains(err.Error(), "dependencies") {
			log.Info("Function has dependencies that must be removed first",
				"functionName", name)
			return fmt.Errorf("failed to delete function: %w", err)
		}

		return fmt.Errorf("failed to delete function: %w", err)
	}

	return nil
}

// testFunction tests the function with provided test events
func (r *FunctionReconciler) testFunction(ctx context.Context, o2Client *openobserve.Client, org string, function *o2operator.OpenObserveFunction) (string, error) {
	if function.Spec.Test == nil || len(function.Spec.Test.Events) == 0 {
		return "No test events provided", nil
	}

	// Convert RawExtension events to proper format
	// Support both direct JSON objects and JSON strings
	var testEvents []interface{}
	for i, rawEvent := range function.Spec.Test.Events {
		var event interface{}
		if err := json.Unmarshal(rawEvent.Raw, &event); err != nil {
			// Try as JSON string
			var jsonStr string
			if strErr := json.Unmarshal(rawEvent.Raw, &jsonStr); strErr == nil {
				// It's a JSON string, parse the string content
				if err := json.Unmarshal([]byte(jsonStr), &event); err != nil {
					return "", fmt.Errorf("failed to unmarshal JSON string in test event at index %d: %w", i, err)
				}
			} else {
				return "", fmt.Errorf("failed to unmarshal test event at index %d: %w", i, err)
			}
		}
		testEvents = append(testEvents, event)
	}

	// Call the test API
	result, err := o2Client.TestFunctionWithType(ctx, org, function.Spec.Function, function.Spec.TransType, testEvents)
	if err != nil {
		return "", fmt.Errorf("function test failed: %w", err)
	}

	return result, nil
}

// resolveConfig resolves the OpenObserveConfig referenced by the function
func (r *FunctionReconciler) resolveConfig(ctx context.Context, function *o2operator.OpenObserveFunction) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, function.Spec.ConfigRef, function.Namespace)
}

// createClientFromConfig creates an OpenObserve client from the config
func (r *FunctionReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

// setCondition sets a condition on the function status
func (r *FunctionReconciler) setCondition(function *o2operator.OpenObserveFunction, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&function.Status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: function.Generation,
	})
}

// updateStatusSafely updates the status of a function, handling conflicts by re-fetching if necessary
func (r *FunctionReconciler) updateStatusSafely(ctx context.Context, function *o2operator.OpenObserveFunction) error {
	// Try to update directly first
	if err := r.Status().Update(ctx, function); err != nil {
		if !errors.IsConflict(err) {
			return err
		}

		// On conflict, re-fetch and retry once
		log := log.FromContext(ctx)
		log.V(1).Info("Status update conflict, retrying with latest version")

		latest := &o2operator.OpenObserveFunction{}
		if err := r.Get(ctx, types.NamespacedName{Name: function.Name, Namespace: function.Namespace}, latest); err != nil {
			return err
		}

		// Copy the status from our version to the latest
		latest.Status = function.Status
		return r.Status().Update(ctx, latest)
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *FunctionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveFunction{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}

// functionExists reports whether org holds a function named name; a failed list is an error, never an absence.
func functionExists(ctx context.Context, c *openobserve.Client, org, name string) (bool, error) {
	list, err := c.ListFunctions(ctx, org)
	if err != nil {
		return false, fmt.Errorf("failed to look up function %s: %w", name, err)
	}
	for _, f := range list.List {
		if f.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// functionTestPassed reports whether spec.test passed, or could not run on the server, for the current generation.
func functionTestPassed(function *o2operator.OpenObserveFunction) bool {
	c := meta.FindStatusCondition(function.Status.Conditions, "TestPassed")
	return c != nil && c.ObservedGeneration == function.Generation &&
		(c.Status == metav1.ConditionTrue || c.Reason == "TestUnavailable")
}
